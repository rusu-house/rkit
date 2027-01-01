package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"rkit/internal/core"
	"strings"
	"testing"
)

func runMemory(argv []string, out io.Writer, confirm func(string) bool) error {
	a, err := parse(argv)
	if err != nil {
		return err
	}
	return execute(argv[0], a, out, confirm)
}

func memory(t *testing.T, input string) string {
	t.Helper()
	var b bytes.Buffer
	if err := runMemory(strings.Fields(input), &b, func(string) bool { return true }); err != nil {
		t.Fatalf("%s: %v", input, err)
	}
	return strings.TrimSpace(b.String())
}

func expectRefused(t *testing.T, input string) {
	t.Helper()
	err := runMemory(strings.Fields(input), io.Discard, func(string) bool { return true })
	if !errors.Is(err, errInvalid) {
		t.Fatalf("%s: expected refusal, got %v", input, err)
	}
}

const compatibility = " --issue compatibility"

func recordIncident(t *testing.T) {
	t.Helper()
	memory(t, "retro"+compatibility+" --task-id task-private --evidence test --candidate "+core.Digest("review/first"))
}

func reviewRepo(t *testing.T) string {
	t.Helper()
	home := memoryHome(t)
	repo := home + "/repo"
	initRepo(t, repo)
	chdir(t, repo)
	dir := home + "/state/runs/scope/review"
	write(t, dir+"/run.json", `{"trigger":{"repo_id":"`+RepositoryKey(repo)+`"},"kind":"review","run_id":"review","created_at":"2026-01-01T00:00:00Z"}`)
	write(t, dir+"/artifacts/findings.json", `{"findings":[{"id":"first","summary":"secret"},{"id":"second"}]}`)
	return repo
}

func TestIncidentBindsEverySourceToOneTask(t *testing.T) {
	reviewRepo(t)
	recordIncident(t)
	second := "retro" + compatibility + " --candidate " + core.Digest("review/second") + " --evidence history --task-id "
	memory(t, second+"task-private")
	expectRefused(t, second+"other")
	expectRefused(t, "retro"+compatibility+" --task-id task-private --evidence test --candidate "+core.Digest("unknown"))

	outcome := "observe" + compatibility + " --task-id task-private --outcome "
	expectRefused(t, outcome+"pass")
	memory(t, outcome+"incident --seconds 20")
	memory(t, outcome+"incident")
	memory(t, "observe"+compatibility+" --task-id task-success --outcome pass --seconds 15")

	data := memory(t, "export")
	var s state
	if err := json.Unmarshal([]byte(data), &s); err != nil || len(s.Ledger) != 1 || len(s.Exposures) != 2 {
		t.Fatal(data, err)
	}
	i := s.Ledger[0]
	if i.Task != core.Digest("task-private") || i.Evidence != "test" || i.Source != core.Digest("review/first") {
		t.Fatalf("original incident replaced: %+v", i)
	}
	for n, seconds := range []float64{20, 15} {
		e := s.Exposures[n]
		if !e.Assessed || e.Seconds == nil || *e.Seconds != seconds {
			t.Fatalf("exposure %d: %+v", n, e)
		}
	}
	if strings.Contains(data, "secret") || strings.Contains(data, "task-private") {
		t.Fatal("export contained source text or raw task id")
	}
}

func TestRuleApprovalAndRecall(t *testing.T) {
	repo := reviewRepo(t)
	approveLegacy := "approve" + compatibility + " --failure legacy"
	expectRefused(t, approveLegacy)
	recordIncident(t)
	expectRefused(t, "approve"+compatibility+" --path ../source")
	expectRefused(t, "approve"+compatibility+" --personal --failure test")

	asked := false
	err := runMemory(strings.Fields(approveLegacy), io.Discard, func(summary string) bool {
		asked = strings.Contains(summary, repo) && strings.Contains(summary, "failure=legacy")
		return false
	})
	if !asked || !errors.Is(err, errInvalid) {
		t.Fatalf("declined approval: prompt=%v, err=%v", asked, err)
	}
	expect := func(input string, want bool) {
		t.Helper()
		got := memory(t, input)
		if strings.Contains(got, advice["compatibility"]) != want {
			t.Fatalf("%s: expected advice=%t, got %s", input, want, got)
		}
	}
	expect("recall --failure legacy", false)
	memory(t, approveLegacy)
	expect("recall --failure legacy", true)
	expect("recall --failure test", false)
	memory(t, "approve"+compatibility+" --path source")
	expect("recall --failure legacy", false)
	expect("recall", false)
	write(t, repo+"/other", "new")
	expect("recall", false)
	write(t, repo+"/source", "new")
	expect("recall", true)

	data := memory(t, "export")
	memory(t, "disable"+compatibility)
	expect("recall", false)
	memory(t, "delete"+compatibility)
	if memory(t, "status") != "{}" || memory(t, "export") != data {
		t.Fatal("expected rule removed and measurements preserved")
	}
}

func TestObservationCannotUndoAnAssessment(t *testing.T) {
	reviewRepo(t)
	const observe = "observe --issue compatibility --task-id task-private --outcome "
	expectRefused(t, observe+"incident")
	memory(t, observe+"pending --seconds 5")
	recordIncident(t)
	before := memory(t, "export")
	expectRefused(t, observe+"pending")
	expectRefused(t, observe+"pass")
	memory(t, "observe --issue compatibility --task-id hash:"+core.Digest("task-private")+" --outcome incident")
	if after := memory(t, "export"); after != before {
		t.Fatalf("confirming an assessed task changed its measurements: %s -> %s", before, after)
	}
}

func TestRuleChangedWhileAwaitingApproval(t *testing.T) {
	reviewRepo(t)
	recordIncident(t)
	input := "approve" + compatibility + " --failure legacy"
	err := runMemory(strings.Fields(input), io.Discard, func(string) bool {
		memory(t, "approve"+compatibility+" --failure lint")
		return true
	})
	if !errors.Is(err, errInvalid) || memory(t, "recall --failure legacy") != "[]" || !strings.Contains(memory(t, "recall --failure lint"), advice["compatibility"]) {
		t.Fatalf("stale approval replaced a newer decision: %v", err)
	}
}

func TestOnlyPersonalAdviceCrossesRepositories(t *testing.T) {
	repo := reviewRepo(t)
	recordIncident(t)
	memory(t, "approve"+compatibility+" --path source")
	memory(t, "approve --personal --issue prefer-tests --failure test")
	other := repo + "2"
	initRepo(t, other)
	chdir(t, other)
	write(t, other+"/source", "new")
	if memory(t, "recall") != "[]" || memory(t, "candidates") != "[]" || memory(t, "status") != "{}" {
		t.Fatal("repository data crossed scopes")
	}
	if !strings.Contains(memory(t, "recall --failure test"), advice["prefer-tests"]) {
		t.Fatal("missing personal preference")
	}

	for _, root := range []string{repo, other} {
		t.Setenv("RKIT_STATE_DIR", root+"/unsafe")
		err := runMemory(strings.Fields("approve --personal --issue prefer-tests --failure test"), io.Discard, func(string) bool { return true })
		if err == nil {
			t.Fatalf("accepted storage in %s", root)
		}
		if _, err := os.Stat(root + "/unsafe"); !os.IsNotExist(err) {
			t.Fatalf("touched unsafe directory: %v", err)
		}
	}
}
