package review

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"strings"
	"testing"
	"time"
)

// The stub only acknowledges messages through the worker hook. It never
// executes launch arguments or the body of a prompt.
const reviewTerminal = `#!/bin/sh
set -eu
printf '%s %s\n' "$1" "$2" >> "$HOME/calls"
case "$1 $2" in
 "pane get") printf '{"result":{"pane":{"pane_id":"%s","terminal_id":"term-%s"}}}\n' "$3" "$3";;
 "pane process-info") echo '{"result":{"process_info":{"shell_pid":1,"foreground_process_group_id":1}}}';;
 "pane split")
   for arg in "$@"; do
     case "$arg" in
       RKIT_*_ID=*|RKIT_RUN_DIR=*) printf '%s\n' "$arg" >> "$HOME/binding";;
     esac
   done
   echo '{"result":{"pane":{"pane_id":"reviewer"}}}';;
 "pane report-metadata"|"agent start") echo '{}';;
 "agent get")
   printf '{"result":{"agent":{"name":"%s","kind":"claude","pane_id":"reviewer","terminal_id":"term-reviewer","agent_status":"idle","interactive_ready":true}}}\n' "$3";;
 "agent prompt")
   case "$4" in
     "[HERDR-WORKER]"*)
       while IFS= read -r item; do export "$item"; done < "$HOME/binding"
       export HERDR_PANE_ID=reviewer RKIT_ROLE=reviewer
       case "$4" in *"$RKIT_ASSIGNMENT_ID"*) ;; *) exit 1;; esac
       printf '{"session_id":"session","hook_event_name":"UserPromptSubmit","prompt":"[HERDR-WORKER] Assignment %s."}\n' "$RKIT_ASSIGNMENT_ID" | rkit run-lifecycle > "$HOME/guide";;
     "An inbox follow-up"*) ;;
     *) exit 1;;
   esac
   echo '{}';;
 *) exit 1;;
esac
`

type sandbox struct {
	root, repo, bin, tools string
	env                    []string
}

var builtRkit string

func TestMain(m *testing.M) {
	testkit.Isolate()
	dir, err := os.MkdirTemp("", "rkit-review-test-")
	if err != nil {
		panic(err)
	}
	builtRkit = filepath.Join(dir, "rkit")
	cmd := exec.Command("go", "build", "-o", builtRkit, "../../cmd/rkit")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	code := 1
	if cmd.Run() == nil {
		_ = exec.Command(builtRkit, "--version").Run()
		code = m.Run()
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

func newSandbox(t *testing.T) sandbox {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, bin := filepath.Join(root, "project"), filepath.Join(root, "bin")
	for _, dir := range []string{repo, bin} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(builtRkit, filepath.Join(bin, "rkit")); err != nil {
		t.Fatal(err)
	}
	tools := testkit.GitDir
	herdr := filepath.Join(bin, "herdr")
	testkit.Command(t, herdr, reviewTerminal)
	write(t, filepath.Join(root, "shared/agents/worker-roles.json"), `{
   "roles":{"reviewer":{"profile":"review"}},
   "profiles":{"review":[{"kind":"claude","model":"fixture","effort":"high","write":false}]},
   "models":{"claude":"fixture"}
 }`)
	write(t, filepath.Join(root, "shared/agents/code-reviewer.md"), "Review the test change.")
	return sandbox{root, repo, bin, tools, []string{
		"HOME=" + root, "PATH=" + bin + ":" + tools, "RKIT_ROOT=" + root, "RKIT_STATE_DIR=" + filepath.Join(root, "state"),
		"RKIT_LAYOUT=column", "RKIT_RECEIPT_SECONDS=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file", "TMPDIR=" + root,
	}}
}

func (s sandbox) invoke(t *testing.T, code int, input string, extra []string, argv ...string) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	name := filepath.Join(s.bin, argv[0])
	if _, err := os.Stat(name); err != nil {
		name = filepath.Join(s.tools, argv[0])
	}
	cmd := exec.CommandContext(ctx, name, argv[1:]...)
	cmd.Env = append(s.env, extra...)
	cmd.Dir = s.repo
	cmd.Stdin = strings.NewReader(input)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
		calls, _ := os.ReadFile(filepath.Join(s.root, "calls"))
		t.Fatalf("%v: %v\nstdout: %s\nstderr: %s\ncalls: %s", argv, err, &out, &stderr, calls)
	}
	return strings.TrimSpace(out.String()), stderr.String()
}
func (s sandbox) git(t *testing.T, argv ...string) string {
	t.Helper()
	out, _ := s.invoke(t, 0, "", nil, append([]string{"git"}, argv...)...)
	return out
}
func (s sandbox) commit(t *testing.T, text string) string {
	t.Helper()
	write(t, filepath.Join(s.repo, "sample.txt"), text+"\n")
	s.git(t, "add", "sample.txt")
	s.git(t, "-c", "user.email=test@example.org", "-c", "user.name=Test", "commit", "-qm", text)
	return s.git(t, "rev-parse", "HEAD")
}

