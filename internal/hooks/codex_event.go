package hooks

import (
	assets "ai-harness"
	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

var embeddedExit = regexp.MustCompile(`(?m)^Process exited with code\s+(-?\d+)\s*$`)
var numericExit = regexp.MustCompile(`^-?\d+$`)
var patchPath = regexp.MustCompile(`(?m)^\*\*\* (Add File|Update File|Delete File|Move to): (.+)$`)

func osReason(err error) string {
	var code syscall.Errno
	if !errors.As(err, &code) {
		return err.Error()
	}
	reason := code.Error()
	return fmt.Sprintf("%s%s (os error %d)", strings.ToUpper(reason[:1]), reason[1:], code)
}
func codexHome() (string, error) {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir, nil
	}
	home := os.Getenv("HOME")
	const prefix = "Cannot locate the Codex config directory (~/.codex): "
	if home == "" {
		return "", errors.New(prefix + noHome)
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf(prefix+"Invalid HOME (%s). Set an absolute path.", home)
	}
	return filepath.Join(home, ".codex"), nil
}

func truth(v any) bool {
	switch value := v.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case json.Number:
		n, _ := value.Float64()
		return n != 0
	case []any:
		return len(value) > 0
	case object:
		return len(value) > 0
	}
	return true
}

func normalize(event object) error {
	if event == nil {
		return errors.New("hook input must be an object")
	}
	switch event["tool_name"] {
	case "exec_command", "shell", "shell_command":
		event["tool_name"] = "Bash"
	case "request_user_input":
		event["tool_name"] = "AskUserQuestion"
	}
	input := obj(event["tool_input"])
	if input == nil && truth(event["tool_input"]) {
		return errors.New("tool_input must be an object")
	}
	if _, ok := input["command"]; !ok {
		if cmd, ok := input["cmd"]; ok {
			input["command"] = cmd
		}
	}
	if event["hook_event_name"] != "PostToolUse" {
		return nil
	}
	response := obj(event["tool_response"])
	if s, ok := event["tool_response"].(string); ok {
		response = object{"output": s}
	}
	if response == nil {
		return nil
	}
	code := response["exit_code"]
	var digits string
	if code == nil {
		text := strings.Join([]string{str(response["output"]), str(response["stdout"]), str(response["stderr"])}, "\n")
		if m := embeddedExit.FindStringSubmatch(text); m != nil {
			digits = m[1]
		}
	} else {
		digits = str(code)
	}
	if numericExit.MatchString(digits) {
		if n, err := strconv.ParseInt(digits, 10, 64); err == nil {
			code = json.Number(strconv.FormatInt(n, 10))
		}
	}
	response["exit_code"] = code
	event["tool_response"] = response
	zero := false
	if number, ok := code.(json.Number); ok {
		n, _ := number.Float64()
		zero = n == 0
	}
	if code != nil && !zero && code != false {
		event["hook_event_name"] = "PostToolUseFailure"
	} else if code == nil && response["session_id"] != nil && event["tool_name"] == "Bash" {
		if input == nil {
			input = object{}
			event["tool_input"] = input
		}
		input["run_in_background"] = true
	}
	return nil
}

var required = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"}

func recordProbe(dir, eventName, exe string, event object) (string, error) {
	if eventName == "PreToolUse" || eventName == "PostToolUse" {
		cmd := str(obj(event["tool_input"])["command"])
		words, ok := agents.Words(cmd)
		if event["tool_name"] != "Bash" || strings.ContainsAny(cmd, "\n\r`$;&|<>()") || !ok || !slices.Equal(words, []string{"printf", "AI_HARNESS_PROBE"}) {
			if eventName == "PreToolUse" {
				return "Readiness probe only allows printf AI_HARNESS_PROBE", nil
			}
			return "", nil
		}
	}
	if !slices.Contains(required, eventName) && !slices.Contains([]string{"PreCompact", "PostCompact", "PostToolUseFailure", "SessionEnd"}, eventName) {
		return "", nil
	}
	receipt, err := core.EncodeJSON(object{"session_id": event["session_id"], "executable": exe}, false)
	if err != nil {
		return "", err
	}
	return "", os.WriteFile(filepath.Join(dir, eventName+".json"), receipt[:len(receipt)-1], 0666)
}

func guidance(event object) []string {
	if event["hook_event_name"] != "PreToolUse" {
		return nil
	}
	input := obj(event["tool_input"])
	var paths []string
	switch event["tool_name"] {
	case "Edit", "Write", "MultiEdit":
		paths = append(paths, str(input["file_path"]))
	case "apply_patch":
		patch, ok := input["command"].(string)
		if !ok {
			patch = str(input["patch"])
		}
		for _, m := range patchPath.FindAllStringSubmatch(patch, -1) {
			paths = append(paths, m[2])
		}
	}
	if len(paths) == 0 {
		return nil
	}
	var result []string
	for _, name := range []string{"security", "migrations"} {
		data, _ := assets.Files.ReadFile("shared/rules/" + name + ".md")
		header, body, ok := strings.Cut(string(data), "\n---\n")
		if !ok {
			result = append(result, strings.TrimSpace(string(data)))
			continue
		}
		if applies(header, paths) {
			result = append(result, strings.TrimSpace(body))
		}
	}
	return result
}

func applies(header string, paths []string) bool {
	list, ok := strings.CutPrefix(header, "---\npaths:\n")
	if !ok || list == "" {
		return true
	}
	for _, line := range strings.Split(list, "\n") {
		pattern, err := strconv.Unquote(strings.TrimPrefix(line, "  - "))
		if err != nil {
			return true
		}
		var needle string
		switch {
		case strings.HasSuffix(pattern, "/**"):
			needle = "/" + strings.TrimPrefix(strings.TrimSuffix(pattern, "/**"), "**/") + "/"
		case strings.HasPrefix(pattern, "**/*") && strings.HasSuffix(pattern, "*"):
			needle = strings.TrimSuffix(strings.TrimPrefix(pattern, "**/*"), "*")
		default:
			return true
		}
		if strings.ContainsAny(needle, "*.?[]") {
			return true
		}
		for _, path := range paths {
			if strings.Contains("/"+strings.ToLower(path)+"/", strings.ToLower(needle)) {
				return true
			}
		}
	}
	return false
}
