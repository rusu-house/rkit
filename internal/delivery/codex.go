package delivery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/adapter"
	"rkit/internal/config"
	"runtime"
	"strings"
)

var events = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PreCompact", "PostCompact", "Stop"}

func (req installation) hooks(p *plan, dir string) error {
	path := filepath.Join(dir, "hooks.json")
	defs, err := readObject(path)
	if err != nil {
		return err
	}
	if _, ok := defs["hooks"]; !ok {
		defs["hooks"] = object{}
	}
	hooks := obj(defs["hooks"])
	if hooks == nil {
		return errors.New("invalid hooks")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	var moves [][2]string
	managed := map[string]bool{}
	for _, event := range keys(hooks) {
		groups := array(hooks[event])
		if groups == nil {
			return errors.New("invalid hook group")
		}
		remaining := []any{}
		for gi, group := range groups {
			handlers := array(obj(group)["hooks"])
			if handlers == nil {
				return errors.New("invalid hook handlers")
			}
			kept := []any{}
			for hi, h := range handlers {
				if obj(h) == nil {
					return errors.New("invalid hook handler")
				}
				oldKey := config.HookKey(absolute, event, gi, hi)
				if marker := obj(h)["statusMessage"]; marker == config.Marker || marker == "ai-harness-managed" {
					managed[oldKey] = true
					continue
				}
				if gi != len(remaining) || hi != len(kept) {
					moves = append(moves, [2]string{oldKey, config.HookKey(absolute, event, len(remaining), len(kept))})
				}
				kept = append(kept, h)
			}
			if len(kept) > 0 {
				obj(group)["hooks"] = kept
				remaining = append(remaining, group)
			}
		}
		hooks[event] = remaining
	}
	if !req.remove {
		command := quote(req.binary) + " codex-hook"
		if req.cfg != "" {
			command += " " + quote(req.cfg)
		}
		for _, event := range events {
			h := object{"type": "command", "command": command, "statusMessage": config.Marker, "timeout": 300}
			hooks[event] = append(array(hooks[event]), object{"hooks": []any{h}})
		}
	}
	if !req.remove || exists(path) {
		p.json(path, defs, false)
	}
	toml := filepath.Join(dir, "config.toml")
	original, err := old(toml)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot update %s. Approve Codex hooks via /hooks. Details: %v\n", toml, err)
		return nil
	}
	if req.remove {
		hooks = nil
	}
	updated, _ := config.UpdateTrust(original, absolute, hooks, moves, func(object) bool { return true }, func(key string) bool { return !managed[key] })
	if updated != original {
		p.file(toml, []byte(updated))
	}
	return p.err
}

func codexHome(home string) string {
	return fallback(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex"))
}

func (req installation) codex(p *plan) error {
	dir := codexHome(req.home)
	skills, err := filepath.Abs(fallback(os.Getenv("RKIT_SKILLS_DIR"), filepath.Join(req.home, ".agents/skills")))
	if err != nil {
		return err
	}
	if err := check(skills); err != nil {
		return err
	}
	if err := req.hooks(p, dir); err != nil {
		return err
	}
	learn := filepath.Join(dir, "rkit/learnings")
	body := instructions("interactive") + fmt.Sprintf("\n学習台帳は %s に保存します。\nDB のマイグレーションを変更する前に migrations.md を、API や認証処理を変更する前に security.md を確認してください。どちらも %s にあります。\n", tick(learn), tick(filepath.Join(req.share, "shared/rules")))
	markers := map[string]bool{}
	for _, name := range manifest {
		if strings.HasPrefix(name, "shared/rules/") && name != "shared/rules/migrations.md" && name != "shared/rules/security.md" {
			body += "\n" + string(bundled(name))
		}
		relative, ok := strings.CutPrefix(name, skillsPrefix)
		if !ok {
			continue
		}
		skill, _, _ := strings.Cut(relative, "/")
		root := filepath.Join(skills, skill)
		marker := filepath.Join(root, config.Marker)
		legacy := filepath.Join(root, "ai-harness-managed")
		if err := check(legacy); err != nil {
			return err
		}
		migrating := regular(legacy)
		if exists(root) && !regular(marker) && !migrating {
			if req.remove {
				continue
			}
			return fmt.Errorf("Personal skill already exists: %s", root)
		}
		if !markers[marker] {
			markers[marker] = true
			if err := check(marker); err != nil {
				return err
			}
			if req.remove && (regular(marker) || migrating) {
				p.retire(root)
			} else if migrating {
				p.file(marker, []byte("rkit\n"))
				p.remove(legacy)
			} else if !req.remove && !regular(marker) {
				p.normal = append(p.normal, change{path: marker, claim: true})
			}
		}
		if !req.remove {
			p.file(filepath.Join(skills, relative), []byte(strings.ReplaceAll(string(bundled(name)), legacyLearnings, learn)))
		}
	}
	archived := map[string]bool{}
	for _, name := range req.retired {
		relative, ok := strings.CutPrefix(name, skillsPrefix)
		if !ok {
			relative, ok = strings.CutPrefix(name, "claude/skills/")
			if !ok {
				continue
			}
		}
		skill, remaining, ok := strings.Cut(relative, "/")
		if !ok || remaining == "" {
			return errors.New("Invalid installed asset manifest")
		}
		root := filepath.Join(skills, skill)
		marker := filepath.Join(root, config.Marker)
		if _, err := os.Lstat(marker); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := check(marker); err != nil {
			return err
		}
		if !regular(marker) {
			continue
		}
		if markers[marker] {
			target := filepath.Join(skills, relative)
			if req.remove || !regular(target) {
				continue
			}
			current, err := old(target)
			if err != nil {
				return err
			}
			before, err := old(filepath.Join(req.share, name))
			if err != nil {
				return err
			}
			if current == strings.ReplaceAll(before, legacyLearnings, learn) {
				p.remove(target)
			}
		} else if !archived[root] {
			p.retire(root)
			archived[root] = true
		}
	}
	// A prompt rule alone still runs the approved command in the sandbox.
	if runtime.GOOS == "darwin" {
		body += "\n" + herdrApproval + "\n"
	}
	p.block(filepath.Join(dir, "AGENTS.md"), agentsBlock, body, req.remove)
	return p.err
}

const herdrApproval = "macOS で進行役が Herdr に接続するとき（担当や審査の起動、受信箱など）は、対象コマンドを単独で `exec_command` に渡し、`sandbox_permissions=require_escalated` と `justification` でその操作だけの承認を求める。恒久許可は求めず、拒否されたら再試行しない。担当側の受信箱は既存のフックを使う。"

func tick(path string) string { return "\x60" + path + "\x60" }

func init() {
	installers.Register(adapter.Codex, installer{apply: installation.codex, block: agentsBlock, learnings: func() string { return adapter.Lookup(adapter.Codex).Learnings("~") }})
}
