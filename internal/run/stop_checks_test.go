package run

import (
	"context"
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

func TestStopChecksReuseOnlyAnUnchangedPass(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh -c 'echo ran >> .git/checks'"],"inputs":[]}`)
	for _, session := range []string{"one", "two"} {
		if stopChecks(object{"cwd": work, "session_id": session}) != 0 {
			t.Fatal("passing check blocked")
		}
	}
	if b, err := os.ReadFile(filepath.Join(work, ".git/checks")); err != nil || string(b) != "ran\n" {
		t.Fatalf("unchanged tree: got %q, %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if stopChecks(object{"cwd": work, "session_id": "two"}) != 0 {
		t.Fatal("changed tree blocked")
	}
	if b, err := os.ReadFile(filepath.Join(work, ".git/checks")); err != nil || string(b) != "ran\nran\n" {
		t.Fatalf("changed tree: got %q, %v", b, err)
	}
}

func TestStopChecksBlocksUntilChecksPass(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f ok.txt"],"inputs":[]}`)
	event := func(session string) object { return object{"cwd": work, "session_id": session} }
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
	if stopChecks(event("one")) != 0 {
		t.Fatal("blocked a cached pass after the final repair")
	}
	if err := os.Remove(filepath.Join(work, "ok.txt")); err != nil {
		t.Fatal(err)
	}
	if stopChecks(event("two")) != 2 {
		t.Fatal("reused a pass after the worktree changed")
	}
	if stopChecks(event("one")) != 2 {
		t.Fatal("a past failure limit disabled later checks")
	}
}

func TestStopChecksIncludesUntrackedFilesHiddenByGitConfig(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["false"],"inputs":[]}`)
	if err := exec.Command("git", "-C", work, "config", "status.showUntrackedFiles", "no").Run(); err != nil {
		t.Fatal(err)
	}
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("missed an untracked change")
	}
}

func TestStopChecksRearmAfterFinalRepairOrCleanTree(t *testing.T) {
	for _, clean := range []bool{false, true} {
		work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f ok.txt"],"inputs":[]}`)
		if err := os.WriteFile(filepath.Join(work, ".git/info/exclude"), []byte("ok.txt\n"), 0600); err != nil {
			t.Fatal(err)
		}
		event := object{"cwd": work, "session_id": "same"}
		for range stopChecksRounds {
			if stopChecks(event) != 2 {
				t.Fatal("released too soon")
			}
		}
		dep, change := filepath.Join(work, "ok.txt"), filepath.Join(work, "change.txt")
		if clean {
			if err := os.Remove(change); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(dep, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if stopChecks(event) != 0 {
			t.Fatal("blocked after resolution")
		}
		if !clean {
			if err := os.Remove(dep); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(change, []byte("new work"), 0600); err != nil {
			t.Fatal(err)
		}
		if stopChecks(event) != 2 {
			t.Fatalf("old failures silenced the next task (clean=%t)", clean)
		}
	}
}

func TestStopChecksAcceptsRepairAtLimit(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f ok.txt"],"inputs":[]}`)
	event := object{"cwd": work, "session_id": "same"}
	for range stopChecksRounds {
		if stopChecks(event) != 2 {
			t.Fatal("released too soon")
		}
	}
	if err := os.WriteFile(filepath.Join(work, "ok.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if stopChecks(event) != 0 {
		t.Fatal("rejected final repair")
	}
	if err := os.Remove(filepath.Join(work, "ok.txt")); err != nil {
		t.Fatal(err)
	}
	if stopChecks(event) != 2 {
		t.Fatal("ignored a subsequent failure in the same session")
	}
}

func TestStopChecksHonorsBudgetWithChildren(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh -c 'sleep 30 & sleep 30; true'"],"inputs":[]}`)
	old := stopChecksBudget
	stopChecksBudget = time.Second
	t.Cleanup(func() { stopChecksBudget = old })
	start := time.Now()
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("treated a timed-out check as passing")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("waited %v for a timed-out check", elapsed)
	}
}

func TestStopCheckTimeoutKeepsCause(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, code := runStopCheck(ctx, t.TempDir(), "sh -c 'printf %020000d 1; sleep 5'")
	if code == 0 || !strings.Contains(out, "time budget") || strings.Contains(out, "000") {
		t.Fatalf("missing timeout or unexpected output: %.120s", out)
	}
}

func TestStopChecksWithoutExecution(t *testing.T) {
	for _, tc := range []struct {
		policy, mode string
		recorded     bool
	}{
		{"observe", "on", true}, {"enforce", "shadow", true}, {"enforce", "off", false},
	} {
		t.Run(tc.policy+"-"+tc.mode, func(t *testing.T) {
			work := stopChecksRepo(t, `{"mode":"`+tc.policy+`","checks":["touch ran"],"inputs":[]}`)
			t.Setenv("RKIT_STOP_CHECKS", tc.mode)
			for round := 1; round <= 2; round++ {
				if code := stopChecks(object{"cwd": work, "session_id": "s"}); code != 0 {
					t.Fatalf("round %d: blocked with exit %d", round, code)
				}
				if _, err := os.Stat(filepath.Join(work, "ran")); !os.IsNotExist(err) {
					t.Fatalf("round %d: executed a check", round)
				}
				state := os.Getenv("RKIT_STATE_DIR")
				if !tc.recorded {
					if _, err := os.Stat(filepath.Join(state, "events.jsonl")); !os.IsNotExist(err) {
						t.Fatalf("off mode wrote an event log: %v", err)
					}
					continue
				}
				log := events(state)
				if len(log) != 1 || log[0]["component"] != "stop-checks" || log[0]["rule"] != "unverified" || log[0]["mode"] != "shadow" {
					t.Fatalf("round %d: want one observation, got %v", round, log)
				}
			}
		})
	}
}

func TestStopChecksRetryFailedObservation(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["false"],"inputs":[]}`)
	state := filepath.Join(os.Getenv("RKIT_STATE_DIR"), "state")
	t.Setenv("RKIT_STATE_DIR", state)
	t.Setenv("RKIT_STOP_CHECKS", "shadow")
	log := filepath.Join(state, "events.jsonl")
	change := filepath.Join(work, "change.txt")
	observe := func(text string) {
		t.Helper()
		if err := os.WriteFile(change, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		if code := stopChecks(object{"cwd": work, "session_id": "s"}); code != 0 {
			t.Fatalf("shadow blocked: %d", code)
		}
	}
	observe("x")
	if err := os.Rename(log, log+".kept"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(log, 0o700); err != nil {
		t.Fatal(err)
	}
	observe("y")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(log+".kept", log); err != nil {
		t.Fatal(err)
	}
	observe("y")
	if len(events(state)) != 2 {
		t.Fatal("shadow skipped a worktree it failed to record")
	}
	observe("x")
	if len(events(state)) != 3 {
		t.Fatal("shadow skipped a worktree it recorded before the last one")
	}
}

func TestStopChecksSkipCleanAndNonRepository(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["false"],"inputs":[]}`)
	if err := os.Remove(filepath.Join(work, "change.txt")); err != nil {
		t.Fatal(err)
	}
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("ran checks on a clean worktree")
	}
	if stopChecks(object{"cwd": t.TempDir(), "session_id": "s"}) != 0 {
		t.Fatal("ran checks outside a repository")
	}
}

