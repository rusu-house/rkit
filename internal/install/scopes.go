package install

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"rkit/internal/agent"
	"rkit/internal/config"
)

type projectLayout struct {
	guide, skills string
	block         marks
}

// Some hosts discover the same files. Install a single copy even if both
// are chosen, without embedding this machine's paths in a repository.
var sharedLayout = projectLayout{"AGENTS.md", ".agents/skills", agentsBlock}

type integration struct {
	id, title        string
	detected, linked bool
}

func integrations() ([]integration, error) {
	_, share, err := homeAndShare()
	if err != nil {
		return nil, err
	}
	profile, err := readProfile(share)
	if err != nil {
		return nil, err
	}
	var rows []integration
	for _, id := range agent.BuiltIn() {
		host := agent.Lookup(id)
		// PATH is untrusted. Discovery must never execute a candidate.
		path, err := exec.LookPath(host.Program)
		rows = append(rows, integration{id, host.Title, err == nil && filepath.IsAbs(path), profile.agents[id]})
	}
	return rows, nil
}

func initialSettings(p *plan, id string) (string, error) {
	if path, err := config.Path(); err != nil || path != "" {
		return path, err
	}
	file := filepath.Join(filepath.Dir(config.Pointer()), "rkit.local.json")
	if err := check(file); err != nil {
		return "", err
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		return "", fmt.Errorf("既存の設定を確認して setup --config で指定してください。%s", file)
	}
	p.json(file, config.SingleAgent(id), false)
	return file, p.err
}

func projectRoot(dir string) error {
	if !filepath.IsAbs(dir) || dir == "/" {
		return errors.New("作業用のディレクトリを選んでください")
	}
	if err := check(dir); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("ディレクトリではありません。%s", dir)
	}
	home, share, err := homeAndShare()
	if err != nil {
		return err
	}
	roots := []string{home, share, filepath.Dir(config.Pointer())}
	for _, id := range agent.BuiltIn() {
		target, err := installers.Require(id)
		if err != nil {
			return err
		}
		roots = append(roots, target.userDir(home))
	}
	for _, root := range roots {
		if other, err := os.Stat(root); err == nil && os.SameFile(info, other) {
			return errors.New("ホームやユーザー設定の場所は選べません。作業用のディレクトリを選んでください")
		}
	}
	return nil
}

func projectPlan(dir string, selected []string) (*plan, error) {
	if err := projectRoot(dir); err != nil {
		return nil, err
	}
	p := &plan{}
	done := map[projectLayout]bool{}
	body, _ := (options{mode: "interactive"}).bundleInstructions()
	for _, id := range selected {
		adapter, err := installers.Require(id)
		if err != nil {
			return nil, err
		}
		layout := adapter.project
		if done[layout] {
			continue
		}
		done[layout] = true
		skills := filepath.Join(dir, layout.skills)
		if err := check(skills); err != nil {
			return nil, err
		}
		if configured := os.Getenv("RKIT_SKILLS_DIR"); configured != "" {
			path, err := resolve(configured)
			if err != nil {
				return nil, err
			}
			if path == skills {
				return nil, errors.New("ユーザー全体のスキル保存先と重なっています")
			}
		}
		p.block(filepath.Join(dir, layout.guide), layout.block, body, false)
		if p.err != nil {
			return nil, p.err
		}
		if _, err := (installation{}).managedSkills(p, skills, "~/.local/state/rkit/learnings"); err != nil {
			return nil, err
		}
	}
	return p, p.err
}

type selection struct {
	dir string // Empty means the current user's installation.
	ids []string
}

func (s selection) plan(dry bool, visit func(*plan) error) error {
	if len(s.ids) == 0 {
		return errors.New("連携するエージェントを選んでください")
	}
	for _, id := range s.ids {
		host := agent.Lookup(id)
		if path, err := exec.LookPath(host.Program); err != nil || !filepath.IsAbs(path) {
			return fmt.Errorf("%s が PATH に見つかりません", host.Title)
		}
	}
	if s.dir == "" {
		o := options{agent: strings.Join(s.ids, ","), dry: dry}
		return o.installWith(s.ids[0], visit)
	}
	p, err := projectPlan(s.dir, s.ids)
	if err != nil {
		return err
	}
	return visit(p)
}

// Rebuild after confirmation so edits made during preview aren't overwritten.
// Archive destinations contain a fresh timestamp on each pass.
func (s selection) apply(preview []change) error {
	return s.plan(false, func(p *plan) error {
		same := slices.EqualFunc(preview, p.changes(), func(a, b change) bool {
			return a.path == b.path && a.claim == b.claim && a.remove == b.remove &&
				a.mode == b.mode && a.before == b.before && (a.archive == "") == (b.archive == "") && bytes.Equal(a.data, b.data)
		})
		if !same {
			return errors.New("確認中に変更内容が変わりました。もう一度確認してください")
		}
		return p.execute(false, false)
	})
}
