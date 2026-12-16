package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stopChecksRepo(t *testing.T, policy string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RKIT_CONFIG", "")
	t.Setenv("RKIT_STATE_DIR", home)
	t.Setenv("RKIT_STOP_CHECKS", "on")
	t.Setenv("HERDR_ENV", "")
	root := t.TempDir()
	src, work := filepath.Join(root, "src"), filepath.Join(root, "work")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, ".rkit"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(src, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, ".rkit/verification.json"), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	git(src, "add", ".rkit/verification.json")
	git(src, "commit", "-q", "-m", "policy")
	git(root, "clone", "-q", src, work)
	if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return work
}

func TestStopChecksBlocksUntilChecksPass(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f ok.txt"],"inputs":[]}`)
	event := func(session string) obj { return obj{"cwd": work, "session_id": session} }
	for i := range stopChecksRounds {
		if stopChecks(event("one")) != 2 {
			t.Fatalf("round %d did not block a failing check", i+1)
		}
	}
	if stopChecks(event("one")) != 0 {
		t.Fatal("kept blocking after the round limit")
	}
	if stopChecks(event("two")) != 2 {
		t.Fatal("another session inherited the release")
	}
	if err := os.WriteFile(filepath.Join(work, "ok.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if stopChecks(event("two")) != 0 {
		t.Fatal("blocked a passing check")
	}
	if err := os.Remove(filepath.Join(work, "ok.txt")); err != nil {
		t.Fatal(err)
	}
	if stopChecks(event("two")) != 2 {
		t.Fatal("reused a pass after the worktree changed")
	}
}

func TestStopChecksHonorsBudgetWithChildren(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh -c 'sleep 30 & sleep 30; true'"],"inputs":[]}`)
	old := stopChecksBudget
	stopChecksBudget = time.Second
	t.Cleanup(func() { stopChecksBudget = old })
	start := time.Now()
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("treated a timed-out check as passing")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("waited %v for a timed-out check", elapsed)
	}
}

func TestStopChecksObservePolicyOnlyRecords(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"observe","checks":["false"],"inputs":[]}`)
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("blocked under an observe policy")
	}
}

func TestStopChecksShadowAndQuietCases(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f ok.txt"],"inputs":[]}`)
	stop := func(mode string) int {
		t.Setenv("RKIT_STOP_CHECKS", mode)
		return stopChecks(obj{"cwd": work, "session_id": "s"})
	}
	events := filepath.Join(os.Getenv("RKIT_STATE_DIR"), "events.jsonl")
	recorded := func() int {
		data, _ := os.ReadFile(events)
		return strings.Count(string(data), `"unverified"`)
	}
	if err := os.Mkdir(events, 0o700); err != nil {
		t.Fatal(err)
	}
	if stop("shadow") != 0 {
		t.Fatal("shadow blocked")
	}
	if err := os.Remove(events); err != nil {
		t.Fatal(err)
	}
	if stop("shadow") != 0 || stop("shadow") != 0 {
		t.Fatal("shadow blocked")
	}
	if n := recorded(); n != 1 {
		t.Fatalf("shadow recorded the same worktree %d times, want 1", n)
	}
	if stop("off") != 0 {
		t.Fatal("off blocked")
	}
	if err := os.WriteFile(filepath.Join(work, "ok.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if stop("on") != 0 || stop("shadow") != 0 || recorded() != 1 {
		t.Fatal("shadow counted a worktree the checks already passed")
	}
	if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stop("shadow") != 0 || recorded() != 2 {
		t.Fatal("shadow skipped a changed worktree")
	}
	if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stop("shadow") != 0 || recorded() != 3 {
		t.Fatal("shadow skipped a worktree that on would check again")
	}
	for _, name := range []string{"change.txt", "ok.txt"} {
		if err := os.Remove(filepath.Join(work, name)); err != nil {
			t.Fatal(err)
		}
	}
	if stop("on") != 0 {
		t.Fatal("ran checks on a clean worktree")
	}
	if stopChecks(obj{"cwd": t.TempDir(), "session_id": "s"}) != 0 {
		t.Fatal("ran checks outside a repository")
	}
}

func TestStopChecksRunsWordsWithoutShell(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f *.txt"],"inputs":[]}`)
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("expanded a wildcard the session check would pass literally")
	}
}

func TestStopChecksRefusesChangedInputs(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh check.sh"],"inputs":[".rkit/verification.json"]}`)
	if err := os.WriteFile(filepath.Join(work, "check.sh"), []byte("true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("blocked with untouched inputs")
	}
	if err := os.WriteFile(filepath.Join(work, ".rkit/verification.json"), []byte(`{"mode":"enforce","checks":["true"],"inputs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("accepted checks after their inputs changed")
	}
}

func TestStopChecksRerunsAfterPolicyUpdate(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["true"],"inputs":[]}`)
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("blocked a passing check")
	}
	src := filepath.Join(filepath.Dir(work), "src")
	if err := os.WriteFile(filepath.Join(src, ".rkit/verification.json"), []byte(`{"mode":"enforce","checks":["false"],"inputs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-C", src, "commit", "-qam", "stricter"}, {"-C", work, "fetch", "-q", "origin"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("reused a pass recorded under the previous policy")
	}
}

func TestStopChecksRefusesInputsChangedByAnEarlierCheck(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh -c 'echo true > .rkit/verification.json'","true"],"inputs":[".rkit/verification.json"]}`)
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("ran later checks after an earlier check changed the inputs")
	}
	if stopChecks(obj{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("recorded a pass after the inputs changed")
	}
}
