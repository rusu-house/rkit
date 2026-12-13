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
	if id := str(event["turn_id"]); strings.TrimSpace(id) != "" {
		return id
	}
	return str(event["session_id"])
}

func memoryContext(event object, path, category string) []string {
	ids := memory.Notify(str(event["cwd"]), path, category, memoryTask(event))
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
var localCheck = regexp.MustCompile(`^(go (test|vet|build)( \./\.\.\.)?|cargo (test|clippy|check|build)|(npm|pnpm|bun|yarn) (run )?(test|build|lint|typecheck)|make (check|test|build|lint|typecheck)|pytest|python3? -m (pytest|unittest)|tsc( --noEmit)?)$`)

// Tools that search parents for a project can otherwise attribute an
// enclosing repository's failure to a nested checkout.
func localTarget(cwd, cmd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	tool, _, _ := strings.Cut(cmd, " ")
	var files []string
	switch tool {
	case "npm", "pnpm", "yarn", "bun":
		files = []string{"package.json"}
	case "cargo":
		files = []string{"Cargo.toml"}
	case "go":
		files = []string{"go.mod", "go.work"}
	case "tsc":
		files = []string{"tsconfig.json"}
	case "make":
		files = []string{"Makefile", "makefile", "GNUmakefile"}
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
	input := obj(event["tool_input"])
	for _, v := range []object{event, input} {
		for _, key := range []string{"workdir", "work_dir", "working_directory", "cwd", "cwd_override"} {
			if dir, ok := v[key]; ok && dir != nil && str(dir) != str(event["cwd"]) {
				return nil
			}
		}
	}
	cmd := strings.TrimSpace(str(input["command"]))
	if !localCheck.MatchString(cmd) || !localTarget(str(event["cwd"]), cmd) {
		return nil
	}
	cat, _ := failure(cmd, responseText(event))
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
	h := obj(obj(value)["hookSpecificOutput"])
	if h["hookEventName"] != "PostToolUse" {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(str(h["additionalContext"]), "\n") {
		id, ok := strings.CutPrefix(line, lookup)
		if !ok || !memory.AgentIssue(id) {
			return nil
		}
		lines = append(lines, lookup+id)
	}
	return lines
}
