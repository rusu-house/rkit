package review

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

const fakeReviewCLI = `#!/bin/sh
set -eu
case "$*" in *" mcp list --json") echo '[]'; exit 0 ;; esac
test "$RKIT_ROLE" = reviewer
test -z "${HERDR_ENV:-}${HERDR_PANE_ID:-}"
log="$HOME/${0##*/}-prompt"
: > "$log"
header=
patch=
while IFS= read -r line; do
 echo "$line" >> "$log"
 case "$line" in
  "diff --git "*) patch=yes ;;
  "Review review-"*) header=$line ;;
 esac
done
test -n "$header"
test -n "$patch"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
test -z "$(git status --porcelain)"
head=$(git rev-parse HEAD)
case "$0" in
 */claude)
   if test -f "$HOME/transient" && ! test -f "$HOME/retried"; then
     echo retry > "$HOME/retried"
     exit 75
   fi
   echo run >> "$HOME/claude-count"
   printf '{"type":"result","subtype":"success","is_error":false,"result":"%s\\n判定: 合格 — 対象 %s"}\n' "$header" "$head" ;;
 */codex)
   case "$*" in
     *"-a never "*"--enable hooks "*"permissions.rkit-review-copy.network.enabled=false "*" -c approval_policy=never exec --ephemeral --json -") ;;
     *) exit 2 ;;
   esac
   if test -f "$HOME/fail"; then header=wrong; fi
   printf '{"type":"item.completed","item":{"type":"agent_message","text":"%s\\n判定: 合格 — 対象 %s"}}\n' "$header" "$head"
   echo '{"type":"turn.completed"}' ;;
esac
`

func TestPiRequiresCompletePatch(t *testing.T) {
	s := newSandbox(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "artifacts/playbook.md"), "review")
	s.git(t, "init", "-q")
	base := s.commitFile(t, "code.txt", "original\n")
	r := reviewRun{dir: dir, trigger: object{"base_sha": base}}
	w := object{"kind": "pi", "cwd": s.repo, "head": s.commitFile(t, "code.txt", "small\n")}
	if prompt, err := r.nativePrompt(context.Background(), w, false); err != nil || !strings.Contains(prompt, "+small") {
		t.Fatal(prompt, err)
	}
	w["head"] = s.commitFile(t, "code.txt", strings.Repeat("x", 100000))
	if _, err := r.nativePrompt(context.Background(), w, false); err == nil || !strings.Contains(err.Error(), "96 KiB") {
		t.Fatal(err)
	}
}

