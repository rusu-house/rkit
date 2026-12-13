package delivery

import (
	"ai-harness/internal/adapter"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"ai-harness/internal/core"
)

const legacyLearnings = "~/.claude/learnings"

func claudeHome(home string) string {
	return fallback(os.Getenv("CLAUDE_HOME"), fallback(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")))
}
func hookManifest(b []byte, binary string) ([]byte, error) {
	v, err := core.DecodeJSON(b)
	if err != nil {
		return nil, err
	}
	for _, groups := range obj(obj(v)["hooks"]) {
		for _, group := range array(groups) {
			for _, h := range array(obj(group)["hooks"]) {
				obj(h)["command"] = withBinary(str(obj(h)["command"]), binary)
			}
		}
	}
	return core.EncodeJSON(v, true)
}
func withBinary(command, binary string) string {
	if s, ok := strings.CutPrefix(command, "\""+core.InstalledBin("$HOME")+"\""); ok {
		return quote(binary) + s
	}
	return command
}
func restoreFile(p *plan, path string, before any) error {
	if before == nil {
		p.remove(path)
		return p.err
	}
	if array(before) == nil {
		return errors.New("invalid file baseline")
	}
	data, err := json.Marshal(before)
	if err != nil {
		return err
	}
	var b []byte
	if err := json.Unmarshal(data, &b); err != nil {
		return err
	}
	p.file(path, b)
	return p.err
}
func (req installation) claudeFiles(p *plan, dir string) error {
	baseline := filepath.Join(dir, ".ai-harness-file-baseline.json")
	originals, err := readObject(baseline)
	if err != nil {
		return err
	}
	var files plan
	for _, name := range manifest {
		if !strings.HasPrefix(name, "shared/rules/") && !strings.HasPrefix(name, "claude/output-styles/") && !strings.HasPrefix(name, "claude/workflows/") {
			continue
		}
		_, relative, _ := strings.Cut(name, "/")
		path := filepath.Join(dir, relative)
		if err := check(path); err != nil {
			return err
		}
		data := bundled(name)
		current, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		before, tracked := originals[relative]
		if req.remove {
			if tracked && err == nil && bytes.Equal(current, data) {
				if err := restoreFile(&files, path, before); err != nil {
					return err
				}
				delete(originals, relative)
			}
		} else {
			if !tracked {
				// Rust writes Vec<u8> as a JSON number array, not a base64 string.
				originals[relative] = nil
				if err == nil {
					raw := make([]int, len(current))
					for i, b := range current {
						raw[i] = int(b)
					}
					originals[relative] = raw
				}
			}
			files.file(path, data)
		}
	}
	if !req.remove {
		for _, name := range req.retired {
			prefix, relative, _ := strings.Cut(name, "/")
			if prefix != "claude" && prefix != "shared" {
				continue
			}
			before, tracked := originals[relative]
			if !tracked {
				continue
			}
			delete(originals, relative)
			path := filepath.Join(dir, relative)
			if !regular(path) {
				continue
			}
			current, err := old(path)
			if err != nil {
				return err
			}
			previous, err := old(filepath.Join(req.share, name))
			if err != nil {
				return err
			}
			if current == previous {
				if err := restoreFile(&files, path, before); err != nil {
					return err
				}
			}
		}
	}
	if files.err != nil {
		return files.err
	}
	if req.remove {
		p.normal = append(p.normal, files.normal...)
	}
	if req.remove && len(originals) == 0 {
		p.remove(baseline)
	} else {
		p.json(baseline, originals, false)
	}
	if !req.remove {
		p.normal = append(p.normal, files.normal...)
	}
	return p.err
}
func contains(list []any, item any) bool {
	return slices.ContainsFunc(list, func(other any) bool { return reflect.DeepEqual(item, other) })
}

// A missing original is distinct from an explicit JSON null. Only unchanged
// managed values disappear, so edits made after installation remain personal.
func personal(current, installed, original any, hadOriginal bool) (any, bool) {
	if reflect.DeepEqual(current, installed) {
		return original, hadOriginal
	}
	if obj(current) != nil && obj(installed) != nil {
		result := maps.Clone(obj(current))
		for key, value := range obj(current) {
			managed, ok := obj(installed)[key]
			if !ok {
				continue
			}
			before, present := obj(original)[key]
			if own, keep := personal(value, managed, before, present); keep {
				result[key] = own
			} else {
				delete(result, key)
			}
		}
		return result, true
	}
	if array(current) != nil && array(installed) != nil {
		kept := []any{}
		for _, value := range array(current) {
			if !contains(array(installed), value) || contains(array(original), value) {
				kept = append(kept, value)
			}
		}
		return kept, true
	}
	return current, true
}
func merge(base, user any) any {
	if obj(base) == nil || obj(user) == nil {
		return user
	}
	out := maps.Clone(obj(base))
	for key, value := range obj(user) {
		out[key] = merge(out[key], value)
	}
	return out
}

var movedToGuard = []string{"Bash(rm)", "Bash(rm *)", "Bash(/bin/rm)", "Bash(/bin/rm *)", "Bash(/usr/bin/rm)", "Bash(/usr/bin/rm *)", "Bash(rmdir *)", "Bash(unlink *)"}
var invalidPermissions = errors.New("permissions must contain lists")

func (req installation) claude(p *plan) error {
	dir := claudeHome(req.home)
	p.block(filepath.Join(dir, "AGENTS.md"), claudeBlock, instructions("interactive"), req.remove)
	p.block(filepath.Join(dir, "CLAUDE.md"), claudeBlock, string(bundled("claude/CLAUDE.md")), req.remove)
	if err := req.claudeFiles(p, dir); err != nil {
		return err
	}
	path := filepath.Join(dir, "settings.json")
	prefs, err := readObject(path)
	if err != nil {
		return err
	}
	record := filepath.Join(dir, ".ai-harness-settings-baseline.json")
	baseline, err := readObject(record)
	if err != nil {
		return err
	}
	installed, hasInstalled := baseline["installed"]
	before, hasBefore := baseline["original"]
	if hasInstalled != hasBefore || req.remove && exists(record) && !hasInstalled {
		return errors.New("invalid settings baseline")
	}
	original := prefs
	if hasInstalled {
		value, _ := personal(prefs, installed, before, true)
		original = obj(value)
		if original == nil {
			return errors.New("invalid settings baseline")
		}
	}
	withheld := array(baseline["withheld"])
	if withheld == nil {
		withheld = []any{}
	}
	perms := obj(original["permissions"])
	if req.remove {
		if !exists(record) {
			return nil
		}
		for _, rule := range withheld {
			if perms == nil {
				perms = object{}
				original["permissions"] = perms
			}
			deny := array(perms["deny"])
			if deny == nil && perms["deny"] != nil {
				return invalidPermissions
			}
			if !contains(deny, rule) {
				perms["deny"] = append(deny, rule)
			}
		}
		if len(original) == 0 && baseline["existed"] == false {
			p.remove(path)
		} else {
			p.json(path, original, false)
		}
		p.remove(record)
		return p.err
	}
	if hasInstalled && array(perms["deny"]) != nil {
		kept := []any{}
		for _, rule := range array(perms["deny"]) {
			if slices.Contains(movedToGuard, str(rule)) && !contains(array(baseline["moved"]), rule) {
				if !contains(withheld, rule) {
					withheld = append(withheld, rule)
				}
			} else {
				kept = append(kept, rule)
			}
		}
		perms["deny"] = kept
	}
	v, err := core.DecodeJSON(bundled("claude/settings.json"))
	if err != nil {
		return err
	}
	defaults := obj(v)
	line := obj(defaults["statusLine"])
	line["command"] = withBinary(str(line["command"]), req.binary)
	source := maps.Clone(original)
	if status := obj(source["statusLine"]); status["command"] == "$HOME/.claude/statusline.sh" {
		status = maps.Clone(status)
		status["command"] = line["command"]
		source["statusLine"] = status
	}
	settings := obj(merge(defaults, source))
	permissions := obj(settings["permissions"])
	if permissions == nil {
		return invalidPermissions
	}
	for _, key := range []string{"ask", "allow", "deny"} {
		rules := map[string]bool{}
		for _, from := range []object{defaults, source} {
			items, ok := obj(from["permissions"])[key]
			if !ok {
				continue
			}
			if array(items) == nil {
				return invalidPermissions
			}
			for _, rule := range array(items) {
				s, ok := rule.(string)
				if !ok {
					return errors.New("invalid permissions rule")
				}
				rules[s] = true
			}
		}
		permissions[key] = keys(rules)
	}
	existed, ok := baseline["existed"].(bool)
	if !ok {
		existed = exists(path)
	}
	p.json(record, object{"installed": settings, "original": original, "moved": movedToGuard, "withheld": withheld, "existed": existed}, true)
	p.json(path, settings, true)
	local := filepath.Join(dir, "CLAUDE.local.md")
	if !exists(local) {
		p.file(local, bundled("claude/CLAUDE.local.md.example"))
	}
	return p.err
}

var claudeBlock = marks{"<!-- >>> ai-harness managed block >>> -->", "<!-- <<< ai-harness managed block <<< -->"}

func init() {
	installers.Register(adapter.Claude, installer{apply: installation.claude, prepare: preparePlugin, block: claudeBlock, learnings: func() string { return legacyLearnings }})
	assetRenderers["claude/hooks/hooks.json"] = hookManifest
}

func preparePlugin(home, share, version string) (func() error, error) {
	root, err := filepath.EvalSymlinks(share)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(claudeHome(home))
	if err != nil {
		return nil, err
	}
	plugin := func(args ...string) *exec.Cmd {
		cmd := exec.Command("claude", append([]string{"plugin"}, args...)...)
		cmd.Dir = home
		cmd.Env = append(withoutEnv("CLAUDE_CONFIG_DIR", "PWD"), "CLAUDE_CONFIG_DIR="+dir, "PWD="+home)
		return cmd
	}
	list := func(message string, args ...string) ([]any, error) {
		b, err := plugin(args...).Output()
		if err != nil {
			if failure, ok := err.(*exec.ExitError); ok {
				return nil, errors.New(strings.TrimSpace(string(failure.Stderr)))
			}
			return nil, err
		}
		value, err := core.DecodeJSON(b)
		if err != nil || array(value) == nil {
			return nil, errors.New(message)
		}
		return array(value), nil
	}
	markets, err := list("Cannot list Claude Code marketplaces", "marketplace", "list", "--json")
	if err != nil {
		return nil, err
	}
	registered, legacy := false, false
	for _, entry := range markets {
		m := obj(entry)
		if m["name"] != "rkit" && m["name"] != "ai-harness" {
			continue
		}
		actual, err := filepath.EvalSymlinks(str(m["path"]))
		if m["source"] != "directory" || err != nil || actual != root {
			return nil, fmt.Errorf("Check the %s marketplace. Expected the local directory %s", m["name"], root)
		}
		if m["name"] == "ai-harness" {
			legacy = true
		} else {
			registered = true
		}
	}
	return func() error {
		data, err := core.ReadJSON(filepath.Join(share, ".claude-plugin/plugin.json"))
		if err != nil {
			return err
		}
		if obj(data)["version"] != version {
			return errors.New("Bundled Claude plugin version differs from the CLI")
		}
		plugins, err := list("Cannot list Claude Code plugins", "list", "--json")
		if err != nil {
			return err
		}
		// Only migrate the user plugin from our own directory. Do not register
		// a second set of hooks if another scope still owns the old ID.
		const oldID = "ai-harness@ai-harness"
		remove := false
		for _, item := range plugins {
			record := obj(item)
			if record["id"] != oldID {
				continue
			}
			if !legacy || record["scope"] != "user" {
				return errors.New("Remove the old ai-harness@ai-harness plugin in its original scope before enabling rkit")
			}
			remove = true
		}
		if remove {
			if err := execute(plugin("uninstall", oldID, "--scope", "user", "--keep-data"), "Cannot retire the previous Claude plugin"); err != nil {
				return err
			}
		}
		if legacy {
			if err := execute(plugin("marketplace", "remove", "ai-harness"), "Cannot retire the previous local marketplace"); err != nil {
				return err
			}
		}
		if !registered {
			if err := execute(plugin("marketplace", "add", share), "Cannot register Claude Code marketplace"); err != nil {
				return err
			}
		}
		const id = "rkit@rkit"
		action := "install"
		for _, item := range plugins {
			record := obj(item)
			if record["id"] == id && record["scope"] == "user" {
				if record["version"] == version {
					return nil
				}
				action = "update"
				break
			}
		}
		if err := execute(plugin(action, id, "--scope", "user"), "Claude plugin update failed. Retry with rkit update."); err != nil {
			return err
		}
		fmt.Println("Claude plugin updated. Restart Claude Code to load it.")
		return nil
	}, nil
}
