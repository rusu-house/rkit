package hooks

import (
	"path/filepath"
	"rkit/internal/core"
	"testing"
)

func TestMemoryContexts(t *testing.T) {
	const good = lookup + "stale-check"
	for _, line := range []string{good, "private-marker", lookup + "unknown", lookup + "prefer-tests", good + "\nprivate-marker", good + "; other"} {
		data, _ := core.EncodeJSON(object{"hookSpecificOutput": object{"hookEventName": "PostToolUse", "additionalContext": line}}, false)
		got := editContexts(string(data))
		if line == good && (len(got) != 1 || got[0] != good) || line != good && len(got) != 0 {
			t.Fatal(line, got)
		}
	}
	if editContexts(good) != nil {
		t.Fatal("raw text accepted")
	}
	event := object{"session_id": "session", "tool_response": object{"session_id": "child"}}
	if memoryTask(event) != "session" {
		t.Fatal(event)
	}
	event["turn_id"] = "turn"
	if memoryTask(event) != "turn" {
		t.Fatal(event)
	}
}

func TestMemoryEditInputs(t *testing.T) {
	root := t.TempDir()
	for _, input := range []object{{"command": "*** Delete File: old"}, {"patch": "*** Update File: old"}, {"file_path": "old"}} {
		plan := steps(object{"hook_event_name": "PostToolUse", "tool_name": "apply_patch", "tool_input": input}, root)
		if len(plan) == 0 || plan[len(plan)-1] != (step{"memory-edit", filepath.Join(root, "old")}) {
			t.Fatal(plan)
		}
	}
}