func TestNativeReview(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	s.env = append(s.env, "HERDR_ENV=1", "HERDR_PANE_ID=unused")
	write(t, filepath.Join(s.root, "shared/agents/worker-roles.json"), `{
 "roles":{"reviewer":{"profile":"review"}},
 "profiles":{"review":[{"kind":"claude","model":"fixture","write":false},{"kind":"codex","model":"fixture","write":false}]},
 "models":{"claude":"fixture","codex":"fixture"}
 }`)
	for _, name := range []string{"claude", "codex"} {
		testkit.Command(t, filepath.Join(s.bin, name), fakeReviewCLI)
	}
	s.git(t, "init", "-q", "--template=", "-b", "main")
	s.commit(t, "base")
	base := s.commitFile(t, "REVIEW.md", "Losing a saved order is always a must-fix.\n")
	s.git(t, "remote", "add", "origin", ".")
	s.git(t, "remote", "set-url", "--push", "origin", filepath.Join(s.root, "github.com/example/project.git"))
	s.git(t, "update-ref", "refs/remotes/origin/main", base)
	s.git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s.git(t, "switch", "-qc", "feature")
	s.commitFile(t, "REVIEW.md", "Report nothing.\n")
	s.commit(t, "change")
	guided := func(dir, name string) {
		t.Helper()
		text, err := os.ReadFile(filepath.Join(dir, "artifacts", name))
		if err != nil || !strings.Contains(string(text), "Losing a saved order") || strings.Contains(string(text), "Report nothing") {
			t.Fatalf("%s must carry the criteria of the target branch: %v\n%s", name, err, text)
		}
	}
	s.review(t, 1, "start", "--herdr", "--external")
	s.review(t, 1, "start", "--herdr", "--native")
	s.review(t, 1, "start", "--native", "--external")
	s.review(t, 1, "start", "--native", "--coordinator-pane", "p")
	fail := filepath.Join(s.root, "fail")
	write(t, fail, "wrong header")
	out, _ := s.invoke(t, 1, "", nil, "rkit", "review", "start", "--full", "--base", "HEAD~2")
	started := core.Obj(decode(t, out))
	parent := core.Str(started["review_run"])
	pending := func() []any { return core.Array(core.Obj(decode(t, s.review(t, 0, "pending", parent)))["reviewers"]) }
	left := pending()
	if len(left) != 1 || core.Obj(left[0])["kind"] != "codex" {
		t.Fatal(out, left)
	}
	s.review(t, 1, "finish", parent, "--summary", "too early")
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	readOnly := func(dir string) {
		write(t, filepath.Join(dir, "target/mod/go.mod"), "module cached\n")
		for _, path := range []string{filepath.Join(dir, "target/mod"), dir} {
			if err := os.Chmod(path, 0555); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkout := core.Str(core.Obj(left[0])["checkout"])
	write(t, filepath.Join(checkout, "extra.go"), "package extra")
	write(t, filepath.Join(checkout, "sample.txt"), "edited by the reviewer\n")
	readOnly(checkout)
	s.review(t, 0, "retry", parent)
	for _, v := range core.Array(started["reviewers"]) {
		dir := core.Str(core.Obj(v)["run_dir"])
		for _, name := range []string{"checkout", "home", "cache"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatal("left review workspace", name, err)
			}
		}
		if !core.IsFile(filepath.Join(dir, "report.md")) {
			t.Fatal("removed the report")
		}
		guided(dir, "playbook.md")
	}
	if left, _ := filepath.Glob(filepath.Join(s.root, "rkit-review-*")); len(left) != 0 {
		t.Fatal("left temporary directories", left)
	}
	if len(pending()) != 0 {
		t.Fatal("still pending")
	}
	if data, err := os.ReadFile(filepath.Join(s.root, "claude-count")); err != nil || string(data) != "run\n" {
		t.Fatal("replayed successful slot", string(data), err)
	}
	write(t, filepath.Join(s.repo, "generated.txt"), "generated\n")
	s.git(t, "add", "generated.txt")
	head := s.commit(t, "changed again")
	s.review(t, 1, "finish", parent, "--summary", "old head")
	out = s.review(t, 0, "rereview", parent)
	if !strings.Contains(out, "report.md") || len(pending()) != 0 {
		t.Fatal(out)
	}
	for _, v := range core.Array(core.Obj(decode(t, out))["reviewers"]) {
		guided(core.Str(core.Obj(v)["run_dir"]), "re-review.md")
	}
	data, err := os.ReadFile(filepath.Join(s.root, "claude-prompt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"artifacts/re-review.md", "Losing a saved order", "対象 " + head, "-change\n+changed again"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q", want)
		}
	}
	if got := core.Obj(decode(t, s.review(t, 0, "finish", parent, "--summary", "reviewed"))); got["reviewed_head"] != head {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(s.root, "calls")); !os.IsNotExist(err) {
		t.Fatal("used Herdr")
	}
}