func (s sandbox) startFeature(t *testing.T, base string) {
	t.Helper()
	s.git(t, "update-ref", "refs/remotes/origin/main", base)
	s.git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s.git(t, "switch", "-qc", "feature")
}

func (s sandbox) localReviewOrigin(t *testing.T, base string) {
	t.Helper()
	// Fetch only from the local fixture. The push URL supplies the repository
	// identity for the review ledger and resolves to an absent local directory.
	s.git(t, "remote", "add", "origin", ".")
	s.git(t, "remote", "set-url", "--push", "origin", filepath.Join(s.root, "github.com/example/project.git"))
	s.startFeature(t, base)
}

func (s sandbox) reviewBranch(t *testing.T) (base, head string) {
	t.Helper()
	s.git(t, "init", "-q", "--template=", "-b", "main")
	base = s.commit(t, "base")
	s.localReviewOrigin(t, base)
	return base, s.commit(t, "change")
}

func (s sandbox) review(t *testing.T, code int, argv ...string) string {
	t.Helper()
	out, err := s.invoke(t, code, "", nil, append([]string{"rkit", "review"}, argv...)...)
	if code != 0 {
		return out + "\n" + err
	}
	return out
}

func decode(t *testing.T, text string) any {
	t.Helper()
	value, err := core.DecodeJSON([]byte(text))
	if err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return value
}

func (s sandbox) pending(t *testing.T, parent string) []any {
	t.Helper()
	response := core.Obj(decode(t, s.review(t, 0, "pending", parent)))
	reviewers, ok := response["reviewers"].([]any)
	if !ok {
		t.Fatalf("missing reviewer list: %v", response)
	}
	return reviewers
}

func onlyReviewer(t *testing.T, reviewers []any) object {
	t.Helper()
	if len(reviewers) != 1 || core.Obj(reviewers[0]) == nil {
		t.Fatalf("want a single reviewer, got %v", reviewers)
	}
	return core.Obj(reviewers[0])
}

// A quoted closing fence in a Markdown example must not hide the next
// required finding, even when another example immediately follows it.
const quotedEvidence = "```markdown\n> ```sh\n> echo test\n> ```\n```\n" +
	"**R2 / 境界 / 必ず直す / sample.txt:2**\n別の証拠\n```\ntest\n```\n"

func (s sandbox) verifySecondFinding(t *testing.T, parent string) {
	t.Helper()
	if msg := s.review(t, 1, "finish", parent, "--summary", "one finding left"); !strings.Contains(msg, "open-must-fix") || !strings.Contains(msg, "claude-R2") {
		t.Fatal(msg)
	}
	s.review(t, 0, "dispose", parent, "claude-R2", "--deferred", "fixture: disposition recorded")
}

