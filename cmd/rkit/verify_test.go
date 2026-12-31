package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"rkit/internal/testkit"
	"slices"
	"strings"
	"testing"
)

func TestSessionVerification(t *testing.T) {
	t.Parallel()
	root := repo(t)
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	testkit.Setenv(t, "HERDR_ENV", "0")
	testkit.Setenv(t, "CHECK_RESULT", "0")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("check", `#!/bin/sh
[ "$1" = "two words" ] || exit 8
echo test-output-only
exit "$CHECK_RESULT"
`)
	write("changes", "#!/bin/sh\necho changed >> generated\nexit \"$CHECK_RESULT\"\n")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
		if got.code != code {
			t.Fatalf("%v: want %d, got %+v", args, code, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	const check = `./check "two words"`
	call(1, "init", filepath.Join(root, "local", "task"), "--run-id", "task", "--kind", "manual", "--objective", "test", "--cwd", root, "--check", check)
	call(1, "new", "invalid", "--check", "   ")
	call(1, "new", "invalid", "--check", check, "--check", "./check 'two words'")
	dir := call(0, "new", "login", "--acceptance", "works offline", "--check", check, "--check", "git diff --check")
	if out := call(0, "list"); !strings.Contains(out, "session verify") || !strings.Contains(out, dir) {
		t.Fatal(out)
	}
	if out := call(10, "verify", dir); !strings.Contains(out, "pending") || !strings.Contains(out, "works offline") {
		t.Fatal(out)
	}
	call(1, "done", dir, "no checks")
	for _, action := range []string{"update", "checkpoint"} {
		call(1, action, dir, "--actor", "coordinator", "--state", "completed", "--summary", "unverified")
	}
	call(1, "verify", dir, "--", "./changes")
	if _, err := os.Stat(filepath.Join(root, "generated")); !os.IsNotExist(err) {
		t.Fatal("executed undeclared command")
	}
	test := func(code int) { t.Helper(); call(code, "verify", dir, "--", "./check", "two words") }
	testkit.Setenv(t, "RKIT_RUN_DIR", dir)
	test(1)
	testkit.Setenv(t, "RKIT_RUN_DIR", "")
	test(0)
	call(1, "done", dir, "missing second")
	call(0, "verify", dir, "--", "git", "diff", "--check")
	if out := call(0, "verify", dir); !strings.Contains(out, `"ready": true`) {
		t.Fatal(out)
	}
	testkit.Setenv(t, "CHECK_RESULT", "7")
	test(7)
	if out := call(0, "brief", dir, "--current"); !strings.Contains(out, `"failed"`) || !strings.Contains(out, `"ready":false`) {
		t.Fatal(out)
	}
	call(1, "done", dir, "failed rerun")
	testkit.Setenv(t, "CHECK_RESULT", "0")
	test(0)
	write("new-file", "new")
	if out := call(10, "verify", dir); !strings.Contains(out, "stale") {
		t.Fatal(out)
	}
	call(1, "done", dir, "worktree changed")
	test(0)
	call(0, "verify", dir, "--", "git", "diff", "--check")
	git("add", "new-file")
	call(1, "done", dir, "index changed")
	test(0)
	call(0, "verify", dir, "--", "git", "diff", "--check")
	call(0, "done", dir, "passed")
	test(1)
	for _, name := range []string{"events.jsonl", "status.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.Contains(string(data), "test-output-only") {
			t.Fatalf("unexpected log content in %s: %v", name, err)
		}
	}
	dirty := call(0, "new", "mutating command", "--check", "./changes")
	call(1, "verify", dirty, "--", "./changes")
	call(1, "done", dirty, "worktree changed during check")
	testkit.Setenv(t, "CHECK_RESULT", "7")
	call(7, "verify", dirty, "--", "./changes")
	call(0, "cancel", dirty, "stop")
}

func TestVerificationScope(t *testing.T) {
	t.Parallel()
	root := repo(t)
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	dir := filepath.Join(t.TempDir(), "scope")
	call := func(cwd string, want int, args ...string) string {
		t.Helper()
		got := invoke(t, cwd, rkitBinary, "", append([]string{"session"}, args...)...)
		if got.code != want {
			t.Errorf("%v: want %d, got %+v", args, want, got)
		}
		return got.stdout
	}
	call(root, 0, "init", dir, "--run-id", "scope", "--kind", "manual", "--objective", "test", "--cwd", ".", "--check", "git diff --check")
	other := t.TempDir()
	if b, err := exec.Command("git", "clone", "-q", "--no-local", root, other).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, b)
	}
	call(other, 1, "verify", dir, "--", "git", "diff", "--check")
	call(root, 0, "verify", dir, "--", "git", "diff", "--check")
	call(other, 0, "brief", dir)
	if out := call(other, 1, "brief", dir, "--current"); out != "" {
		t.Fatal("reported verification outside the session worktree", out)
	}
	before := call(root, 0, "show", dir)
	call(other, 1, "done", dir, "wrong repository")
	for _, action := range []string{"update", "checkpoint"} {
		call(root, 1, action, dir, "--actor", "coordinator", "--state", "completed", "--summary", "retry", "--increment-attempt")
	}
	if after := call(root, 0, "show", dir); before != after {
		t.Fatal("rejected completion changed session state")
	}
	call(root, 0, "update", dir, "--actor", "coordinator", "--state", "running", "--summary", "retry", "--increment-attempt")
	call(root, 1, "done", dir, "previous attempt")
	if out := call(root, 0, "brief", dir, "--current"); !strings.Contains(out, `"git diff --check":"stale"`) {
		t.Fatal(out)
	}
	call(root, 0, "verify", dir, "--", "git", "diff", "--check")
	call(root, 0, "done", dir, "current attempt")
	before = call(root, 0, "show", dir)
	call(root, 1, "done", dir, "replace")
	for _, action := range []string{"update", "checkpoint"} {
		call(root, 1, action, dir, "--actor", "coordinator", "--state", "completed", "--summary", "replace")
	}
	if call(root, 0, "show", dir) != before {
		t.Fatal("overwrote completed record")
	}
}

