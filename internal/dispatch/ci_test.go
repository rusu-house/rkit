package dispatch

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Both GraphQL responses refer to the same commit. Changing CHECK_STATE
// simulates CI finishing between two invocations of the persisted watcher.
const fakeGH = `#!/bin/sh
[ "$1 $2" = "api graphql" ] || exit 1
case "$4" in
  *statusCheckRollup*)
    printf '{"data":{"repository":{"object":{"oid":"test-head","statusCheckRollup":{"contexts":{"nodes":[{"__typename":"StatusContext","context":"build","state":"%s"}],"pageInfo":{"hasNextPage":false}}}}}}}\n' "$CHECK_STATE" ;;
  *reviewThreads*)
    echo '{"data":{"viewer":{"login":"tester"},"repository":{"pullRequest":{"state":"OPEN","headRefOid":"test-head","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}}' ;;
  *) exit 1;;
esac
`

func TestWatchTimeoutThenCIFailure(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	exe := filepath.Join(bin, "rkit")
	if data, err := exec.Command("go", "build", "-o", exe, "../../cmd/rkit").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, data)
	}
	for name, body := range map[string]string{"gh": fakeGH, "herdr": fakeHerdr} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "runs", "ledger", "ci")
	env := []string{"PATH=" + bin, "HOME=" + root, "AI_HARNESS_ROOT=" + root, "AI_HARNESS_STATE_DIR=" + root, "AI_HARNESS_RECEIPT_SECONDS=0", "AI_HARNESS_WORKER_REAP=off", "BIND=yes", "ACTIVITY=working"}
	invoke := func(want int, input object, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = root
		cmd.Env = env
		if input != nil {
			cmd.Stdin = strings.NewReader(compact(input))
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
			t.Fatalf("%v: %v\n%s\n%s", args, err, &stdout, &stderr)
		}
		return stdout.String()
	}
	const url = "https://github.com/example/project/pull/9"
	storeRecord(t, root, "ci.json", object{"permissions": object{"allow": []string{"Read"}}})
	route := object{"role": "ci-manager", "kind": "claude", "settings": filepath.Join(root, "ci.json"), "cwd_kind": "run-dir", "brief": "Observe CI", "write": false}
	trigger := object{"pr_url": url, "worker_routing": route}
	invoke(0, nil, "run-state", "init", dir, "--run-id", "ci", "--kind", "github-ci", "--objective", "watch checks", "--cwd", root, "--trigger-json", compact(trigger))
	invoke(0, nil, "worker", "start", dir, "--role", "ci-manager", "--coordinator-pane", "owner", "--split-pane", "owner")
	s, err := status(dir)
	if err != nil || obj(s["worker_session"])["session_id"] != "bound" {
		t.Fatalf("unbound: %v %v", s, err)
	}
	w := obj(s["worker"])
	env = append(env, "AI_HARNESS_RUN_DIR="+dir, "AI_HARNESS_ROLE=ci-manager", "HERDR_PANE_ID=p", "AI_HARNESS_WORKER_ID="+str(w["name"]), "AI_HARNESS_ASSIGNMENT_ID="+str(w["assignment_id"]))
	watch := []string{"pr-watch", "watch", url, "--timeout", "1", "--interval", "10"}
	for _, tc := range []struct {
		check        string
		code         int
		event, state string
	}{
		{"PENDING", 13, "timeout", "waiting"}, {"FAILURE", 10, "ci-failed", "blocked"},
	} {
		if tc.check == "FAILURE" {
			watch[0] = "pr"
		}
		env = append(env, "CHECK_STATE="+tc.check)
		output := invoke(tc.code, nil, watch...)
		if !strings.Contains(output, tc.event) {
			t.Fatal(output)
		}
		hook := object{"session_id": "bound", "hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "tool_input": object{"command": quote(exe) + " " + strings.Join(watch, " ")}, "tool_response": object{"stdout": output}}
		invoke(0, hook, "run-lifecycle")
		s, err = status(dir)
		if err != nil || s["state"] != tc.state || num(s["attempt"]) != 1 || obj(s["worker"])["assignment_id"] != w["assignment_id"] {
			t.Fatalf("%s: %v, %v", tc.event, s, err)
		}
	}
	if s["summary"] != "PR checks failed" || len(array(s["inbox_messages"])) != 1 {
		t.Fatalf("failure not handed off: %v", s)
	}
	if !strings.Contains(readFile(t, filepath.Join(dir, "progress.md")), "failed: build") {
		t.Fatal("failure evidence missing")
	}
	invoke(0, object{"session_id": "bound", "last_assistant_message": "The build failed. Awaiting the coordinator."}, "stop-run-guard")
	s, err = status(dir)
	if err != nil || s["state"] != "blocked" || !regular(filepath.Join(dir, "report.md")) {
		t.Fatalf("stop lost the failed result: %v %v", s, err)
	}
	calls := readFile(t, filepath.Join(root, "calls"))
	if strings.Count(calls, "agent start") != 1 || strings.Count(calls, "agent prompt") != 1 {
		t.Fatal(calls)
	}
}