func TestReviewCLI(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	base, first := s.reviewBranch(t)
	if msg := s.review(t, 1, "assess"); !strings.Contains(msg, "unclassified") {
		t.Fatal(msg)
	}
	if msg := s.review(t, 1, "start", "--focus", "write"); !strings.Contains(msg, "--focus") {
		t.Fatal(msg)
	}
	started := core.Obj(decode(t, s.review(t, 0, "start", "--coordinator-pane", "author", "--focus", "run")))
	parent := core.Str(started["review_run"])
	if parent == "" || started["head"] != first {
		t.Fatal(started)
	}
	rv := onlyReviewer(t, core.Array(started["reviewers"]))
	child := core.Str(rv["run_dir"])
	worker := core.Obj(read(child, "status.json")["worker"])
	checkout := core.Str(worker["cwd"])
	if rv["pane_id"] != "reviewer" || worker["private_review_copy"] != true || !strings.HasPrefix(checkout, child+"/") {
		t.Fatal(worker)
	}
	finish := func(code int, extra ...string) string {
		t.Helper()
		return s.review(t, code, append([]string{"finish", parent, "--summary", "integrated"}, extra...)...)
	}
	if early := finish(1); !strings.Contains(early, "report.md") {
		t.Fatal(early)
	}
	report := "DONE\n判定: 要修正 — 対象 " + first[:7] + "\n**R1 / 境界 / 必ず直す / `sample.txt:1`**\n失敗します。\n" + quotedEvidence
	event, err := core.EncodeJSON(object{"session_id": "session", "last_assistant_message": report}, false)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"RKIT_RUN_DIR=" + child, "RKIT_ROLE=reviewer", "RKIT_WORKER_ID=" + core.Str(rv["name"]), "RKIT_ASSIGNMENT_ID=" + core.Str(worker["assignment_id"]), "HERDR_PANE_ID=reviewer"}
	s.invoke(t, 0, string(event), env, "rkit", "stop-run-guard")
	s.review(t, 0, "finish", child, "--summary", "reviewed")
	if msg := finish(1, "--unverified", "unavailable"); !strings.Contains(msg, "open-must-fix") {
		t.Fatal(msg)
	}
	fixed := s.recordFix(t, parent, first)
	if msg := finish(1); !strings.Contains(msg, "unconfirmed-fix") {
		t.Fatal(msg)
	}
	sent := core.Obj(decode(t, s.review(t, 0, "rereview", parent)))
	if sent["head"] != fixed {
		t.Fatal(sent)
	}
	entry := onlyReviewer(t, core.Array(sent["reviewers"]))
	if core.Obj(entry["wake"])["state"] != "prompted" || entry["diff"] != "git diff "+first[:12]+".."+fixed[:12] {
		t.Fatal(entry)
	}
	if s.git(t, "-C", checkout, "rev-parse", "HEAD") != fixed {
		t.Fatal("private checkout did not advance")
	}
	if msg := s.review(t, 1, "rereview", parent); !strings.Contains(msg, "Reviewer busy") {
		t.Fatal(msg)
	}
	s.acknowledgeRecheck(t, child, env)
	answer := filepath.Join(s.root, "answer.md")
	write(t, answer, "判定: 合格 — 対象 "+fixed[:7]+"\n| R1 | 閉じた |\n")
	s.review(t, 0, "finish", child, "--summary", "verified", "--file", answer)
	if read(parent, requestsFile)["finished"] != nil {
		t.Fatal("head recorded before parent finished")
	}
	final := core.Obj(decode(t, finish(0)))
	if final["reviewed_head"] != fixed || core.Obj(read(parent, requestsFile)["finished"])["head"] != fixed || len(core.Array(core.Obj(final["findings"])["would_stop"])) != 0 {
		t.Fatal(final)
	}
	s.verifyStats(t, parent)
	log, _ := os.ReadFile(filepath.Join(s.root, "calls"))
	if bytes.Count(log, []byte("agent start\n")) != 1 || bytes.Count(log, []byte("agent prompt\n")) != 2 {
		t.Fatalf("%s", log)
	}
	s.verifyLand(t, parent, base, fixed)
}