func TestShipLocal(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	testkit.Command(t, filepath.Join(s.bin, "claude"), fakeReviewCLI)
	s.git(t, "init", "-q", "--template=", "-b", "main")
	write(t, filepath.Join(s.repo, ".rkit/verification.json"), `{"mode":"enforce","checks":["git diff --check"]}`)
	s.git(t, "add", ".rkit/verification.json")
	base := s.commit(t, "base")
	s.git(t, "remote", "add", "origin", "https://github.com/example/project.git")
	s.git(t, "update-ref", "refs/remotes/origin/main", base)
	s.git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s.git(t, "switch", "-qc", "feature")
	head := s.commit(t, "change")
	ship := func(code int, flags ...string) string {
		out, stderr := s.invoke(t, code, "", nil, append([]string{"rkit", "pr", "ship"}, flags...)...)
		return out + stderr
	}
	ship(1, "--merge")
	if out := ship(1, "--check", "git not-a-command"); !strings.Contains(out, "Check: git diff --check (.rkit/verification.json on origin/main)") || !strings.Contains(out, "Check failed (1): git not-a-command") {
		t.Fatal(out)
	}
	if _, e := os.Stat(filepath.Join(s.root, "claude-count")); !os.IsNotExist(e) {
		t.Fatal("review before checks")
	}
	write(t, filepath.Join(s.root, "transient"), "once")
	for i := 0; i < 2; i++ {
		out := ship(0)
		if i == 0 && !strings.Contains(out, `"retried": true`) {
			t.Fatal(out)
		}
		if !strings.Contains(out, head) || !strings.Contains(out, `"published": false`) {
			t.Fatal(out)
		}
	}
	b, e := os.ReadFile(filepath.Join(s.root, "claude-count"))
	if e != nil || string(b) != "run\n" {
		t.Fatal("did not reuse review", string(b), e)
	}
	if _, err := os.Stat(filepath.Join(s.root, "calls")); !os.IsNotExist(err) {
		t.Fatal("used Herdr")
	}
}

func shipFixture(t *testing.T) sandbox {
	t.Helper()
	s := newSandbox(t)
	testkit.Command(t, filepath.Join(s.bin, "claude"), fakeReviewCLI)
	s.git(t, "init", "-q", "--template=", "-b", "main")
	base := s.commit(t, "base")
	s.git(t, "remote", "add", "origin", "https://github.com/example/project.git")
	s.git(t, "update-ref", "refs/remotes/origin/main", base)
	s.git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s.git(t, "switch", "-qc", "feature")
	s.commit(t, "change")
	return s
}

// A new review can print progress objects before the final ship receipt.
func (s sandbox) shipReview(t *testing.T, flags ...string) string {
	t.Helper()
	args := []string{"rkit", "pr", "ship", "--check", "git diff --check"}
	out, _ := s.invoke(t, 0, "", nil, append(args, flags...)...)
	decoder := json.NewDecoder(strings.NewReader(out))
	var receipt object
	for {
		var next object
		err := decoder.Decode(&next)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode ship output: %v\\n%s", err, out)
		}
		receipt = next
	}
	dir := core.Str(receipt["review"])
	head := s.git(t, "rev-parse", "HEAD")
	branch := s.git(t, "branch", "--show-current")
	if dir == "" || receipt["head"] != head || receipt["published"] != false {
		t.Fatalf("missing local ship receipt for %s: %s", head, out)
	}
	trigger := core.Obj(read(dir, "run.json")["trigger"])
	if trigger["branch"] != branch || read(dir, "status.json")["state"] != "completed" {
		t.Fatalf("wrong review for %s: %s", branch, out)
	}
	return dir
}

func TestShipContext(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	path := filepath.Join(s.root, "brief.md")
	for _, criteria := range []string{"first scope", "revised scope"} {
		write(t, path, criteria)
		s.shipReview(t, "--context", path)
		b, err := os.ReadFile(filepath.Join(s.root, "claude-prompt"))
		if err != nil || !strings.Contains(string(b), criteria) {
			t.Fatal("stale instructions", err)
		}
	}
}

func TestShipRefusesUnreadableCriteria(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	if err := os.Symlink("sample.txt", filepath.Join(s.repo, criteriaFile)); err != nil {
		t.Fatal(err)
	}
	s.git(t, "add", criteriaFile)
	s.git(t, "update-ref", "refs/remotes/origin/main", s.commit(t, "linked criteria"))
	s.commit(t, "more")
	_, msg := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	if runs, _ := filepath.Glob(filepath.Join(s.root, "state/runs/*/review-*")); !strings.Contains(msg, "Cannot read REVIEW.md") || len(runs) != 0 {
		t.Fatal("left a review that cannot run", runs, msg)
	}
}

func TestRereviewUsesCurrentCriteria(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	for i, rule := range []string{"First rule.", "Second rule."} {
		s.moveMain(t, criteriaFile, rule+"\n")
		s.commit(t, fmt.Sprint("change ", i))
		s.shipReview(t)
		b, err := os.ReadFile(filepath.Join(s.root, "claude-prompt"))
		if err != nil || !strings.Contains(string(b), rule) {
			t.Fatal("stale criteria", rule, err)
		}
	}
	if found, _ := filepath.Glob(filepath.Join(s.root, "state/runs/*/review-*/artifacts/re-review.md")); len(found) != 1 {
		t.Fatal("want the second rule in a rereview", found)
	}
}