func TestVerificationThroughSymlink(t *testing.T) {
	t.Parallel()
	root := repo(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	testkit.Setenv(t, "PWD", link)
	run := func(argv ...string) string {
		t.Helper()
		got := invoke(t, link, rkitBinary, "", append([]string{"session"}, argv...)...)
		if got.code != 0 {
			t.Fatalf("%v: %+v", argv, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	dir := run("new", "test", "--check", "git diff --check")
	run("verify", dir, "--", "git", "diff", "--check")
	run("done", dir, "ok")
	scoped := filepath.Join(t.TempDir(), "scoped")
	run("init", scoped, "--run-id", "scoped", "--kind", "manual", "--objective", "test", "--cwd", ".", "--check", "git diff --check")
	other := t.TempDir()
	if b, err := exec.Command("git", "clone", "-q", "--no-local", root, other).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, b)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if got := invoke(t, link, rkitBinary, "", "session", "verify", scoped, "--", "git", "diff", "--check"); got.code != 1 {
		t.Fatalf("accepted redirected path: %+v", got)
	}
}

func TestVerificationUsesActualFiles(t *testing.T) {
	t.Parallel()
	for _, nested := range []bool{false, true} {
		name := "line-endings"
		if nested {
			name = "dirty-submodule"
		}
		t.Run(name, func(t *testing.T) {
			root := repo(t)
			testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
			g := func(dir string, args ...string) {
				t.Helper()
				if _, err := git(dir, args...); err != nil {
					t.Fatalf("%v: %v", args, err)
				}
			}
			write := func(file, contents string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, file), []byte(contents), 0700); err != nil {
					t.Fatal(err)
				}
			}
			file := "input"
			after := "pass\r\n"
			if nested {
				g(root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", repo(t), "lib")
				file = "lib/input"
				after = "broken\n"
				write(file, "initial\n")
				g(filepath.Join(root, "lib"), "add", "input")
				g(filepath.Join(root, "lib"), "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "add input")
			} else {
				write(".gitattributes", "input text eol=lf\n")
				write(file, "pass\n")
			}
			g(root, "add", ".")
			g(root, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "setup")
			write(file, "pass\n")
			call := func(code int, args ...string) string {
				t.Helper()
				got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
				if got.code != code {
					t.Fatalf("%v: %+v", args, got)
				}
				return strings.TrimSpace(got.stdout)
			}
			dir := call(0, "new", "verify source", "--check", "grep ^pass$ "+file)
			call(0, "verify", dir, "--", "grep", "^pass$", file)
			write(file, after)
			call(10, "verify", dir)
			call(1, "done", dir, "stale")
			if nested {
				g(root, "submodule", "deinit", "-q", "-f", "--", "lib")
				if err := os.MkdirAll(filepath.Join(root, "lib", ".git"), 0700); err != nil {
					t.Fatal(err)
				}
				call(1, "verify", dir)
			}
		})
	}
}

func TestVerificationUnstagedReplacement(t *testing.T) {
	t.Parallel()
	for _, paths := range [][2]string{{"config", "config/default"}, {"module/main", "module"}} {
		t.Run(paths[0], func(t *testing.T) {
			root := repo(t)
			testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
			write := func(path, content string) {
				t.Helper()
				p := filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(paths[0], "base")
			if _, err := git(root, "add", "."); err != nil {
				t.Fatal(err)
			}
			if _, err := git(root, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "base"); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(root, paths[0])); err != nil {
				t.Fatal(err)
			}
			if parent := filepath.Dir(paths[0]); parent != "." {
				if err := os.Remove(filepath.Join(root, parent)); err != nil {
					t.Fatal(err)
				}
			}
			write(paths[1], "pass")
			call := func(code int, args ...string) string {
				t.Helper()
				got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
				if got.code != code {
					t.Fatalf("%v: %+v", args, got)
				}
				return strings.TrimSpace(got.stdout)
			}
			dir := call(0, "new", "verify refactor", "--check", "grep pass "+paths[1])
			call(0, "verify", dir, "--", "grep", "pass", paths[1])
			write(paths[1], "broken")
			call(10, "verify", dir)
			call(1, "done", dir, "stale")
			write(paths[1], "pass")
			if paths[0] == "config" {
				nested := filepath.Join(root, paths[0])
				for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "inner"}} {
					if _, err := git(nested, args...); err != nil {
						t.Fatal(err)
					}
				}
				call(0, "verify", dir, "--", "grep", "pass", paths[1])
				write(paths[1], "broken")
				call(10, "verify", dir)
				call(1, "done", dir, "stale")
				write(paths[1], "pass")
			}
			call(0, "done", dir, "verified")
		})
	}
}

func TestProjectVerification(t *testing.T) {
	t.Parallel()
	root := repo(t)
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	testkit.Setenv(t, "HERDR_ENV", "0")
	g := func(args ...string) {
		t.Helper()
		if _, err := git(root, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
		if got.code != code {
			t.Fatalf("%v: want %d, got %+v", args, code, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	if err := os.Mkdir(filepath.Join(root, ".rkit"), 0700); err != nil {
		t.Fatal(err)
	}
	const file = ".rkit/verification.json"
	const enforce = `{"mode":"enforce","checks":["sh check"],"inputs":["check"]}`
	const off = `{"mode":"off"}`
	const script = "grep pass source\n"
	publish := func(policy string) {
		write(file, policy)
		g("add", ".")
		g("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "policy")
		g("update-ref", "refs/remotes/origin/trunk", "HEAD")
	}
	g("update-ref", "refs/remotes/origin/main", "HEAD")
	g("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	write("check", script)
	write("source", "pass")
	publish(enforce)
	initDir := filepath.Join(t.TempDir(), "task")
	call(1, "init", initDir, "--run-id", "task", "--kind", "task", "--cwd", "", "--objective", "test")
	call(0, "init", initDir, "--run-id", "task", "--kind", "task", "--cwd", ".", "--objective", "test")
	call(1, "done", initDir, "no check")
	free := filepath.Join(t.TempDir(), "child")
	if err := os.Mkdir(free, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "current")
	if err := os.Symlink(free, link); err != nil {
		t.Fatal(err)
	}
	via := filepath.Join(t.TempDir(), "via")
	call(0, "init", via, "--run-id", "via", "--kind", "task", "--cwd", link+"/..", "--objective", "test", "--check", "true")
	call(0, "verify", via, "--", "true")
	call(1, "done", via, "missing project check")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	write(file, off)
	dir := call(0, "new", "fix", "--check", "true")
	call(0, "verify", dir, "--", "true")
	if out := call(10, "verify", dir); !strings.Contains(out, "origin/trunk") || !strings.Contains(out, "sh check") {
		t.Fatal(out)
	}
	call(1, "done", dir, "unverified")
	write("check", "exit 0\n")
	call(1, "verify", dir, "--", "sh", "check")
	g("add", "check")
	write("check", script)
	call(1, "verify", dir, "--", "sh", "check")
	call(1, "done", dir, "index changed")
	g("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "changed check")
	g("add", "check")
	call(1, "verify", dir, "--", "sh", "check")
	g("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "restore check")
	call(0, "verify", dir, "--", "true")
	call(0, "verify", dir, "--", "sh", "check")
	call(0, "done", dir, "complete")
	dir = call(0, "new", "fix")
	call(1, "checkpoint", dir, "--actor", "coordinator", "--state", "completed", "--summary", "missing")
	call(0, "verify", dir, "--", "sh", "check")
	g("update-ref", "refs/remotes/origin/trunk", "refs/remotes/origin/main")
	call(1, "brief", dir, "--current")
	call(1, "done", dir, "policy disappeared")
	call(0, "cancel", dir, "policy changed")
	publish(`{"mode":"observe","checks":["false","true"],"inputs":["check"]}`)
	write("check", "different")
	advice := filepath.Join(t.TempDir(), "advice")
	opts := []string{"init", advice, "--run-id", "advice", "--kind", "task", "--cwd", root, "--objective", "test"}
	call(0, opts...)
	call(1, append(opts, "--check", "false")...)
	call(0, "done", advice, "optional")
	dir = call(0, "new", "observe", "--check", "'true'")
	if out := call(0, "brief", dir); !strings.Contains(out, `"observe_only":["false"]`) {
		t.Fatal(out)
	}
	if out := call(0, "list"); !strings.Contains(out, "Required checks (1)") || !strings.Contains(out, "Optional checks (1)") {
		t.Fatal(out)
	}
	if out := call(10, "verify", dir); !strings.Contains(out, "warning") {
		t.Fatal(out)
	}
	call(1, "verify", dir, "--", "false")
	call(1, "done", dir, "manual check missing")
	call(0, "verify", dir, "--", "true")
	out := call(0, "brief", dir, "--current")
	for _, field := range []string{`"observe_only":["false"]`, `"false":"failed"`, `"'true'":"passed"`, `"ready":true`, `"warning":`} {
		if !strings.Contains(out, field) {
			t.Fatal(out)
		}
	}
	call(0, "done", dir, "failed optional check")
	dir = call(0, "new", "advice")
	if out := call(0, "list"); !strings.Contains(out, "Optional checks (2)") || strings.Contains(out, "Required checks") {
		t.Fatal(out)
	}
	call(0, "done", dir, "no checks")
	if out := call(0, "stats"); !strings.Contains(out, "duration_ms") || !strings.Contains(out, "failed") {
		t.Fatal(out)
	}
	publish(`{"mode":"observe","checks":["true"]}`)
	dir = call(0, "new", "stale")
	call(0, "verify", dir, "--", "true")
	write("source", "edit")
	call(0, "done", dir, "stale but optional")
	dir = call(0, "new", "pass")
	call(0, "verify", dir, "--", "true")
	call(0, "done", dir, "pass")
	publish(`{"mode":"observe","checks":["true"],"inputs":["absent"]}`)
	dir = call(0, "new", "missing input")
	call(0, "verify", dir, "--", "true")
	call(0, "done", dir, "advisory")
	dir = call(0, "new", "unavailable")
	// Missing checkout context must not block an advisory-only session.
	if got := invoke(t, t.TempDir(), rkitBinary, "", "session", "done", dir, "outside project"); got.code != 0 {
		t.Fatal(got)
	}
	var stats struct{ Observe map[string]int }
	if err := json.Unmarshal([]byte(call(0, "stats", "--days", "7")), &stats); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int{"sessions": 6, "checks_pending": 2, "checks_stale": 1, "checks_failed": 1, "checks_passed": 3, "policy_changed": 3, "would_block": 4, "pass": 1, "unknown": 1} {
		if stats.Observe[key] != want {
			t.Fatalf("%s want %d: %v", key, want, stats.Observe)
		}
	}
	publish(`{"mode":"enforce","mode":"off"}`)
	call(1, "new", "invalid")
	publish(off)
	write(file, enforce)
	dir = call(0, "new", "no project checks")
	call(0, "done", dir, "ok")
}

func TestReportFields(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	testkit.Setenv(t, "RKIT_STATE_DIR", state)
	testkit.Setenv(t, "HERDR_ENV", "0")
	call := func(args ...string) string {
		t.Helper()
		got := invoke(t, state, rkitBinary, "", args...)
		if got.code != 0 {
			t.Fatal(args, got)
		}
		return got.stdout
	}
	start := func(name string) string {
		t.Helper()
		dir := filepath.Join(state, "runs", "repo", name)
		call("session", "init", dir, "--run-id", name, "--kind", "implement", "--objective", "change", "--cwd", state)
		call("session", "update", dir, "--state", "running", "--actor", "hook", "--summary", "started", "--expected-revision", "0", "--increment-attempt", "--worker-json", `{"name":"implementer","role":"implementer"}`)
		return dir
	}
	guard := func(dir string, code int, event map[string]any) {
		t.Helper()
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		testkit.Setenv(t, "RKIT_RUN_DIR", dir)
		testkit.Setenv(t, "RKIT_ROLE", "implementer")
		if got := invoke(t, state, rkitBinary, string(data), "stop-run-guard"); got.code != code {
			t.Fatal(event, got)
		}
		testkit.Setenv(t, "RKIT_RUN_DIR", "")
		testkit.Setenv(t, "RKIT_ROLE", "")
	}
	stop := func(name, report string) string {
		t.Helper()
		dir := start(name)
		guard(dir, 0, map[string]any{"session_id": "s", "last_assistant_message": report})
		data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var records []map[string]any
	log := stop("bare", "PARTIAL: --password ab --api-key\nTried: x\nOptions: y")
	if !strings.Contains(log, "password [REDACTED] --api-key") {
		t.Fatal(log)
	}
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		var e map[string]any
		if json.Unmarshal([]byte(line), &e) == nil && e["outcome_fields"] != nil {
			records = append(records, e)
		}
	}
	if len(records) != 1 || !reflect.DeepEqual(records[0]["outcome_fields"], map[string]any{"verified": false}) {
		t.Fatal(log)
	}
	silent := start("silent")
	guard(silent, 2, map[string]any{"session_id": "s"})
	guard(silent, 0, map[string]any{"session_id": "s", "stop_hook_active": true})
	stop("checked", "DONE\n確かめたこと: make check")
	stop("noted", "DONE\n未検証: Windows での動作")
	if log := stop("stated", "DONE\r\n## 確かめたこと\r\n- make check --password\r\n【未検証】SAMPLE_ONLY\r\n- --password SAMPLE_ONLY での動作"); strings.Contains(log, "SAMPLE_ONLY") {
		t.Fatal(log)
	}
	controls := start("controls")
	for _, code := range []int{2, 0} {
		guard(controls, code, map[string]any{"session_id": "s", "last_assistant_message": "\x00\x01\x7f\u009b"})
	}
	var stats struct {
		Fields map[string]struct {
			Reports    int
			Verified   int      `json:"missing_verified"`
			Unverified int      `json:"missing_unverified"`
			Ratio      float64  `json:"missing_ratio"`
			Notes      []string `json:"unverified"`
		} `json:"report_fields"`
	}
	out := call("session", "stats", "--days", "1")
	if err := json.Unmarshal([]byte(out), &stats); err != nil {
		t.Fatal(err)
	}
	got := stats.Fields["implementer"]
	noted := slices.Index(got.Notes, "未検証: Windows での動作")
	if got.Reports != 4 || got.Verified != 2 || got.Unverified != 2 || got.Ratio != 0.75 || len(got.Notes) != 2 || noted < 0 || !strings.Contains(got.Notes[1-noted], "での動作") || strings.Contains(out, "SAMPLE_ONLY") {
		t.Fatalf("%+v", stats)
	}
}