func (s sandbox) recordFix(t *testing.T, parent, first string) string {
	t.Helper()
	if msg := s.review(t, 1, "rereview", parent); !strings.Contains(msg, "dispose") {
		t.Fatal(msg)
	}
	if msg := s.review(t, 1, "dispose", parent, "claude-R1", "missing", "--deferred", "later"); !strings.Contains(msg, "missing") || core.IsFile(filepath.Join(parent, ledgerFile)) {
		t.Fatal(msg)
	}
	if msg := s.review(t, 0, "findings", parent, "--markdown"); !strings.Contains(msg, "claude-R1") {
		t.Fatal(msg)
	}
	if msg := s.review(t, 1, "dispose", parent, "claude-R1", "--fixed", first); !strings.Contains(msg, "not a later commit") {
		t.Fatal(msg)
	}
	fixed := s.commit(t, "fixed")
	s.review(t, 0, "dispose", parent, "claude-R1", "--fixed", fixed[:7])
	s.verifySecondFinding(t, parent)
	return fixed
}

func (s sandbox) acknowledgeRecheck(t *testing.T, child string, env []string) {
	t.Helper()
	inbox := func(session string, code int, argv ...string) string {
		t.Helper()
		out, _ := s.invoke(t, code, "", env, append([]string{"rkit", "inbox", child, "--session-id", session}, argv...)...)
		return out
	}
	inbox("other", 2, "pull")
	items := core.Array(decode(t, inbox("session", 0, "pull")))
	if len(items) != 1 {
		t.Fatal(items)
	}
	message := core.Obj(items[0])
	inbox("session", 0, "ack", "--message", core.Str(message["id"]), "--token", core.Str(message["receipt_token"]))
}

func (s sandbox) verifyStats(t *testing.T, parent string) {
	t.Helper()
	if stats := core.Obj(decode(t, s.review(t, 0, "stats"))); core.Int(core.Obj(stats["must_fix"])["fixed_confirmed"], 0) != 1 || core.Int(core.Obj(stats["rounds"])["2"], 0) != 1 {
		t.Fatal(stats)
	}
	empty := core.Obj(decode(t, s.review(t, 0, "stats", "--since", "9999-01-01")))
	if empty["since"] != "9999-01-01" || empty["ledger"] != filepath.Dir(parent) || core.Compact(empty["unverified"]) != "[]" {
		t.Fatal(empty)
	}
	for _, key := range []string{"by_team_size", "reviews", "first_verdicts", "rounds", "findings", "must_fix"} {
		if core.Compact(empty[key]) != "{}" {
			t.Fatalf("empty %s: %v", key, empty)
		}
	}
}

// Exercise land with the real review receipt and an isolated check stub.
// The stub verifies its working directory and input, never evaluating the
// command from the checkout. A failed check must prevent a successful land.
func (s sandbox) verifyLand(t *testing.T, parent, base, head string) {
	t.Helper()
	const check = `#!/bin/sh
set -eu
[ "$1" = --settings ] && [ -f "$2" ] || exit 20
[ "$3" = -c ] && [ "$4" = 'make check' ] || exit 21
[ -f .git ] && [ -f sample.txt ] || exit 22
read -r line < sample.txt
[ "$line" = fixed ] || exit 23
[ ! -e "$HOME/fail-check" ] || exit 24
printf 'checked reviewed worktree\n'
`
	testkit.Command(t, filepath.Join(s.bin, "srt"), check)
	flag := filepath.Join(s.root, "fail-check")
	write(t, flag, "fail")
	_, stderr := s.invoke(t, 1, "", nil, "rkit", "land", s.repo, "--dry-run", "--check", "make check")
	if !strings.Contains(stderr, "Check: make check (--check)") {
		t.Fatal(stderr)
	}
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	out, _ := s.invoke(t, 0, "", nil, "rkit", "land", s.repo, "--dry-run", "--check", "make check")
	if !strings.Contains(out, "dry-run:") || !strings.Contains(out, head) {
		t.Fatal(out)
	}
	if s.git(t, "rev-parse", "main") != base || s.git(t, "rev-parse", "HEAD") != head {
		t.Fatal("dry-run modified the fixture branches")
	}
	paths, err := filepath.Glob(filepath.Join(filepath.Dir(parent), "land", "*", "land.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		record, err := core.Object(path)
		if err != nil {
			t.Fatal(err)
		}
		if record["state"] == "checked" && record["review_run"] == parent && record["landed"] == head && record["dry_run"] == true {
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), "tree")); !os.IsNotExist(err) {
				t.Fatal("land did not remove the test worktree")
			}
			return
		}
	}
	t.Fatalf("no land receipt for %s in %v", head, paths)
}

