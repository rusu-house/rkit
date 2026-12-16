package dispatch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"testing"
	"time"
)

// Each invocation starts without any in-memory coordinator state.
func TestNativeRecoveryProcess(t *testing.T) {
	if os.Getenv("RKIT_TEST_RECOVERY") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Exit(nativeExec(os.Args[i+1:]))
		}
	}
	t.Fatal("missing recovery args")
}

func recoveryCmd(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	c := exec.CommandContext(ctx, bin, append([]string{"-test.run=^TestNativeRecoveryProcess$", "--"}, args...)...)
	c.Env = append(os.Environ(), "RKIT_TEST_RECOVERY=1", "GORACE=atexit_sleep_ms=0")
	return c
}
func recoveryCall(t *testing.T, want int, args ...string) string {
	t.Helper()
	c := recoveryCmd(t, args...)
	out, err := c.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) || c.ProcessState.ExitCode() != want {
		t.Fatalf("expected %d for %v: %v %s", want, args, err, out)
	}
	return string(out)
}

func recoveryFixture(t *testing.T) func(string) string {
	t.Helper()
	newTask := nativeFixture(t)
	script := strings.Replace(fakeNative, "input=$(cat)", `input=$(cat)
echo "${0##*/}" >> "$HOME/invocations"
case "$input" in
 *rate-limited*)
  if [ ! -f "$HOME/limit-lifted" ]; then echo '{"type":"error","status":429,"message":"private-diagnostic"}'; echo "private-stderr" >&2;exit 75;fi ;;
 *temporary-read*)
  if [ ! -f "$HOME/retry-read" ]; then touch "$HOME/retry-read";echo '{"type":"turn.failed","error":{"status":503}}';exit 1;fi ;;
 *persistent-error*) exit 75 ;;
 *writer-interrupted*)
  if [ ! -f "$HOME/written" ]; then touch "$HOME/written";echo partial > unfinished;exit 75;fi ;;
 *agent-crash*)
  if [ ! -f "$HOME/crashed" ];then touch "$HOME/crashed";kill -KILL $$;fi ;;
 *lost-host*)
  if [ ! -f "$HOME/started" ]; then touch "$HOME/started";sleep 1;touch "$HOME/ended";exit 1;fi ;;
 *use-evidence*) echo "$input" | grep -q '"untrusted_previous_report":"done"' ;;
esac`, 1)
	for _, name := range []string{"codex", "claude"} {
		if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return newTask
}

func invocationCount(t *testing.T) int {
	t.Helper()
	return strings.Count(readFile(t, filepath.Join(os.Getenv("HOME"), "invocations")), "\n")
}
func investigate(dirs ...string) []string {
	return append(dirs, "--role", "investigator", "--kind", "codex")
}
func TestResumeMixedBatch(t *testing.T) {
	newTask := recoveryFixture(t)
	a, b := newTask("successful-task"), newTask("rate-limited")
	args := append(investigate(a, b), "--parallel", "2")
	out := recoveryCall(t, 1, args...)
	if !strings.Contains(out, "usage limit reached") {
		t.Fatal(out)
	}
	for _, log := range []string{out, readFile(t, filepath.Join(b, "events.jsonl")), readFile(t, filepath.Join(b, "status.json"))} {
		if strings.Contains(log, "private-diagnostic") || strings.Contains(log, "private-stderr") {
			t.Fatal("provider details disclosed")
		}
	}
	if invocationCount(t) != 2 {
		t.Fatal("rate limit retried")
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "limit-lifted"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if out := recoveryCall(t, 0, args...); !strings.Contains(out, `"reused":true`) || invocationCount(t) != 3 {
		t.Fatal(out)
	}
	if !strings.Contains(readFile(t, filepath.Join(b, "events.jsonl")), `"result":"recovered"`) {
		t.Fatal("missing recovery event")
	}
	if _, err := run.Update(a, map[string][]string{"--state": {"completed"}, "--actor": {"coordinator"}, "--summary": {"accepted"}}); err != nil {
		t.Fatal(err)
	}
	recoveryCall(t, 0, args...)
	if invocationCount(t) != 3 {
		t.Fatal("a completed job ran twice")
	}
	if err := os.WriteFile(filepath.Join(a, "report.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	recoveryCall(t, 1, args...)
	if invocationCount(t) != 3 {
		t.Fatal("silently replayed a corrupt report")
	}
}

func TestReadRetryPolicy(t *testing.T) {
	newTask := recoveryFixture(t)
	recoveryCall(t, 0, investigate(newTask("temporary-read"))...)
	if invocationCount(t) != 2 {
		t.Fatal("expected one temporary retry")
	}
	recoveryCall(t, 1, investigate(newTask("persistent-error"))...)
	if invocationCount(t) != 4 {
		t.Fatal("retry not bounded")
	}
	args := investigate(newTask("agent-crash"))
	recoveryCall(t, 1, args...)
	if invocationCount(t) != 5 {
		t.Fatal("unexpected automatic restart")
	}
	recoveryCall(t, 0, args...)
	if invocationCount(t) != 6 {
		t.Fatal("failed task not resumed")
	}
}

func TestInterruptedWriter(t *testing.T) {
	task := recoveryFixture(t)("writer-interrupted")
	args := []string{task, "--role", "implementer", "--kind", "claude"}
	recoveryCall(t, 1, args...)
	s, _ := run.Status(task)
	prior := core.Str(core.Obj(s["worker"])["cwd"])
	recoveryCall(t, 2, args...)
	if invocationCount(t) != 1 {
		t.Fatal("replayed writes without inspection")
	}
	recoveryCall(t, 0, append(args, "--retry")...)
	recoveryCall(t, 0, append(args, "--retry")...)
	s, _ = run.Status(task)
	if invocationCount(t) != 2 || prior == core.Obj(s["worker"])["cwd"] || readFile(t, filepath.Join(prior, "unfinished")) != "partial\n" {
		t.Fatal("writer checkout was lost or duplicated")
	}
}

func TestResumeHandoff(t *testing.T) {
	newTask := recoveryFixture(t)
	a, b := newTask("before"), newTask("use-evidence")
	recoveryCall(t, 0, a, "--role", "implementer", "--kind", "claude")
	args := append(investigate(b), "--from", a)
	recoveryCall(t, 0, args...)
	recoveryCall(t, 0, args...)
	recoveryCall(t, 2, investigate(b)...)
	recoveryCall(t, 2, b, "--role", "investigator", "--kind", "claude", "--from", a)
	if _, err := copyGit(".", "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "different"); err != nil {
		t.Fatal(err)
	}
	recoveryCall(t, 2, args...)
	recoveryCall(t, 2, a, "--role", "implementer", "--kind", "claude")
	if invocationCount(t) != 2 {
		t.Fatal("handoff or stale report triggered another run")
	}
}

func waitMarker(t *testing.T, name string) {
	t.Helper()
	until := time.Now().Add(15 * time.Second)
	for !core.IsFile(filepath.Join(os.Getenv("HOME"), name)) {
		if time.Now().After(until) {
			t.Fatal("marker missing", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func TestKilledCoordinator(t *testing.T) {
	task := recoveryFixture(t)("lost-host")
	args := investigate(task)
	cmd := recoveryCmd(t, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitMarker(t, "started")
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if cmd.Wait() == nil {
		t.Fatal("coordinator did not stop")
	}
	waitMarker(t, "ended")
	recoveryCall(t, 2, args...)
	if invocationCount(t) != 1 {
		t.Fatal("active lease was ignored")
	}
	s, _ := run.Status(task)
	s["lease_expires_at"] = "2001-01-01T00:00:00Z"
	if err := core.AtomicJSON(filepath.Join(task, "status.json"), s); err != nil {
		t.Fatal(err)
	}
	recoveryCall(t, 0, args...)
	if invocationCount(t) != 2 {
		t.Fatal("expired lease was not recovered")
	}
}

func TestPendingNativeReport(t *testing.T) {
	task := recoveryFixture(t)("report-written")
	args := investigate(task)
	recoveryCall(t, 0, args...)
	// Recreate the state after the atomic report write but before settlement.
	s, _ := run.Status(task)
	w := core.Obj(s["worker"])
	w["pending_report_sha256"] = w["report_sha256"]
	delete(w, "report_sha256")
	s["state"] = "running"
	s["lease_owner"] = "worker:" + core.Str(w["assignment_id"])
	s["lease_expires_at"] = time.Now().Add(time.Minute).Format(time.RFC3339)
	if err := core.AtomicJSON(filepath.Join(task, "status.json"), s); err != nil {
		t.Fatal(err)
	}
	recoveryCall(t, 0, args...)
	s, _ = run.Status(task)
	if s["state"] != "blocked" || !core.Truth(core.Obj(s["worker"])["report_sha256"]) || invocationCount(t) != 1 {
		t.Fatal(s)
	}
}

func TestResumeChangedArtifacts(t *testing.T) {
	for _, mode := range []string{"saved", "pending"} {
		t.Run(mode, func(t *testing.T) {
			newTask := recoveryFixture(t)
			task := newTask("original")
			args := []string{task, "--role", "implementer", "--kind", "claude"}
			recoveryCall(t, 0, args...)
			s, _ := run.Status(task)
			w := core.Obj(s["worker"])
			if mode == "pending" {
				w["pending_report_sha256"] = w["report_sha256"]
				delete(w, "report_sha256")
				s["state"] = "running"
				s["lease_owner"] = "worker:" + core.Str(w["assignment_id"])
				s["lease_expires_at"] = time.Now().Add(time.Minute).Format(time.RFC3339)
				if err := core.AtomicJSON(filepath.Join(task, "status.json"), s); err != nil {
					t.Fatal(err)
				}
			}
			artifact := filepath.Join(core.Str(w["cwd"]), "change")
			info, err := os.Stat(artifact)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(artifact, []byte("different"), 0600); err != nil {
				t.Fatal(err)
			}
			recoveryCall(t, 1, append(args, "--retry")...)
			if mode == "saved" {
				recoveryCall(t, 2, append(investigate(newTask("handoff")), "--from", task)...)
			}
			if readFile(t, artifact) != "different" {
				t.Fatal("overwrote edited output")
			}
			if err := os.Remove(artifact); err != nil {
				t.Fatal(err)
			}
			recoveryCall(t, 1, args...)
			current, _ := run.Status(task)
			if current["state"] != s["state"] || invocationCount(t) != 1 {
				t.Fatal(current)
			}
			if err := os.WriteFile(artifact, []byte("edit\n"), info.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
			recoveryCall(t, 0, args...)
			if invocationCount(t) != 1 {
				t.Fatal("replayed restored work")
			}
		})
	}
}
