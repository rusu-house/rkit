package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/review"
	"slices"
	"strings"
	"testing"
	"time"
)

type result struct {
	stdout, stderr string
	code           int
}

var rkitBinary string

func TestMain(m *testing.M) {
	// A test invoked from a Git hook must never stage changes in the caller's index,
	// and tests must not read the caller's Git configuration, rkit state or Herdr terminal.
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "RKIT_") || strings.HasPrefix(key, "HERDR_") || key == "XDG_CONFIG_HOME" || key == "XDG_STATE_HOME" {
			os.Unsetenv(key)
		}
	}
	if dir, err := exec.Command("git", "--exec-path").Output(); err == nil {
		os.Setenv("PATH", strings.TrimSpace(string(dir))+string(os.PathListSeparator)+os.Getenv("PATH"))
	}

	dir, err := os.MkdirTemp("", "rkit-test-")
	if err != nil {
		panic(err)
	}
	rkitBinary = filepath.Join(dir, "rkit")
	cmd := exec.Command("go", "build", "-o", rkitBinary, ".")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	code := 1
	if cmd.Run() == nil {
		_ = exec.Command(rkitBinary, "--version").Run()
		code = m.Run()
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

func invoke(t *testing.T, dir, bin, stdin string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	if cmd.ProcessState.ExitCode() < 0 {
		t.Fatalf("abnormal exit: %v", cmd.ProcessState)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--quiet", "--allow-empty", "-m", "base"},
	} {
		if _, err := git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestStatusline(t *testing.T) {
	dir := repo(t)
	show := func(input string) {
		t.Helper()
		if got := invoke(t, dir, rkitBinary, input, "statusline"); got.code != 0 || got.stderr != "" {
			t.Errorf("%q: %+v", input, got)
		}
	}
	for _, input := range []string{"", "invalid", "null", "{}{}", "[]", "{}", string([]byte{0xff}),
		`{"model":{"display_name":"日本語"},"context_window":{"used_percentage":"3"}}`,
		`{"workspace":{"current_dir":null},"cwd":"/missing"}`,
		`{"cwd":"/","cost":{"total_cost_usd":0.125}}`,
		`{"cwd":"missing","rate_limits":{"seven_day":{"used_percentage":90,"resets_at":0}}}`,
		`{"workspace":{"current_dir":""},"model":{"display_name":""}}`,
		`{"context_window":{"used_percentage":1e400}}`,
	} {
		show(input)
	}
	for _, path := range []string{"./.", "a/.", "a/b/..", "./a//./.", "a/../."} {
		show(fmt.Sprintf(`{"cwd":%q}`, path))
	}
	for _, p := range []float64{-1, 0, 10.5, 69.99, 70, 79, 80, 89.9, 90, 99, 100, 125} {
		input := fmt.Sprintf(`{"context_window":{"used_percentage":%[1]v},"cost":{"total_cost_usd":1.239},"rate_limits":{"five_hour":{"used_percentage":%[1]v},"seven_day":{"used_percentage":%[1]v}}}`, p)
		show(input)
	}
}

func TestResetTime(t *testing.T) {
	for minutes, want := range map[int]string{0: "0m", 59: "59m", 60: "1h00m", 125: "2h05m", 1440: "1d0h", 1560: "1d2h"} {
		in := fmt.Sprintf(`{"rate_limits":{"five_hour":{"used_percentage":80,"resets_at":%d}}}`, minutes*60+1)
		var out bytes.Buffer
		statusline(strings.NewReader(in), &out, func() time.Time { return time.Unix(0, 0) })
		if !strings.HasSuffix(out.String(), " ("+want+")\n") {
			t.Errorf("minutes=%d: %q", minutes, out.String())
		}
	}
}

func TestFingerprint(t *testing.T) {
	dir := repo(t)
	check := func() string {
		t.Helper()
		got := invoke(t, dir, rkitBinary, "", "review", "fingerprint", "--cwd="+dir)
		digest, err := review.Fingerprint(dir)
		if err != nil || got.code != 0 || digest+"\n" != got.stdout || len(digest) != 64 {
			t.Fatalf("native result %q %v, CLI %v", digest, err, got)
		}
		return digest
	}
	clean := check()
	name := "空 白\nfile"
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte{0, 1, 2, 255}, 0600); err != nil {
		t.Fatal(err)
	}
	untracked := check()
	if err := os.Chmod(file, 0700); err != nil {
		t.Fatal(err)
	}
	executable := check()
	if err := os.Symlink("missing", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	linked := check()
	if _, err := git(dir, "add", "--", name); err != nil {
		t.Fatal(err)
	}
	staged := check()
	if err := os.WriteFile(file, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	modified := check()
	seen := map[string]bool{}
	for _, sum := range []string{clean, untracked, executable, linked, staged, modified} {
		if seen[sum] {
			t.Fatal("change was not detected")
		}
		seen[sum] = true
	}
	for _, tc := range []struct {
		code int
		args []string
	}{
		{0, []string{"--cwd", dir, "--expect", modified}}, {0, []string{"--help"}},
		{1, []string{"--expect=" + clean}}, {1, []string{"--expect="}}, {1, []string{"--cwd", "/nonexistent"}}, {1, []string{"extra"}},
		{2, []string{"--unknown"}}, {2, []string{"--cwd"}},
	} {
		if got := invoke(t, dir, rkitBinary, "", append([]string{"review", "fingerprint"}, tc.args...)...); got.code != tc.code {
			t.Errorf("%v: %+v", tc.args, got)
		}
	}
}

func TestRegistry(t *testing.T) {
	dir := t.TempDir()
	help := invoke(t, dir, rkitBinary, "", "--help")
	if help.code != 0 || help.stderr != "" || !strings.Contains(help.stdout, "session new") || strings.Contains(help.stdout, "review-gate") || strings.Contains(help.stdout, "pre-bash-guard") {
		t.Fatal(help)
	}
	for _, args := range [][]string{{"--version"}, {"unknown-command"}} {
		got := invoke(t, dir, rkitBinary, "", args...)
		want := 0
		if args[0] == "unknown-command" {
			want = 2
		}
		if got.code != want {
			t.Fatalf("%v: %v", args, got)
		}
	}
	seen := map[string]bool{}
	t.Setenv("RKIT_ADVISOR", "")
	for _, c := range commands {
		if c.run == nil {
			t.Fatalf("missing handler for %s", c.name)
		}
		if seen[c.name] {
			t.Fatalf("duplicate %s", c.name)
		}
		seen[c.name] = true
		if c.policy&skipAdvisor != 0 {
			if got := invoke(t, dir, rkitBinary, "{}", c.name); got != (result{}) {
				t.Fatalf("%s: %v", c.name, got)
			}
		}
	}
}

func TestCommandSurface(t *testing.T) {
	// The public names and order are observable by shell completions and tooling.
	const want = `launch setup install update uninstall
post-edit-format pre-bash-guard stop-verify statusline
herdr-mark-pane herdr-label-workspace memory-failure capture-failure capture-correction signals-reclassify
run-lifecycle stop-run-guard
codex-hook codex-ready claude-channel
advisor advisor-hook mcp-read-gate worker-write-gate worker-tools
land review-gate post-pr-created resume-runs pr-monitor
resume config session inbox worker review pr layout doctor memory`
	got := invoke(t, t.TempDir(), rkitBinary, "", "--list-commands")
	if got.code != 0 || got.stderr != "" || got.stdout != strings.Join(strings.Fields(want), "\n")+"\n" {
		t.Fatalf("unexpected command surface: %+v", got)
	}
	for _, name := range strings.Fields(got.stdout) {
		if lookup(name).run == nil {
			t.Errorf("no handler for %s", name)
		}
	}
}

// No executable from the developer's PATH is reachable, even on lookup failure.
func TestImplicitLaunch(t *testing.T) {
	for _, installed := range []bool{false, true} {
		home := t.TempDir()
		if installed {
			script := "#!/bin/sh\nprintf 'argc=%s caller=%s session=%s\\n' \"$#\" \"$RKIT_CALLER_SESSION\" \"$CLAUDE_CODE_SESSION_ID\"\nexit 17\n"
			if err := os.WriteFile(filepath.Join(home, "claude"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command(filepath.Join(home, "claude")).Run()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, rkitBinary)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=" + home, "RKIT_ROOT=" + home, "RKIT_CALLER_SESSION=caller", "CLAUDE_CODE_SESSION_ID=old"}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		got := result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
		if installed && (got.code != 17 || got.stdout != "argc=0 caller= session=\n" || got.stderr != "") {
			t.Fatalf("unexpected launch: %+v", got)
		}
		if !installed && (got.code != 2 || got.stdout != "" || got.stderr == "") {
			t.Fatalf("missing program: %+v", got)
		}
	}
}

func TestCLIDiagnostics(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LANG", "ja_JP.UTF-8")
	for _, tc := range []struct{ args, want string }{
		{"unknown-command", "Unknown command: unknown-command"},
		{"install --mode invalid", "--mode must be interactive or autonomous"},
		{"install --skills tmp", "Provide both --instructions and --skills"},
		{"launch --resume", "--resume requires a session ID"},
		{"worker unknown", "Unknown subcommand: unknown"},
		{"pr-monitor unknown", "Usage: rkit pr-monitor supervise DIR PANE | follow-push DIR"},
		{"doctor --model -x", "Specify only --model MODEL"},
		{"codex-ready --model -x", "Specify only --model MODEL"},
		{"codex-ready --model -x --model y", "Specify --model only once"},
		{"codex-ready --local --model y", "Choose at most one of --local, --model"},
		{"codex-ready --local --local", "Specify --local only once"},
		{"doctor --model=", "Missing value for --model"},
		{"memory catalog --issue=a --issue=b", "Specify --issue only once"},
		{"memory status --personal --personal", "Specify --personal only once"},
		{"review fingerprint --bad", "Unknown option: --bad"},
		{"review-gate fingerprint", "review-gate is a hook and takes no arguments. Use rkit review."},
		{"signals-reclassify --days nope", "--days requires an integer, got nope"},
	} {
		got := invoke(t, dir, rkitBinary, "", strings.Fields(tc.args)...)
		if got.code != 2 || got.stdout != "" || got.stderr != tc.want+"\n" {
			t.Errorf("%s: %+v", tc.args, got)
		}
	}
}

// Every public command parses its own arguments the same way. launch and resume
// are the exceptions because they pass unknown options to the agent.
func TestUnknownOptions(t *testing.T) {
	dir := t.TempDir()
	var check func(path []string, topic args.Topic)
	check = func(path []string, topic args.Topic) {
		path = append(slices.Clone(path), topic.Name)
		if len(topic.Children) == 0 {
			got := invoke(t, dir, rkitBinary, "", append(path, "-x")...)
			if got.code != 2 || !strings.Contains(got.stdout+got.stderr, "Unknown option: -x") {
				t.Errorf("%v: %+v", path, got)
			}
		}
		if topic.Pos != "" {
			path = append(path, dir)
		}
		for _, child := range topic.Children {
			check(path, child)
		}
	}
	for _, c := range commands {
		if c.topic != nil && c.name != "launch" && c.name != "resume" {
			check(nil, *c.topic)
		}
	}
}

func TestDashDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"-x", "-h", "--help"} {
		for _, input := range []string{
			"session show -- DIR", "session verify -- DIR", "session verify -- DIR -- true",
			"session baseline -- DIR -- true", "inbox -- DIR list", "worker guide -- DIR",
			"worker plan -- DIR", "land --dry-run -- DIR",
		} {
			got := invoke(t, dir, rkitBinary, "", strings.Fields(strings.ReplaceAll(input, "DIR", name))...)
			if got.code == 0 || strings.Contains(got.stdout, "Usage:") || strings.Contains(got.stderr, "Unknown option") || !strings.Contains(got.stderr, name) {
				t.Errorf("%s %s: %+v", input, name, got)
			}
		}
	}
}

func TestWorkSession(t *testing.T) {
	root := t.TempDir()
	t.Setenv("RKIT_STATE_DIR", filepath.Join(root, "state with spaces"))
	t.Setenv("RKIT_CALLER_SESSION", "chat-id")
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", args...)
		if got.code != code || (code == 0 && got.stderr != "") {
			t.Fatalf("%v: %+v", args, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	for _, args := range [][]string{
		{"session", "new"}, {"session", "new", " "}, {"session", "restore", "--session-start"},
		{"session", "list", "--apply"}, {"session", "typo"}, {"resume"}, {"config", "unknown"},
	} {
		call(2, args...)
	}
	if got := call(0, "session"); got != "No unfinished sessions." {
		t.Fatal(got)
	}
	if _, err := os.Stat(os.Getenv("RKIT_STATE_DIR")); !os.IsNotExist(err) {
		t.Fatal("listing or invalid input created state")
	}
	dir := call(0, "session", "new", "確認する", "--acceptance", "A", "--acceptance", "B")
	data, err := os.ReadFile(filepath.Join(dir, "run.json"))
	var record struct {
		ID          string `json:"run_id"`
		Coordinator struct {
			Session string `json:"session_id"`
		} `json:"coordinator"`
		Acceptance []string `json:"acceptance_criteria"`
	}
	if err != nil || json.Unmarshal(data, &record) != nil || record.ID != filepath.Base(dir) || record.Coordinator.Session != "chat-id" || strings.Join(record.Acceptance, ",") != "A,B" {
		t.Fatalf("%s: %v", data, err)
	}
	before := call(0, "session", "show", dir)
	for _, args := range [][]string{{"session"}, {"session", "list"}, {"resume-runs", "--list"}} {
		if got := call(0, args...); !strings.Contains(got, dir) || !strings.Contains(got, "確認する") {
			t.Fatal(got)
		}
	}
	if got := call(0, "session", "show", dir); got != before {
		t.Fatal("listing changed the session")
	}
	t.Setenv("RKIT_RUN_DIR", dir)
	call(2, "session", "done", dir, "self approval")
	t.Setenv("RKIT_RUN_DIR", "")
	call(2, "session", "done", dir, " ")
	call(2, "session", "done", dir, "result", "--actor", "hook")
	call(1, "session", "done", dir, "stale", "--expected-revision", "1")
	call(0, "session", "done", dir, "verified", "--expected-revision", "0")
	call(1, "session", "cancel", dir, "too late")
	other := call(0, "session", "new", "another task")
	if out := call(0, "session", "cancel", other, "scope changed"); !strings.Contains(out, "cancelled") || !strings.Contains(out, "scope changed") {
		t.Fatal(out)
	}
	if got := call(0, "session"); got != "No unfinished sessions." {
		t.Fatal(got)
	}
	if got := call(0, "session", "show", dir); !strings.Contains(got, "completed") {
		t.Fatal(got)
	}
	t.Setenv("RKIT_ADVISOR", "1")
	if got := call(0, "session"); got != "" {
		t.Fatalf("advisor listed sessions: %s", got)
	}
}

func TestCloneLauncher(t *testing.T) {
	dir := t.TempDir()
	recorder := filepath.Join(dir, "record args")
	if err := os.WriteFile(recorder, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_BIN", recorder)
	launcher, err := filepath.Abs("../../rkit.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   []string
		launch bool
	}{
		{[]string{"install", "--dry-run"}, false},
		{[]string{"update", "--check"}, false},
		{[]string{"uninstall", "--dry-run"}, false},
		{[]string{"session", "new", "one goal"}, false},
		{[]string{"--list-commands"}, false},
		{nil, true},
		{[]string{"update the tests"}, true},
		{[]string{"--", "update"}, true},
		{[]string{"--agent", "codex", "install"}, true},
	} {
		got := invoke(t, dir, launcher, "", tc.args...)
		want := tc.args
		if tc.launch {
			want = append([]string{"launch"}, want...)
		}
		if got != (result{stdout: strings.Join(want, "\n") + "\n"}) {
			t.Errorf("%q: %+v", tc.args, got)
		}
	}
}

func TestShortCommands(t *testing.T) {
	dir := repo(t)
	for _, tc := range [][2]string{
		{"resume chat-id --agent codex --dry-run", "launch --resume chat-id --agent codex --dry-run"},
		{"resume chat-id --agent claude --dry-run", "launch --resume chat-id --agent claude --dry-run"},
	} {
		got := invoke(t, dir, rkitBinary, "", strings.Fields(tc[0])...)
		want := invoke(t, dir, rkitBinary, "", strings.Fields(tc[1])...)
		if got.code != 0 || got != want {
			t.Errorf("%v: %+v, want %+v", tc, got, want)
		}
	}
	for _, name := range []string{"worker", "review", "pr", "inbox", "layout"} {
		got := invoke(t, dir, rkitBinary, "{}", name)
		if got.code != 0 || !strings.Contains(got.stdout, "rkit "+name) {
			t.Errorf("%s should display help: %+v", name, got)
		}
	}
}