func TestExternalReview(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	if err := os.Remove(filepath.Join(s.bin, "herdr")); err != nil {
		t.Fatal(err)
	}
	base, first := s.reviewBranch(t)
	started := core.Obj(decode(t, s.review(t, 0, "start", "--external", "--full")))
	parent := core.Str(started["review_run"])
	entry := onlyReviewer(t, core.Array(started["reviewers"]))
	child := core.Str(entry["run_dir"])
	header := core.Str(entry["report_header"])
	if onlyReviewer(t, s.pending(t, parent))["report_header"] != header {
		t.Fatal("pending changed request")
	}
	if header == "" || entry["kind"] != "claude" || !core.IsFile(core.Str(entry["brief"])) || s.git(t, "-C", core.Str(entry["checkout"]), "rev-parse", "HEAD") != first {
		t.Fatal(entry)
	}
	file := filepath.Join(s.root, "response.md")
	submit := func(code int, text string) {
		t.Helper()
		write(t, file, text)
		s.review(t, code, "finish", child, "--file", file, "--summary", "reviewed")
	}
	s.review(t, 1, "finish", parent, "--summary", "early")
	submit(1, "判定: 合格 — 対象 "+first)
	submit(1, header+"\n判定: 合格 — 対象 "+base)
	submit(1, header+"\n判定: 要修正 — 対象 "+first)
	submit(1, header+"\n"+header+"-other\n判定: 合格 — 対象 "+first)
	submit(1, header+"\n判定: 要修正 — 対象 "+first+"\n**R1.1 / 境界 / 必ず直す / sample.txt:1**\n**R2 / 任意 / sample.txt:2**")
	sample := filepath.Join(core.Str(entry["checkout"]), "sample.txt")
	write(t, sample, "changed\n")
	submit(1, header+"\n判定: 合格 — 対象 "+first)
	s.git(t, "-C", core.Str(entry["checkout"]), "add", "sample.txt")
	write(t, sample, "change\n")
	submit(1, header+"\n判定: 合格 — 対象 "+first)
	s.git(t, "-C", core.Str(entry["checkout"]), "add", "sample.txt")
	submit(0, header+"\n判定: 要修正 — 対象 "+first+"\n**R1 / 境界 / 必ず直す / `sample.txt:1`**\n失敗します。\n"+quotedEvidence)
	submit(1, header+"\n判定: 合格 — 対象 "+first)
	s.review(t, 1, "finish", parent, "--summary", "unresolved")
	next := s.commit(t, "fixed")
	s.review(t, 0, "dispose", parent, "claude-R1", "--fixed", next)
	s.verifySecondFinding(t, parent)
	// Simulate an interrupted archive: the previous answer is in both places.
	archive := filepath.Join(child, "followups", "interrupted")
	for _, name := range []string{"report.md", "status.json"} {
		data, err := os.ReadFile(filepath.Join(child, name))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(archive, name), string(data))
	}
	if n := len(rounds(child)); n != 1 {
		t.Fatalf("duplicate report: %d", n)
	}
	asked := core.Obj(decode(t, s.review(t, 0, "rereview", parent)))
	again := onlyReviewer(t, core.Array(asked["reviewers"]))
	if onlyReviewer(t, s.pending(t, parent))["report_header"] != again["report_header"] || again["report_header"] == header || !core.IsFile(core.Str(again["brief"])) {
		t.Fatal(again)
	}
	// The child has a new assignment but an old report may still exist.
	old, err := os.ReadFile(filepath.Join(archive, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(child, "report.md"), string(old))
	if n := len(rounds(child)); n != 1 {
		t.Fatalf("stale report: %d", n)
	}
	s.review(t, 1, "finish", parent, "--summary", "not yet")
	submit(1, header+"\n判定: 合格 — 対象 "+next)
	submit(1, core.Str(again["report_header"])+"\n"+header+"\n判定: 合格 — 対象 "+next)
	submit(1, core.Str(again["report_header"])+"\n判定: 要修正 — 対象 "+next+"\n| R1 | 閉じた |\n**R2.1 / 境界 / 必ず直す / sample.txt:1**")
	if len(core.Array(read(parent, requestsFile)["requests"])) != 1 {
		t.Fatal("missing coverage for pending request")
	}
	submit(0, core.Str(again["report_header"])+"\n判定: 合格 — 対象 "+next+"\n| R1 | 閉じた | 確認した |\n")
	if result := core.Obj(decode(t, s.review(t, 0, "finish", parent, "--summary", "verified"))); result["reviewed_head"] != next {
		t.Fatal(result)
	}
	if len(s.pending(t, parent)) != 0 {
		t.Fatal("completed request remains")
	}
	s.verifyLand(t, parent, base, next)
}

