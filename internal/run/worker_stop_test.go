package run

import (
	"fmt"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"slices"
	"strings"
	"testing"
)

func boundWorker(t *testing.T, role, message string) (workerHook, string) {
	t.Helper()
	for _, key := range []string{"HERDR_ENV", "RKIT_WORKER_ID", "HERDR_PANE_ID", "RKIT_ASSIGNMENT_ID", "RKIT_ATTEMPT"} {
		t.Setenv(key, "")
	}
	t.Setenv("RKIT_STATE_DIR", t.TempDir())
	dir := filepath.Join(t.TempDir(), "ledger", "run")
	if ok, err := Init(dir, options{"--run-id": {"run"}, "--acceptance": {"go test ./...", "README の手順を更新する"}}); !ok || err != nil {
		t.Fatal(err)
	}
	s, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	s["state"] = "running"
	s["worker"] = object{"name": "w", "assignment_id": "a", "role": role}
	s["worker_session"] = object{"assignment_id": "a", "session_id": "session"}
	s["lease_owner"] = "worker:w"
	if err := save(dir, s); err != nil {
		t.Fatal(err)
	}
	data := object{"session_id": "session", "last_assistant_message": message, "stop_hook_active": true}
	return workerHook{dir: dir, role: role, worker: "w", actor: "worker:w", session: "session", data: data}, dir
}

func TestEarlyStopContinuesUpToLimit(t *testing.T) {
	h, dir := boundWorker(t, "implementer", "")
	for i := 1; i <= continueLimit; i++ {
		h.data["last_assistant_message"] = fmt.Sprintf("テストを %d 件直した。次は README の手順を更新する。", i)
		if code := h.stop(); code != 2 {
			t.Fatalf("stop %d: exit %d, want 2", i, code)
		}
		s, err := Status(dir)
		if err != nil || s["state"] != "running" || continued(s, OutcomeKey(s)) != i {
			t.Fatalf("stop %d: %v %v", i, s, err)
		}
	}
	h.data["last_assistant_message"] = "テストを 4 件直した。次は README の手順を更新する。"
	if code := h.stop(); code != 0 {
		t.Fatalf("stop after the limit: exit %d, want 0", code)
	}
	if s, err := Status(dir); err != nil || s["state"] != "blocked" {
		t.Fatalf("not handed off after the limit: %v %v", s, err)
	}
}

func TestEarlyStopHandsOffAtLimitWithoutHookFlag(t *testing.T) {
	h, dir := boundWorker(t, "implementer", "")
	h.data["stop_hook_active"] = false
	var codes []int
	for i := range continueLimit + 1 {
		h.data["last_assistant_message"] = fmt.Sprintf("テストを %d 件直した。次は README の手順を更新する。", i+1)
		codes = append(codes, h.stop())
	}
	if want := []int{2, 2, 2, 0}; !slices.Equal(codes, want) {
		t.Fatalf("exit codes %v, want %v", codes, want)
	}
	if s, err := Status(dir); err != nil || s["state"] != "blocked" {
		t.Fatalf("not handed off after the limit: %v %v", s, err)
	}
}

func TestRepeatedReportIsHandedOff(t *testing.T) {
	h, dir := boundWorker(t, "implementer", "権限により書き込みを拒否された。人の承認を待っている。")
	h.data["stop_hook_active"] = false
	codes := []int{h.stop(), h.stop()}
	if want := []int{2, 0}; !slices.Equal(codes, want) {
		t.Fatalf("exit codes %v, want %v", codes, want)
	}
	if s, err := Status(dir); err != nil || s["state"] != "blocked" || continued(s, OutcomeKey(s)) != 1 {
		t.Fatalf("%v %v", s, err)
	}
}

func TestContinuationCountsAsFormatPrompt(t *testing.T) {
	h, dir := boundWorker(t, "implementer", "テストを 3 件直した。次は README の手順を更新する。")
	if code := h.stop(); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	h.data["last_assistant_message"] = "BLOCKED README に書き込めない\nTried: 書き込みを試して拒否された\nOptions: 進行役が README を更新する（勧める）"
	if code := h.stop(); code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	s, err := Status(dir)
	if err != nil || s["state"] != "blocked" || !reflect.DeepEqual(s["outcome_prompted"], core.Obj(s["outcome"])["key"]) {
		t.Fatalf("%v %v", s, err)
	}
}

func TestFinalReportStopsWithoutContinuation(t *testing.T) {
	h, dir := boundWorker(t, "implementer", "DONE 受け入れ基準を満たした\ngo test ./... は終了コード 0")
	if code := h.stop(); code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if s, err := Status(dir); err != nil || s["state"] != "blocked" || continued(s, OutcomeKey(s)) != 0 {
		t.Fatalf("%v %v", s, err)
	}
}

func TestContinuationNamesCriteria(t *testing.T) {
	first := continuation(1, []string{"go test ./...", "README の手順を更新する"})
	if !strings.Contains(first, "1) go test ./...") || !strings.Contains(first, "2) README の手順を更新する") || strings.Contains(first, "最後") ||
		!strings.Contains(first, "作業を続けずに、その理由を書いた最終報告を BLOCKED か PARTIAL で始めて送り直す") {
		t.Fatal(first)
	}
	if last := continuation(continueLimit, nil); !strings.Contains(last, "これが最後") || !strings.Contains(last, "DONE") {
		t.Fatal(last)
	}
}
