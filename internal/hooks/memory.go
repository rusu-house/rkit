package hooks

import (
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"rkit/internal/memory"
	"strings"
)

const lookup = "rkit memory catalog --issue "

func memoryTask(event object) string {
	if id := core.Str(event["turn_id"]); strings.TrimSpace(id) != "" {
		return id
	}
	return core.Str(event["session_id"])
}

func memoryContext(event object, path, category string) []string {
	ids := memory.Notify(core.Str(event["cwd"]), path, category, memoryTask(event))
	var lines []string
	for _, id := range ids {
		if memory.AgentIssue(id) {
			lines = append(lines, lookup+id)
		}
	}
	return lines
}

// Only attribute single, local checks to the hook's repository. The wider
// heuristic for unverified signals also accepts wrappers and compound commands.
var localCheck = regexp.MustCompile(`^(go (test|vet|build)( \./\.\.\.)?|cargo (test|clippy|check|build)|npm (run )?(test|build|lint|typecheck)|pytest|python3? -m (pytest|unittest)|tsc( --noEmit)?)$`)

func manifest(cwd, name string) []byte {
	path := filepath.Join(cwd, name)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

// Recognize only simple, unambiguous Cargo manifests. Do not infer a
// workspace from comments or an ordinary package description.
func singleCargoPackage(data []byte) bool {
	pkg := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "\"\"\"") || strings.Contains(line, strings.Repeat("'", 3)) {
			return false
		}
		key, _, _ := strings.Cut(line, "=")
		key, _, _ = strings.Cut(key, "#")
		key = strings.TrimSpace(key)
		if key == "[package]" {
			pkg = true
		}
		if strings.Contains(key, "workspace") || strings.Contains(key, "\\") {
			return false
		}
	}
	return pkg
}

// Tools that search parents for a project can otherwise attribute an
// enclosing repository's failure to a nested checkout.
func localTarget(cwd, cmd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	tool, _, _ := strings.Cut(cmd, " ")
	var files []string
	switch tool {
	case "npm":
		// A workspace or a script that dispatches other commands cannot be
		// attributed from the hook's working directory alone.
		data := manifest(cwd, "package.json")
		raw, err := core.DecodeJSON(data)
		pkg := core.Obj(raw)
		if _, workspace := pkg["workspaces"]; err != nil || workspace {
			return false
		}
		scripts := core.Obj(pkg["scripts"])
		name := cmd[strings.LastIndexByte(cmd, ' ')+1:]
		if scripts["pre"+name] != nil || scripts["post"+name] != nil {
			return false
		}
		switch core.Str(scripts[name]) {
		case "jest", "vitest", "vitest run", "node --test", "tsc", "tsc --noEmit", "eslint .":
			return true
		}
		return false
	case "cargo":
		return singleCargoPackage(manifest(cwd, "Cargo.toml"))
	case "go":
		if _, err := os.Lstat(filepath.Join(cwd, "go.work")); !os.IsNotExist(err) {
			return false
		}
		files = []string{"go.mod"}
	case "tsc":
		files = []string{"tsconfig.json"}
	case "pytest", "python", "python3":
		files = []string{"pytest.ini", "pyproject.toml", "setup.cfg", "tox.ini"}
	}
	for _, file := range files {
		if info, err := os.Lstat(filepath.Join(cwd, file)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// The standard failure hook classifies in memory. It never enables the
// optional command/output log collected by capture-failure.
func failureMemory(event object) []string {
	if event["tool_name"] != "Bash" || event["hook_event_name"] != "PostToolUseFailure" || event["is_interrupt"] == true {
		return nil
	}
	input := core.Obj(event["tool_input"])
	for _, v := range []object{event, input} {
		for _, key := range []string{"workdir", "work_dir", "working_directory", "cwd", "cwd_override"} {
			if dir, ok := v[key]; ok && dir != nil && core.Str(dir) != core.Str(event["cwd"]) {
				return nil
			}
		}
	}
	cmd := strings.TrimSpace(core.Str(input["command"]))
	if !localCheck.MatchString(cmd) || !localTarget(core.Str(event["cwd"]), cmd) {
		return nil
	}
	cat, _ := failure(cmd, core.ToolOutput(event))
	if cat == "" {
		cat = category(cmd, 0)
	}
	if cat == "" {
		return nil
	}
	return memoryContext(event, "", cat)
}

func emitMemory(name string, lines []string) {
	if len(lines) == 0 {
		return
	}
	data, _ := core.EncodeJSON(object{"hookSpecificOutput": object{"hookEventName": name, "additionalContext": strings.Join(lines, "\n")}}, false)
	os.Stdout.Write(data)
}

// Ignore arbitrary subprocess text. Reconstruct each lookup from the same
// closed vocabulary used by the catalog instead of relaying hook stdout.
func editContexts(out string) []string {
	value, err := core.DecodeJSON([]byte(out))
	if err != nil {
		return nil
	}
	h := core.Obj(core.Obj(value)["hookSpecificOutput"])
	if h["hookEventName"] != "PostToolUse" {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(core.Str(h["additionalContext"]), "\n") {
		id, ok := strings.CutPrefix(line, lookup)
		if !ok || !memory.AgentIssue(id) {
			return nil
		}
		lines = append(lines, lookup+id)
	}
	return lines
}
