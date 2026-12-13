package dispatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"time"
)

// A different checkout, routing decision, task or input report is new work.
// Concurrency and timeout do not change the work being requested.
func (j nativeJob) requestHash() string {
	return sha(compact([]any{j.head, j.meta, j.route, j.source, j.contextText}))
}

func nativeReport(dir, want string) (string, error) {
	path := filepath.Join(dir, "report.md")
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if want == "" || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<10 {
		return "", errors.New("Invalid native report")
	}
	data, err := os.ReadFile(path)
	if err != nil || sha(string(data)) != want {
		return "", errors.New("Native report changed. Inspect it and use a new session")
	}
	return string(data), nil
}

func (j nativeJob) validateResume() error {
	s := j.previous
	w := obj(s["worker"])
	if truth(s["followup_request"]) {
		return errors.New("Task has a pending follow-up")
	}
	if s["state"] == "queued" && w == nil {
		return nil
	}
	if w["executor"] != "native" || w["role"] != j.route["role"] || w["kind"] != j.route["kind"] || w["write"] != j.route["write"] || w["request_sha256"] != j.requestHash() || w["head"] != j.head {
		return errors.New("Task or assignment changed. Use the original command or create a new session")
	}
	if truth(w["report_sha256"]) {
		if !has(str(s["state"]), "blocked", "completed") {
			return errors.New("Task has an unsettled report")
		}
		return nil
	}
	if s["state"] == "running" {
		if truth(w["pending_report_sha256"]) {
			return nil
		}
		until := run.ParseTime(s["lease_expires_at"])
		if until.IsZero() || !time.Now().After(until) {
			return errors.New("Task still holds a lease. Wait for it to finish or expire")
		}
	} else if s["state"] != "blocked" {
		return errors.New("Task already assigned or closed")
	}
	if j.route["write"] == true && !j.retryWrites {
		return fmt.Errorf("Inspect the previous checkout %s before adding --retry to start a fresh copy", str(w["cwd"]))
	}
	return nil
}

// Preflight may have run long before this job acquired the dispatch lock.
func (j nativeJob) unchanged() error {
	current, err := status(j.dir)
	if err != nil {
		return err
	}
	meta, err := spec(j.dir)
	if err != nil {
		return err
	}
	if compact(j.previous) != compact(current) || compact(j.meta) != compact(meta) {
		return run.ErrRevisionChanged
	}
	head, err := copyGit(j.repo, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(head) != j.head {
		return errors.New("HEAD changed during dispatch")
	}
	return nil
}

func savedCheckout(dir string, w object, verifyArtifacts bool) (string, error) {
	id := str(w["assignment_id"])
	expected := filepath.Join(dir, "native-"+id, "checkout")
	tree, err := absolute(str(w["cwd"]))
	if err != nil || id == "" || filepath.Base(id) != id || tree != expected || !folder(tree) {
		return "", errors.New("Missing or changed checkout. Inspect the saved report and create a new session")
	}

	if verifyArtifacts && w["write"] == true {
		if err := run.VerifyNativeArtifacts(tree, str(w["artifacts_sha256"])); err != nil {
			return "", err
		}
	}
	return tree, nil
}

func (j nativeJob) reuse(result object) (bool, error) {
	s := j.previous
	w := obj(s["worker"])
	want := str(w["report_sha256"])
	pending := s["state"] == "running" && truth(w["pending_report_sha256"])
	if pending {
		want = str(w["pending_report_sha256"])
	}
	if !pending && !truth(w["report_sha256"]) {
		return false, nil
	}
	report, err := nativeReport(j.dir, want)
	// FinishNative verifies pending reports under the session lock.
	tree, checkoutErr := savedCheckout(j.dir, w, !pending || err != nil)
	if checkoutErr != nil {
		return false, checkoutErr
	}
	if err != nil {
		// The coordinator may have stopped before the atomic write itself.
		// Never restart an incomplete write without a deliberate retry.
		until := run.ParseTime(s["lease_expires_at"])
		if pending && os.IsNotExist(err) && !until.IsZero() && time.Now().After(until) && (j.route["write"] == false || j.retryWrites) {
			return false, nil
		}
		return false, err
	}
	if pending {
		if err := run.FinishNative(j.dir, str(w["assignment_id"]), report, nil); err != nil {
			return false, err
		}
		result["recovered"] = true
	}
	result["checkout"], result["reused"] = tree, true
	return true, nil
}

func (j nativeJob) recordRecovery(result object, err error) {
	if j.previous["worker"] == nil && result["retried"] != true {
		return
	}
	state := "recovered"
	if err != nil {
		state = "failed"
	} else if result["reused"] == true && result["recovered"] != true {
		state = "reused"
	}
	_ = core.AppendEvent(j.dir, "native.recovery", "runtime", object{"result": state}, 0600)
}