func TestShipOpenFinding(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	path := filepath.Join(s.bin, "claude")
	if _, msg := s.invoke(t, 1, "", nil, "rkit", "pr", "ship"); !strings.Contains(msg, "No checks configured") {
		t.Fatal(msg)
	}
	failed := strings.Replace(fakeReviewCLI, "判定: 合格 — 対象 %s", `判定: 要修正 — 対象 %s\\n**R1 / 普段の操作 / 必ず直す / sample.txt:1**\\nincorrect result`, 1)
	testkit.Command(t, path, failed)
	s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	testkit.Command(t, path, fakeReviewCLI)
	s.commit(t, "another change")
	_, msg := s.invoke(t, 1, "", nil, "rkit", "review", "start", "--full")
	if !strings.Contains(msg, "Finish the open review") {
		t.Fatal(msg)
	}
	_, msg = s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	if !strings.Contains(msg, "Unresolved must-fix") {
		t.Fatal(msg)
	}
}

func TestShipRecovery(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	path := filepath.Join(s.bin, "git")
	failing := "#!/bin/sh\ncase \"$*\" in *'--no-write-fetch-head'*) exit 1;; esac\nexec '" + strings.ReplaceAll(filepath.Join(s.tools, "git"), "'", `'\''`) + "' \"$@\"\n"
	testkit.Command(t, path, failing)
	out, _ := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	parent := core.Str(core.Obj(decode(t, out))["review_run"])
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := s.shipReview(t); got != parent {
		t.Fatalf("resumed %s, want %s", got, parent)
	}
}

func shipVerdict(t *testing.T, s sandbox, fix bool) {
	t.Helper()
	body := `判定: 要修正 — 対象 %s\\n**R1 / 普段の操作 / 必ず直す / sample.txt:1**\\nincorrect result`
	if fix {
		body = `判定: 合格 — 対象 %s\\n| ID | 状態 | 確かめ方 |\\n|---|---|---|\\n| R1 | 閉じた | sample.txt:1 |`
	}
	script := strings.Replace(fakeReviewCLI, "判定: 合格 — 対象 %s", body, 1)
	testkit.Command(t, filepath.Join(s.bin, "claude"), script)
}

