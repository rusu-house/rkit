package install

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"rkit/internal/agent"
	"rkit/internal/shell"
	"slices"
	"strings"

	"rkit/internal/core"
)

const defaultLearnings = "~/.claude/learnings"

func claudeHome(home string) string {
	return cmp.Or(os.Getenv("CLAUDE_HOME"), os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude"))
}
func hookManifest(b []byte, binary string) ([]byte, error) {
	v, err := core.DecodeJSON(b)
	if err != nil {
		return nil, err
	}
	for _, groups := range core.Obj(core.Obj(v)["hooks"]) {
		for _, group := range core.Array(groups) {
			for _, h := range core.Array(core.Obj(group)["hooks"]) {
				core.Obj(h)["command"] = withBinary(core.Str(core.Obj(h)["command"]), binary)
			}
		}
	}
	return core.EncodeJSON(v, true)
}
func withBinary(command, binary string) string {
	if s, ok := strings.CutPrefix(command, "\""+core.InstalledBin("$HOME")+"\""); ok {
		return shell.Quote(binary) + s
	}
	return command
}
func restoreFile(p *plan, path string, before any) error {
	if before == nil {
		p.remove(path)
		return p.err
	}
	if core.Array(before) == nil {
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
	baseline := filepath.Join(dir, ".rkit-file-baseline.json")
	originals, err := readObject(baseline)
	if err != nil {
		return err
	}
	var files plan
	for _, name := range manifest {
		if !strings.HasPrefix(name, "shared/rules/") && !strings.HasPrefix(name, "claude/output-styles/") {
			continue
		}
		if err := req.claudeFile(&files, originals, dir, name); err != nil {
			return err
		}
	}
	// Restore retired files before dropping their backups from the baseline.
	// Install replacements only after saving their original contents.
	for _, name := range core.SortedKeys(req.retired) {
		if err := req.retireClaudeFile(p, originals, dir, name); err != nil {
			return err
		}
	}
	if files.err != nil {
		return files.err
	}
	// Save the baseline before replacing files, and drop it only after
	// restoring them, so an interrupted run can still find the originals.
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

func (req installation) claudeFile(files *plan, originals object, dir, name string) error {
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
		if !tracked || err != nil || !bytes.Equal(current, data) {
			return nil
		}
		delete(originals, relative)
		return restoreFile(files, path, before)
	}
	if !tracked {
		// Keep bytes readable as a JSON number array instead of a base64 string.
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
	return nil
}

// retireClaudeFile restores the user's file only if the installed copy of a
// dropped asset was never edited.
func (req installation) retireClaudeFile(files *plan, originals object, dir, name string) error {
	prefix, relative, _ := strings.Cut(name, "/")
	before, tracked := originals[relative]
	if prefix != "claude" && prefix != "shared" || !tracked {
		return nil
	}
	path := filepath.Join(dir, relative)
	if !core.IsFile(path) {
		return nil
	}
	current, err := old(path)
	if err != nil {
		return err
	}
	if digest := core.Digest(current); digest != req.retired[name] && !publishedWorkflow(name, digest) {
		// Keep both the edited file and any pre-installation backup.
		return nil
	}
	delete(originals, relative)
	return restoreFile(files, path, before)
}

// Older installs recorded the original bytes but not the installed version.
// Updating another adapter may have replaced the shared source. Recognize
// only the exact public copies from 67b0970, e272fab and c2c05d1 by path.
func publishedWorkflow(name, digest string) bool {
	switch name {
	case "claude/workflows/onboarding.js":
		return digest == "93b5c846673a4acac386ede19e73357c5868ff2add54aa5c9d75f4ed22a7d115" ||
			digest == "2b0c51f6c187af83cafa87c7aa0f03fd2a7fe7e1c2badd4c179f75c545008bcc"
	case "claude/workflows/review-verify.js":
		return digest == "d91bade29910656b4b55aab4e4cda3bd6ee6d74ebfc9f796b7a2e4316d29aa37" ||
			digest == "f3a02878bb19e57cf1da2a56b060374cdae48f0b5abec4dc32a7d57624a6733f" ||
			digest == "87cbed62dbf19fe63f29978ea18486138e145563cb26de7102321211358a7089"
	}
	return false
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
	if core.Obj(current) != nil && core.Obj(installed) != nil {
		result := maps.Clone(core.Obj(current))
		for key, value := range core.Obj(current) {
			managed, ok := core.Obj(installed)[key]
			if !ok {
				continue
			}
			before, present := core.Obj(original)[key]
			if own, keep := personal(value, managed, before, present); keep {
				result[key] = own
			} else {
				delete(result, key)
			}
		}
		return result, true
	}
	if core.Array(current) != nil && core.Array(installed) != nil {
		kept := []any{}
		for _, value := range core.Array(current) {
			if !contains(core.Array(installed), value) || contains(core.Array(original), value) {
				kept = append(kept, value)
			}
		}
		return kept, true
	}
	return current, true
}
func merge(base, user any) any {
	if core.Obj(base) == nil || core.Obj(user) == nil {
		return user
	}
	out := maps.Clone(core.Obj(base))
	for key, value := range core.Obj(user) {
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
	s, err := readClaudeSettings(dir)
	if err != nil {
		return err
	}
	if req.remove {
		return s.uninstall(p)
	}
	if err := s.install(p, req.binary); err != nil {
		return err
	}
	local := filepath.Join(dir, "CLAUDE.local.md")
	if !exists(local) {
		p.file(local, bundled("claude/CLAUDE.local.md.example"))
	}
	return p.err
}

// claudeSettings separates the user's own settings from the installed ones.
type claudeSettings struct {
	path, record string
	installed    bool
	baseline     object
	original     object
	withheld     []any
}

func readClaudeSettings(dir string) (claudeSettings, error) {
	s := claudeSettings{path: filepath.Join(dir, "settings.json"), record: filepath.Join(dir, ".rkit-settings-baseline.json")}
	prefs, err := readObject(s.path)
	if err != nil {
		return s, err
	}
	if s.baseline, err = readObject(s.record); err != nil {
		return s, err
	}
	installed, hasInstalled := s.baseline["installed"]
	before, hasBefore := s.baseline["original"]
	if hasInstalled != hasBefore {
		return s, errors.New("invalid settings baseline")
	}
	s.installed, s.original = hasInstalled, prefs
	if hasInstalled {
		value, _ := personal(prefs, installed, before, true)
		if s.original = core.Obj(value); s.original == nil {
			return s, errors.New("invalid settings baseline")
		}
	}
	s.withheld = core.Array(s.baseline["withheld"])
	if s.withheld == nil {
		s.withheld = []any{}
	}
	return s, nil
}

func (s claudeSettings) uninstall(p *plan) error {
	if !exists(s.record) {
		return nil
	}
	if !s.installed {
		return errors.New("invalid settings baseline")
	}
	perms := core.Obj(s.original["permissions"])
	for _, rule := range s.withheld {
		if perms == nil {
			perms = object{}
			s.original["permissions"] = perms
		}
		deny := core.Array(perms["deny"])
		if deny == nil && perms["deny"] != nil {
			return invalidPermissions
		}
		if !contains(deny, rule) {
			perms["deny"] = append(deny, rule)
		}
	}
	if len(s.original) == 0 && s.baseline["existed"] == false {
		p.remove(s.path)
	} else {
		p.json(s.path, s.original, false)
	}
	p.remove(s.record)
	return p.err
}

func (s claudeSettings) install(p *plan, binary string) error {
	s.withholdMoved()
	v, err := core.DecodeJSON(bundled("claude/settings.json"))
	if err != nil {
		return err
	}
	defaults := core.Obj(v)
	line := core.Obj(defaults["statusLine"])
	line["command"] = withBinary(core.Str(line["command"]), binary)
	source := maps.Clone(s.original)
	if status := core.Obj(source["statusLine"]); status["command"] == "$HOME/.claude/statusline.sh" {
		status = maps.Clone(status)
		status["command"] = line["command"]
		source["statusLine"] = status
	}
	settings := core.Obj(merge(defaults, source))
	permissions := core.Obj(settings["permissions"])
	if permissions == nil {
		return invalidPermissions
	}
	for _, key := range []string{"ask", "allow", "deny"} {
		if permissions[key], err = mergedRules(key, defaults, source); err != nil {
			return err
		}
	}
	existed, ok := s.baseline["existed"].(bool)
	if !ok {
		existed = exists(s.path)
	}
	p.json(s.record, object{"installed": settings, "original": s.original, "moved": movedToGuard, "withheld": s.withheld, "existed": existed}, true)
	p.json(s.path, settings, true)
	return nil
}

// withholdMoved drops deny rules that the guard now enforces. Uninstalling
// puts them back.
func (s *claudeSettings) withholdMoved() {
	perms := core.Obj(s.original["permissions"])
	if !s.installed || core.Array(perms["deny"]) == nil {
		return
	}
	kept := []any{}
	for _, rule := range core.Array(perms["deny"]) {
		if !slices.Contains(movedToGuard, core.Str(rule)) || contains(core.Array(s.baseline["moved"]), rule) {
			kept = append(kept, rule)
		} else if !contains(s.withheld, rule) {
			s.withheld = append(s.withheld, rule)
		}
	}
	perms["deny"] = kept
}

func mergedRules(key string, from ...object) ([]string, error) {
	rules := map[string]bool{}
	for _, settings := range from {
		items, ok := core.Obj(settings["permissions"])[key]
		if !ok {
			continue
		}
		if core.Array(items) == nil {
			return nil, invalidPermissions
		}
		for _, rule := range core.Array(items) {
			s, ok := rule.(string)
			if !ok {
				return nil, errors.New("invalid permissions rule")
			}
			rules[s] = true
		}
	}
	return core.SortedKeys(rules), nil
}

var claudeBlock = marks{"<!-- >>> rkit managed block >>> -->", "<!-- <<< rkit managed block <<< -->"}

func init() {
	installers.Register(agent.Claude, installer{apply: installation.claude, prepare: preparePlugin, block: claudeBlock, learnings: func() string { return defaultLearnings }})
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
		cmd.Env = append(core.EnvWithout("CLAUDE_CONFIG_DIR", "PWD"), "CLAUDE_CONFIG_DIR="+dir, "PWD="+home)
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
		if err != nil || core.Array(value) == nil {
			return nil, errors.New(message)
		}
		return core.Array(value), nil
	}
	markets, err := list("Cannot list Claude Code marketplaces", "marketplace", "list", "--json")
	if err != nil {
		return nil, err
	}
	registered := false
	for _, entry := range markets {
		m := core.Obj(entry)
		if m["name"] != "rkit" {
			continue
		}
		actual, err := filepath.EvalSymlinks(core.Str(m["path"]))
		if m["source"] != "directory" || err != nil || actual != root {
			return nil, fmt.Errorf("Check the rkit marketplace. Expected the local directory %s", root)
		}
		registered = true
	}
	return func() error {
		data, err := core.ReadJSON(filepath.Join(share, ".claude-plugin/plugin.json"))
		if err != nil {
			return err
		}
		if core.Obj(data)["version"] != version {
			return errors.New("Bundled Claude plugin version differs from the CLI")
		}
		plugins, err := list("Cannot list Claude Code plugins", "list", "--json")
		if err != nil {
			return err
		}
		if !registered {
			if err := execute(plugin("marketplace", "add", share), "Cannot register Claude Code marketplace"); err != nil {
				return err
			}
		}
		const id = "rkit@rkit"
		action := "install"
		for _, item := range plugins {
			record := core.Obj(item)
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
