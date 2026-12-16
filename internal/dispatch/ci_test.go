package dispatch

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"testing"
	"time"
)

func TestCIDiagnosisHandoff(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	exe := filepath.Join(bin, "rkit")
	if data, err := exec.Command("go", "build", "-o", exe, "../../cmd/rkit").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, data)
	}
	for name, body := range map[string]string{"herdr": fakeHerdr} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "runs", "ledger", "ci")
	env := []string{"PATH=" + bin, "HOME=" + root, "RKIT_ROOT=" + root, "RKIT_STATE_DIR=" + root, "RKIT_RECEIPT_SECONDS=0", "RKIT_WORKER_REAP=off", "BIND=yes", "ACTIVITY=working"}
	invoke := func(want int, input object, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = root
		cmd.Env = env
		if input != nil {
			cmd.Stdin = strings.NewReader(core.Compact(input))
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
	route := object{"role": "ci-manager", "kind": "claude", "settings": filepath.Join(root, "ci.json"), "cwd_kind": "run-dir", "brief": "Diagnose CI", "write": false}
	trigger := object{"pr_url": url, "worker_routing": route}
	invoke(0, nil, "session", "init", dir, "--run-id", "ci", "--kind", "github-ci", "--objective", "diagnose checks", "--cwd", root, "--trigger-json", core.Compact(trigger))
	invoke(0, nil, "worker", "start", dir, "--role", "ci-manager", "--coordinator-pane", "owner", "--split-pane", "owner")
	s, err := run.Status(dir)
	if err != nil || core.Obj(s["worker_session"])["session_id"] != "bound" {
		t.Fatalf("unbound: %v %v", s, err)
	}
	w := core.Obj(s["worker"])
	env = append(env, "RKIT_RUN_DIR="+dir, "RKIT_ROLE=ci-manager", "HERDR_PANE_ID=p", "RKIT_WORKER_ID="+core.Str(w["name"]), "RKIT_ASSIGNMENT_ID="+core.Str(w["assignment_id"]))
	invoke(0, object{"session_id": "bound", "last_assistant_message": "The build failed. Awaiting the coordinator."}, "stop-run-guard")
	s, err = run.Status(dir)
	if err != nil || s["state"] != "blocked" || s["summary"] != "CI failure diagnosis returned to coordinator" || !core.IsFile(filepath.Join(dir, "report.md")) {
		t.Fatalf("stop lost the diagnosis: %v %v", s, err)
	}
	notices := core.Array(s["inbox_messages"])
	if len(notices) != 1 || core.Obj(notices[0])["kind"] != "report" || !strings.Contains(core.Str(core.Obj(notices[0])["body"]), "report.md") {
		t.Fatalf("coordinator got no report notice: %v", notices)
	}
	if report := readFile(t, filepath.Join(dir, "report.md")); !strings.Contains(report, "The build failed. Awaiting the coordinator.") {
		t.Fatalf("report lost the diagnosis: %q", report)
	}
	calls := readFile(t, filepath.Join(root, "calls"))
	if strings.Count(calls, "agent start") != 1 || strings.Count(calls, "agent prompt") != 1 {
		t.Fatal(calls)
	}
}
