package pr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rkit/internal/agents"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/dispatch"
	"rkit/internal/run"
)

func TestPRCommand(t *testing.T) {
	for _, tc := range []struct {
		cmd     string
		created bool
	}{
		{`URL="$(gh pr create --fill)"; echo "$URL"`, true},
		{`URL="$(gh --repo owner/project pr new)"`, true},
		{`echo "\$(gh pr create --fill)"`, false},
		{`echo '$(gh pr create --fill)'`, false},
		{"cat <<'EOF'\ngh pr create\nEOF", false},
		{"cat <<-EOF\n\tignored\n\tEOF\ngh pr create", true},
		{"git commit -m \"$(cat <<'EOF'\nexample\ngh pr create\nEOF\n)\"", false},
	} {
		if agents.CreatesPR(tc.cmd) != tc.created {
			t.Errorf("unexpected PR detection for %q", tc.cmd)
		}
	}
}

func TestUnmonitoredPRAdvice(t *testing.T) {
	for _, tc := range []struct{ command, output string }{
		{`bash -c "gh pr create --fill"`, "https://github.com/example/project/pull/9"},
		{"gh pr create --fill", "https://github.com/example/project/pull/9\nhttps://github.com/example/project/pull/10"},
	} {
		h := hook{cwd: t.TempDir(), command: tc.command, output: tc.output}
		if err := h.route(); err != nil {
			t.Fatal(err)
		}
		advice := strings.Join(h.lines, "\n")
		if !strings.Contains(advice, "did not start") || !strings.Contains(advice, "pr watch") || strings.Contains(advice, "ci-manager") {
			t.Errorf("%q: %s", tc.command, advice)
		}
	}
}

func TestPushTarget(t *testing.T) {
	for _, tc := range []struct {
		args, remote, branch string
		ok                   bool
	}{
		{"", "", "", true},
		{"-uo ci.skip origin feature", "origin", "feature", true},
		{"-n --no-dry-run origin +@", "origin", "", true},
		{"--push-o ci.skip origin HEAD:refs/heads/topic", "origin", "topic", true},
		{"--dry origin feature", "", "", false},
		{"--del origin feature", "", "", false},
		{"origin :topic", "", "", false},
		{"origin refs/tags/v1", "", "", false},
		{"origin one two", "", "", false},
	} {
		p, ok := agents.ReadPush("git push " + tc.args)
		if !ok || p == nil {
			t.Fatalf("cannot parse %q", tc.args)
		}
		remote, branch, ok := pushTarget(*p)
		if ok != tc.ok || ok && (remote != tc.remote || branch != tc.branch) {
			t.Errorf("%q gave %q %q %v", tc.args, remote, branch, ok)
		}
	}
}

func TestSessionOwnership(t *testing.T) {
	root := run.Resolve(t.TempDir())
	p := project{root: root, common: "common", key: "origin", cache: map[string]string{root: "common", root + "-elsewhere": "other"}}
	recover := recovery{now: time.Now(), startup: true, session: "mine", project: func() project { return p }}
	for _, tc := range []struct {
		ledger, owner, cwd string
		visible            bool
	}{
		{"origin", "someone-else", root, false},
		{"origin", "", root + "-elsewhere", true},
		{"upstream", "", root, false},
		{"upstream", "mine", root, true},
		{"upstream", "mine", root + "-elsewhere", false},
	} {
		dir := filepath.Join(root, tc.ledger, "github-pr-1")
		record := object{"kind": "github-ci", "cwd": tc.cwd, "coordinator": object{"session_id": tc.owner}}
		if err := core.AtomicJSON(filepath.Join(dir, "run.json"), record); err != nil {
			t.Fatal(err)
		}
		if err := core.AtomicJSON(filepath.Join(dir, "status.json"), object{"state": "blocked"}); err != nil {
			t.Fatal(err)
		}
		row, err := recover.gather(dir)
		if err != nil || (row != nil) != tc.visible {
			t.Errorf("%+v: row=%v err=%v", tc, row, err)
		}
	}
}

func TestPendingPushKeepsNewerRequest(t *testing.T) {
	dir := t.TempDir()
	path := pendingPath(dir)
	previous := object{"head": "two", "failed_head": "one"}
	current := object{"head": "three", "failed_head": "one"}
	if err := core.AtomicJSON(path, current); err != nil {
		t.Fatal(err)
	}
	if err := clearPending(dir, previous); err != nil {
		t.Fatal(err)
	}
	if saved, err := core.Object(path); err != nil || saved["head"] != "three" {
		t.Fatalf("pending push lost: %v %v", saved, err)
	}
	if err := core.AtomicJSON(filepath.Join(dir, "status.json"), object{"state": "cancelled"}); err != nil {
		t.Fatal(err)
	}
	if err := followPush(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cancelled push remains: %v", err)
	}
}

func TestMonitorAcknowledgesAfterDelivery(t *testing.T) {
	dir := t.TempDir()
	p := pull{url: "https://github.com/o/r/pull/1"}
	opts := args.Args{Values: map[string][]string{"--run-dir": {dir}}}
	w, err := newWatcher(p, opts)
	if err != nil {
		t.Fatal(err)
	}
	w.native = true
	row := object{"id": "thread", "last_comment_id": "comment", "unreplied": true}
	pr := object{"state": "OPEN", "head": "head", "threads": []object{row}}
	event, err := w.poll(pr, nil, 100, 200)
	if err != nil || event["event"] != "unreplied-threads" {
		t.Fatalf("%v: %v", event, err)
	}
	if !strings.Contains(compact(event), `"timeout":540.0`) {
		t.Fatalf("watch options lost precision: %v", event)
	}
	before, err := newWatcher(p, opts)
	if err != nil || len(summarizeThreads(pr, before.state.Reported).fresh) != 1 {
		t.Fatalf("premature acknowledgement: %v", err)
	}
	if err := w.save(); err != nil {
		t.Fatal(err)
	}
	after, err := newWatcher(p, opts)
	if err != nil || len(summarizeThreads(pr, after.state.Reported).fresh) != 0 {
		t.Fatalf("duplicate notification: %v", err)
	}
	row["last_comment_id"] = "reply"
	if len(summarizeThreads(pr, after.state.Reported).fresh) != 1 {
		t.Fatal("new comment not detected")
	}
}

func TestDispatchConflictSkipsReconciliation(t *testing.T) {
	// A late failure must not block a run that has a new owner.
	for _, reason := range []string{dispatch.ErrRunChanged.Error(), dispatch.ErrNotAssignable.Error() + " completed"} {
		got, err := failedRestart(t.TempDir(), "Worker operation failed: "+reason, false)
		if err != nil || got != skipped {
			t.Fatalf("%s: %s, %v", reason, got, err)
		}
	}
}