func TestExternalReportEvidence(t *testing.T) {
	head := strings.Repeat("a", 64)
	text := "判定: 要修正 — 対象 " + head + "\n```text\n**R2 / 任意 / sample.txt:1**\n```\n**R2 / 境界 / 必ず直す / sample.txt:2**"
	report := parseReport(text, "test", 1)
	if report.Target != head || len(report.Findings) != 1 || report.Findings[0].Severity != must {
		t.Fatal(report)
	}
}

func TestFindingsAroundExamples(t *testing.T) {
	for _, prefix := range []string{"", "- ", "1. ", "> ", "* "} {
		end := "  "
		if prefix == "> " {
			end = prefix
		}
		text := "判定: 要修正 — 対象 abcdef1\n**R1 / 境界 / 必ず直す / a.go:1**\n" + prefix + "```sh\n" + end + "**R2 / 任意 / demo.go:1**\n" + end + "```\n**R2 / 境界 / 必ず直す / a.go:2**"
		got := parseReport(text, "test", 1)
		if len(got.Findings) != 2 || got.Findings[1].Severity != must {
			t.Fatal(prefix, got)
		}
	}
}

func TestFindingsAfterQuotedFences(t *testing.T) {
	for _, prefix := range []string{"", "> ", "> > "} {
		text := "判定: 要修正 — 対象 abcdef1\n**R1 / 境界 / 必ず直す / a.go:1**\n" + prefix + "```markdown\n" + prefix + "> ```sh\n" + prefix + "> echo test\n" + prefix + "> ```\n" + prefix + "```\n**R2 / 境界 / 必ず直す / a.go:2**\n```\ntest\n```"
		got := parseReport(text, "test", 1)
		if len(got.Findings) != 2 || got.Findings[1].Severity != must {
			t.Fatal(prefix, got)
		}
	}
}

func TestFindingsBetweenSeparateQuotes(t *testing.T) {
	text := "判定: 要修正 — 対象 abcdef1\n> ~~~sh\n> echo demo\n\n**R1 / 境界 / 必ず直す / a.go:1**\n\n> ~~~\n> sample\n> ~~~"
	got := parseReport(text, "test", 1)
	if len(got.Findings) != 1 || got.Findings[0].Severity != must {
		t.Fatal(got)
	}
}