func TestStopChecksRunsWordsWithoutShell(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["test -f *.txt"],"inputs":[]}`)
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("expanded a wildcard the session check would pass literally")
	}
}

func TestStopChecksRefusesChangedInputs(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh check.sh"],"inputs":[".rkit/verification.json"]}`)
	if err := os.WriteFile(filepath.Join(work, "check.sh"), []byte("true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("blocked with untouched inputs")
	}
	if err := os.WriteFile(filepath.Join(work, ".rkit/verification.json"), []byte(`{"mode":"enforce","checks":["true"],"inputs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("accepted checks after their inputs changed")
	}
}

func TestStopChecksRerunsAfterPolicyUpdate(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["true"],"inputs":[]}`)
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 0 {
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
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("reused a pass recorded under the previous policy")
	}
}

func TestStopChecksRefusesInputsChangedByAnEarlierCheck(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh -c 'echo true > .rkit/verification.json'","touch later"],"inputs":[".rkit/verification.json"]}`)
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("ran later checks after an earlier check changed the inputs")
	}
	if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
		t.Fatal("recorded a pass after the inputs changed")
	}
	if _, err := os.Stat(filepath.Join(work, "later")); !os.IsNotExist(err) {
		t.Fatal("ran a later check with changed verification inputs")
	}
}

func TestStopChecksNeverCreditsAChangedWorktree(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["sh -c 'echo changed > change.txt'","touch later"],"inputs":[]}`)
	for range 2 {
		if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if stopChecks(object{"cwd": work, "session_id": "s"}) != 2 {
			t.Fatal("credited a check that rewrote the files under test")
		}
		if _, err := os.Stat(filepath.Join(work, "later")); !os.IsNotExist(err) {
			t.Fatal("ran a later check on different content")
		}
	}
}

func TestStopCheckDoesNotForwardOutput(t *testing.T) {
	const command = "sh -c 'printf %0200000d 1; echo HIDDEN >&2; exit 7'"
	diagnosis, code := runStopCheck(context.Background(), t.TempDir(), command)
	if code != 7 || !strings.Contains(diagnosis, "Rerun") || strings.Contains(diagnosis, "HIDDEN") || strings.Contains(diagnosis, "000") {
		t.Fatal("expected fixed diagnosis for a failing test", code, diagnosis)
	}
	diagnosis, code = runStopCheck(context.Background(), t.TempDir(), "./missing-HIDDEN")
	if code == 0 || !strings.Contains(diagnosis, "Cannot start") || strings.Contains(diagnosis, "HIDDEN") {
		t.Fatal("expected fixed diagnosis for missing executable", code, diagnosis)
	}
}
