// Package worker handles worker tool calls and permission decisions.
package worker

import (
	"ai-harness/internal/core"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type object = map[string]any

func str(v any) string { s, _ := v.(string); return s }
func obj(v any) object { o, _ := v.(object); return o }

const reads = "read search get list query find fetch lookup describe view history"
const writes = "send create update delete write post add remove set edit insert append upsert put replace rename submit publish upload apply approve reject revoke cancel kill execute exec invoke restart reopen rerun purge truncate flush refresh revert restore mark forward respond reset toggle enable disable assign resolve dismiss confirm accept decline subscribe react move copy save join leave connect disconnect drop press click fill navigate drag evaluate ask generate unlock pay buy register clear untrash unlabel unmark unpin unsubscribe uninstall"
const either = "label share comment commit order type store pin star book call transfer schedule reply archive import lock sync start stop close open vote install transition trash resume invite change push run patch merge trigger deploy grant"
const joins = "and then or to into"
const refusal = "This MCP tool is closed to workers. Only the read tools of the servers listed in read_mcp_servers are open. Say in your report what you needed it for."

func Run(name string, argv []string) int {
	if name == "worker-tools" {
		return tools(argv)
	}
	data, err := io.ReadAll(os.Stdin)
	event, decodeErr := core.DecodeJSON(data)
	if err != nil || decodeErr != nil {
		if err == nil && len(data) == 0 && (slices.Contains(argv, "--help") || slices.Contains(argv, "-h")) {
			usage := "mcp-read-gate [--worker-tools] [SERVER...]"
			if name == "worker-write-gate" {
				usage = "worker-write-gate SCRATCH [ROOT...]"
			}
			fmt.Println(usage, "(a PreToolUse hook: the tool call comes on stdin)")
			return 0
		}
		fmt.Fprintln(os.Stderr, name, "could not read the tool call")
		return 2
	}
	if name == "worker-write-gate" {
		return writeGate(obj(event), argv)
	}
	return readGate(obj(event), argv)
}

func decision(action, reason string) {
	b, _ := core.EncodeJSON(object{"hookSpecificOutput": object{
		"hookEventName": "PreToolUse", "permissionDecision": action, "permissionDecisionReason": reason,
	}}, false)
	os.Stdout.Write(b)
}

func denied(gate, rule, target, reason string) {
	_ = core.AppendEvent(core.StateRoot(), "component.fired", "hook", object{
		"component": gate, "rule": rule, "target": core.Sanitize(target, 120), "mode": "on",
	}, 0600)
	decision("deny", reason)
}

func readGate(event object, servers []string) int {
	tool := str(event["tool_name"])
	if !strings.HasPrefix(tool, "mcp__") {
		return 0
	}
	if admits(tool, obj(event["mcp_server"]), servers) {
		decision("allow", "read tool of an MCP server registered for workers")
	} else {
		denied("mcp-read-gate", "not-a-registered-read", tool, refusal)
	}
	return 0
}

func admits(tool string, server object, servers []string) bool {
	own := len(servers) > 0 && servers[0] == "--worker-tools"
	if own {
		servers = servers[1:]
	}
	name := str(server["name"])
	if name == "ai-harness" {
		return own && server["source"] == "dynamic" && (tool == "mcp__ai-harness__gh_read" || tool == "mcp__ai-harness__container_run")
	}
	if name == "" || !slices.Contains(servers, "*") && !slices.Contains(servers, name) {
		return false
	}
	prefix := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			return c
		}
		return '_'
	}, name)
	action, ok := strings.CutPrefix(tool, "mcp__"+prefix+"__")
	return ok && readOnly(action)
}

// Split camelCase, acronyms and digits before checking every verb.
func toolWords(action string) []string {
	upper := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	lower := func(c byte) bool { return c >= 'a' && c <= 'z' }
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	var words []string
	start := 0
	add := func(end int) {
		if end > start {
			words = append(words, strings.ToLower(action[start:end]))
		}
	}
	for i := 0; i < len(action); i++ {
		c := action[i]
		if !upper(c) && !lower(c) && !digit(c) {
			add(i)
			start = i + 1
			continue
		}
		if i == start {
			continue
		}
		prev := action[i-1]
		if digit(c) != digit(prev) || upper(c) && (lower(prev) || i+1 < len(action) && lower(action[i+1])) {
			add(i)
			start = i
		}
	}
	add(len(action))
	return words
}
func readOnly(action string) bool {
	read, joined := false, false
	for _, word := range toolWords(action) {
		matches := func(list string) bool { return strings.Contains(" "+list+" ", " "+word+" ") }
		if matches(writes) || matches(either) && (!read || joined) {
			return false
		}
		read = read || matches(reads)
		joined = joined || matches(joins)
	}
	return read
}

func writeGate(event object, argv []string) int {
	field := "file_path"
	switch event["tool_name"] {
	case "NotebookEdit":
		field = "notebook_path"
	case "Write", "Edit", "MultiEdit":
	default:
		return 0
	}
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "worker-write-gate was started without the folders it opens")
		return 2
	}
	roots := argv[1:]
	target := str(obj(event["tool_input"])[field])
	if inside(target, roots) || inside(target, []string{scratchpad(argv[0], event)}) {
		return 0
	}
	reason := "Workers write files only under: " + strings.Join(roots, ", ") + ", and in this session's scratchpad. Give an absolute path without \x60..\x60 inside one of them. Anywhere else is closed, whatever a settings file allows: say in your report what you needed to write there."
	home := os.Getenv("HOME")
	if filepath.IsAbs(home) && strings.HasPrefix(target, home+"/") {
		target = "~" + strings.TrimPrefix(target, home)
	}
	denied("worker-write-gate", "outside-roots", target, reason)
	return 0
}

func scratchpad(root string, event object) string {
	session := str(event["session_id"])
	dir, _ := filepath.Split(str(event["transcript_path"]))
	_, project := filepath.Split(strings.TrimRight(dir, "/"))
	for _, part := range []string{session, project} {
		if part == "" || part == "." || part == ".." || strings.Contains(part, "/") {
			return ""
		}
	}
	return filepath.Join(root, project, session, "scratchpad")
}

// Resolve existing parents, keeping missing children. A dangling link differs
// from a missing child because its destination can be outside the perimeter.
func resolve(path string) (string, error) {
	resolved := "/"
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", errors.New("parent traversal")
		}
		resolved = filepath.Join(resolved, part)
		fi, e := os.Lstat(resolved)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return "", e
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			resolved, e = filepath.EvalSymlinks(resolved)
			if e != nil {
				return "", e
			}
		}
	}
	return resolved, nil
}
func inside(path string, roots []string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	target, e := resolve(path)
	if e != nil {
		return false
	}
	for _, root := range roots {
		if filepath.IsAbs(root) && (target == root || strings.HasPrefix(target, strings.TrimRight(root, "/")+"/")) {
			return true
		}
	}
	return false
}