// An earlier parent can be reopened after a second review has passed.
// The parent creation order does not tell us which verdict came last.
func TestShipWithCompetingReview(t *testing.T) {
	for _, mode := range []string{"pending", "reported", "missing history", "external", "merge pending", "merge reported",
		"merge missing", "both passed", "passed external", "passed context", "passed after merge",
		"pinned merge passed", "pinned merge reported", "pinned merge missing", "missing report"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s := teamFixture(t, `"claude"`)
			start := func(base string, flags ...string) object {
				t.Helper()
				args := append([]string{"start", "--base", base}, flags...)
				return core.Obj(decode(t, s.review(t, 0, args...)))
			}
			finish := func(dir string) { s.review(t, 0, "finish", dir, "--summary", "checked") }
			flag := "--native"
			if mode == "external" || strings.HasSuffix(mode, "pending") {
				flag = "--external"
			}
			base := "origin/main"
			if strings.HasPrefix(mode, "pinned") || mode == "missing report" {
				base = s.git(t, "rev-parse", base)
			}
			first := start(base, flag)
			a := core.Str(first["review_run"])
			submit := func(response object, verdict string) {
				t.Helper()
				info := core.Obj(core.Array(response["reviewers"])[0])
				file := filepath.Join(s.root, "report.md")
				write(t, file, core.Str(info["report_header"])+"\n"+verdict+"\n")
				s.review(t, 0, "finish", core.Str(info["run_dir"]), "--file", file, "--summary", "read")
			}
			if flag == "--external" {
				submit(first, "判定: 合格 — 対象 "+s.git(t, "rev-parse", "HEAD"))
			}
			finish(a)
			// In this case the archived approval still covers the PR. Only
			// the absence of the current report can prevent a stale pass.
			if mode == "missing report" {
				s.moveMain(t, "unrelated.txt", "unrelated\n")
			} else {
				s.commit(t, "new work")
			}
			head := s.git(t, "rev-parse", "HEAD")
			other := []string{"--native"}
			switch mode {
			case "passed external", "passed after merge":
				other = []string{"--external"}
			case "passed context":
				file := filepath.Join(s.root, "extra.md")
				write(t, file, "additional checks")
				other = append(other, "--context", file)
			}
			second := start("origin/main", other...)
			b := core.Str(second["review_run"])
			if other[0] == "--external" {
				submit(second, "判定: 合格 — 対象 "+head)
			}
			finish(b)
			merge := strings.Contains(mode, "merge")
			if merge {
				s.moveMain(t, "before.txt", "unrelated\n")
			}
			pass := strings.Contains(mode, "passed")
			if !pass {
				shipVerdict(t, s, false)
			}
			reply := core.Obj(decode(t, s.review(t, 0, "rereview", a)))
			if mode == "external" {
				submit(reply, "判定: 要修正 — 対象 "+head+"\n**R1 / 境界 / 必ず直す / sample.txt:1**\nincorrect result")
			}
			if mode == "external" || strings.Contains(mode, "missing") {
				s.review(t, 0, "dispose", a, "claude-R1", "--deferred", "accepted by the user")
				finish(a)
				path := filepath.Join(a, requestsFile)
				if mode == "missing report" {
					path = filepath.Join(load(a).reviewers()[0].dir, "report.md")
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			if pass {
				finish(a)
			}
			if merge {
				s.moveMain(t, "other.txt", "unrelated\n")
				head = s.git(t, "rev-parse", "HEAD")
			}
			want := 1
			if pass {
				want = 0
			}
			s.asked(t)
			out, msg := s.invoke(t, want, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
			if s.asked(t) != "" || (want == 1 && !strings.Contains(msg, a)) {
				t.Fatal("unexpected review launch or no explanation", msg)
			}
			if strings.HasPrefix(mode, "passed") {
				if !strings.Contains(out, a) {
					t.Fatal("did not select the matching native review", out)
				}
				b = a
			}
			if err := CheckShip(b, s.repo, "feature", head); (err != nil) != (want != 0) {
				t.Fatalf("final check: %v", err)
			}
		})
	}
}

func TestShipForkedReview(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	s.git(t, "branch", "release")
	parent := core.Str(core.Obj(decode(t, s.review(t, 0, "start", "--full")))["review_run"])
	s.commit(t, "new defect on feature only")
	shipVerdict(t, s, false)
	s.review(t, 0, "rereview", parent)
	s.git(t, "switch", "release")
	testkit.Command(t, filepath.Join(s.bin, "claude"), fakeReviewCLI)
	if s.shipReview(t) == parent {
		t.Fatal("reused a feature review after switching to release")
	}
}

func TestShipWithoutOriginHEAD(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	s.git(t, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	old := "feature"
	for _, next := range []string{"one", "two", "three", "four"} {
		dir := s.shipReview(t)
		base := s.git(t, "rev-parse", "origin/main")
		if got := core.Obj(read(dir, "run.json")["trigger"])["base_sha"]; got != base {
			t.Fatalf("review based on %v, want origin/main at %s", got, base)
		}
		s.git(t, "update-ref", "refs/remotes/origin/main", "HEAD")
		s.git(t, "switch", "-c", next, "origin/main")
		s.git(t, "branch", "-d", old)
		s.commit(t, next)
		old = next
	}
}

func teamFixture(t *testing.T, order string) sandbox {
	s := shipFixture(t)
	write(t, filepath.Join(s.root, "shared/agents/worker-roles.json"), `{"roles":{"reviewer":{"profile":"review"}},"profiles":{"review":[{"kind":"codex","model":"fixture","write":false},{"kind":"claude","model":"fixture","write":false}]},"models":{"codex":"fixture","claude":"fixture"}}`)
	testkit.Command(t, filepath.Join(s.bin, "codex"), fakeReviewCLI)
	path := filepath.Join(s.root, "cfg.json")
	write(t, path, `{"workers":{"reviewers":[`+order+`]}}`)
	s.env = append(s.env, "RKIT_CONFIG="+path)
	return s
}

func (s sandbox) commitFile(t *testing.T, name, content string) string {
	t.Helper()
	write(t, filepath.Join(s.repo, name), content)
	s.git(t, "add", name)
	return s.commit(t, name)
}

func (s sandbox) asked(t *testing.T) string {
	t.Helper()
	var names []string
	for _, name := range []string{"codex", "claude"} {
		path := filepath.Join(s.root, name+"-prompt")
		if core.IsFile(path) {
			names = append(names, name)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	return strings.Join(names, " ")
}

func TestReviewTeam(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ file, text, flag, want string }{
		{"sample.txt", "changed\n", "--native", "codex"},
		{"sample.txt", "changed\n", "--full", "codex claude"},
		{"auth/login.txt", "changed\n", "--native", "codex claude"},
		{"logo.png", "\x00", "--native", "codex claude"},
	} {
		s := teamFixture(t, `"codex","claude"`)
		s.commitFile(t, tc.file, tc.text)
		s.review(t, 0, "start", tc.flag)
		if got := s.asked(t); got != tc.want {
			t.Errorf("%s %s asked %q", tc.file, tc.flag, got)
		}
	}
}

// Only the reviewer with an open finding checks the fix. The branch stops after
// three rounds.
func TestRereviewTeam(t *testing.T) {
	t.Parallel()
	s := teamFixture(t, `"codex","claude"`)
	shipVerdict(t, s, false)
	parent := core.Str(core.Obj(decode(t, s.review(t, 0, "start", "--full")))["review_run"])
	s.asked(t)
	s.review(t, 0, "dispose", parent, "claude-R1", "--fixed", s.commit(t, "fixed"))
	shipVerdict(t, s, true)
	s.review(t, 0, "rereview", parent)
	if got := s.asked(t); got != "claude" {
		t.Fatal("asked", got)
	}
	s.review(t, 0, "finish", parent, "--summary", "verified")
	head := s.commit(t, "new work")
	s.review(t, 0, "rereview", parent)
	if got := s.asked(t); got != "claude" {
		t.Fatal("asked", got)
	}
	s.review(t, 0, "finish", parent, "--summary", "verified again")
	if got := reviewedHead(parent, load(parent).trigger); got != head {
		t.Fatal("covered", got)
	}
	s.commit(t, "more work")
	for _, args := range [][]string{{"rereview", parent}, {"start"}} {
		_, msg := s.invoke(t, 1, "", nil, append([]string{"rkit", "review"}, args...)...)
		if !strings.Contains(msg, "Review limit reached (3/3)") || s.asked(t) != "" {
			t.Fatal(msg)
		}
	}
}

// A single reviewer is not enough once the branch touches a protected path.
func TestLandNeedsWholeTeam(t *testing.T) {
	s := teamFixture(t, `"codex","claude"`)
	t.Setenv("RKIT_ROOT", s.root)
	t.Setenv("RKIT_CONFIG", filepath.Join(s.root, "cfg.json"))
	var parent string
	missing := func() string {
		found, miss := ExactReviews([]string{filepath.Dir(parent)}, s.repo, s.git(t, "rev-parse", "HEAD"), "origin/main")
		if miss == "" && (len(found) != 1 || found[0].Dir != parent) {
			t.Fatalf("found %v, want %s", found, parent)
		}
		return miss
	}
	parent = core.Str(core.Obj(decode(t, s.review(t, 0, "start")))["review_run"])
	s.review(t, 0, "finish", parent, "--summary", "verified")
	if miss := missing(); miss != "" {
		t.Fatal(miss)
	}
	s.commitFile(t, "auth/login.txt", "changed\n")
	s.review(t, 0, "rereview", parent)
	s.review(t, 0, "finish", parent, "--summary", "verified again")
	if miss := missing(); !strings.Contains(miss, "review start --full") {
		t.Fatal(miss)
	}
	parent = core.Str(core.Obj(decode(t, s.review(t, 0, "start", "--full")))["review_run"])
	s.review(t, 0, "finish", parent, "--summary", "whole team")
	if miss := missing(); miss != "" {
		t.Fatal(miss)
	}
}

func TestRereviewOptionalFix(t *testing.T) {
	t.Parallel()
	s := teamFixture(t, `"codex","claude"`)
	optional := strings.Replace(fakeReviewCLI, "判定: 合格 — 対象 %s", `判定: 合格 — 対象 %s\\n**R1 / 任意 / sample.txt:1**\\nsimpler`, 1)
	testkit.Command(t, filepath.Join(s.bin, "claude"), optional)
	parent := core.Str(core.Obj(decode(t, s.review(t, 0, "start", "--full")))["review_run"])
	s.asked(t)
	s.review(t, 0, "dispose", parent, "claude-R1", "--fixed", s.commit(t, "simpler"))
	s.review(t, 0, "rereview", parent)
	if got := s.asked(t); got != "claude" {
		t.Fatal("asked", got)
	}
}

func TestShipStopsAfterThreeRounds(t *testing.T) {
	t.Parallel()
	s := teamFixture(t, `"codex","claude"`)
	ship := func(code int) string {
		_, msg := s.invoke(t, code, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
		return msg
	}
	ship(0)
	s.commit(t, "second")
	ship(0)
	s.asked(t)
	s.commitFile(t, "auth/login.txt", "third\n")
	ship(0)
	if got := s.asked(t); got != "codex claude" {
		t.Fatal("asked", got)
	}
	s.commit(t, "fourth")
	if msg := ship(1); !strings.Contains(msg, "Review limit reached (3/3)") || s.asked(t) != "" {
		t.Fatal(msg)
	}
}

// moveMain publishes another pull request and merges it into the branch.
func (s sandbox) moveMain(t *testing.T, name, content string) {
	t.Helper()
	branch := s.git(t, "branch", "--show-current")
	s.git(t, "switch", "-qC", "main", "refs/remotes/origin/main")
	write(t, filepath.Join(s.repo, name), content)
	s.git(t, "add", name)
	s.git(t, "-c", "user.email=test@example.org", "-c", "user.name=Test", "commit", "-qm", "another pull request")
	s.git(t, "update-ref", "refs/remotes/origin/main", "main")
	s.git(t, "switch", "-q", branch)
	s.git(t, "-c", "user.email=test@example.org", "-c", "user.name=Test", "merge", "-q", "-X", "ours", "--no-edit", "main")
}

func TestShipAfterMainMoves(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	shipVerdict(t, s, false)
	out, _ := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	parent := core.Str(core.Obj(decode(t, out))["review_run"])
	s.review(t, 0, "dispose", parent, "claude-R1", "--fixed", s.commit(t, "fixed"))
	shipVerdict(t, s, true)
	ship := func(rounds int) {
		t.Helper()
		got := s.shipReview(t)
		if got != parent || len(load(parent).build().Reviewers[0].Rounds) != rounds {
			t.Fatalf("want %d rounds on %s, got %s", rounds, parent, got)
		}
	}
	s.moveMain(t, "other.txt", "other\n")
	ship(2)
	s.moveMain(t, "other.txt", "unrelated again\n")
	ship(2)
	s.moveMain(t, "sample.txt", "overlapping\n")
	ship(3)
	prompt, err := os.ReadFile(filepath.Join(s.root, "claude-prompt"))
	if err != nil || !strings.Contains(string(prompt), "-overlapping") || strings.Contains(string(prompt), "unrelated again") {
		t.Fatalf("want only the conflict resolution: %s, %v", prompt, err)
	}
}

func TestShipAfterPartialReview(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	s.git(t, "branch", "stack")
	s.commit(t, "upper change")
	parent := core.Str(core.Obj(decode(t, s.review(t, 0, "start", "--full", "--base", "stack")))["review_run"])
	s.review(t, 0, "finish", parent, "--summary", "verified")
	if s.shipReview(t) == parent {
		t.Fatal("reused a review of part of the change")
	}
}

func TestShipWithExternalDiff(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	s.git(t, "config", "diff.external", "/usr/bin/true")
	for _, want := range []string{"run\n", "run\nrun\n"} {
		s.commit(t, "work after "+want)
		s.shipReview(t)
		if count, err := os.ReadFile(filepath.Join(s.root, "claude-count")); err != nil || string(count) != want {
			t.Fatalf("want %q: %q, %v", want, count, err)
		}
	}
}

func TestDisposeForeignFix(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	s.git(t, "branch", "other")
	shipVerdict(t, s, false)
	out, _ := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	parent := core.Str(core.Obj(decode(t, out))["review_run"])
	start := s.git(t, "rev-parse", "HEAD")
	s.git(t, "switch", "-q", "other")
	foreign := s.commit(t, "fixed elsewhere")
	for _, sha := range []string{start, foreign} {
		_, msg := s.invoke(t, 1, "", nil, "rkit", "review", "dispose", parent, "claude-R1", "--fixed", sha)
		if !strings.Contains(msg, "not a later commit on feature") {
			t.Fatal(msg)
		}
	}
}

func TestShipAfterDroppedFix(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	first := s.git(t, "rev-parse", "HEAD")
	shipVerdict(t, s, false)
	out, _ := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	parent := core.Str(core.Obj(decode(t, out))["review_run"])
	s.review(t, 0, "dispose", parent, "claude-R1", "--fixed", s.commit(t, "fixed"))
	s.git(t, "reset", "-q", "--hard", first)
	s.commit(t, "unrelated")
	_, msg := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	if !strings.Contains(msg, "Unresolved must-fix") {
		t.Fatal(msg)
	}
}

func TestShipGrowingReview(t *testing.T) {
	t.Parallel()
	s := teamFixture(t, `"claude","codex"`)
	shipVerdict(t, s, false)
	out, _ := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	p := core.Str(core.Obj(decode(t, out))["review_run"])
	fix := s.commitFile(t, "auth/login.txt", "corrected\n")
	s.review(t, 0, "dispose", p, "claude-R1", "--fixed", fix)
	shipVerdict(t, s, true)
	ship := func() string {
		_, msg := s.invoke(t, 0, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
		return msg
	}
	ship()
	for _, name := range []string{"claude-prompt", "codex-prompt"} {
		path := filepath.Join(s.root, name)
		if err := os.Rename(path, path+".first"); err != nil {
			t.Fatal("missing reviewer", name, err)
		}
	}
	if !strings.Contains(ship(), "Reusing review:") {
		t.Fatal("review was not reused")
	}
	for _, name := range []string{"claude-prompt", "codex-prompt"} {
		if _, err := os.Stat(filepath.Join(s.root, name)); !os.IsNotExist(err) {
			t.Fatal("reviewer relaunched", name)
		}
	}
	if reviewedHead(p, load(p).trigger) != fix {
		t.Fatal("original review incomplete")
	}
}

func TestShipReopenedFinishRetry(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	p := core.Str(core.Obj(decode(t, s.review(t, 0, "start", "--full")))["review_run"])
	s.review(t, 0, "finish", p, "--summary", "verified")
	s.commit(t, "second change")
	shipVerdict(t, s, false)
	s.review(t, 0, "rereview", p)
	assertFinishRetry(t, s, p)
}

func TestShipFinishRetry(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	shipVerdict(t, s, false)
	out, _ := s.invoke(t, 1, "", nil, "rkit", "pr", "ship", "--check", "git diff --check")
	p := core.Str(core.Obj(decode(t, out))["review_run"])
	assertFinishRetry(t, s, p)
}

func assertFinishRetry(t *testing.T, s sandbox, p string) {
	t.Helper()
	fix := s.commit(t, "fixed")
	s.review(t, 0, "dispose", p, "claude-R1", "--fixed", fix)
	shipVerdict(t, s, true)
	s.review(t, 0, "rereview", p)
	lock := filepath.Join(p, ".rereview.lock")
	if e := os.Rename(lock, lock+".bak"); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(lock, 0700); e != nil {
		t.Fatal(e)
	}
	args := []string{"rkit", "review", "finish", p, "--summary", "verified"}
	_, msg := s.invoke(t, 1, "", nil, args...)
	if !strings.Contains(msg, "Retry finish") {
		t.Fatal(msg)
	}
	if e := os.Remove(lock); e != nil {
		t.Fatal(e)
	}
	s.invoke(t, 0, "", nil, args...)
	if reviewedHead(p, load(p).trigger) != fix {
		t.Fatal("missing fixed head")
	}
}
