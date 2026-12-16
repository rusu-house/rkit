package review

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"time"
)

func paneText(pane string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "herdr", "pane", "read", pane, "--source", "recent-unwrapped", "--lines", "400").Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("Timed out reading pane %s", pane)
	}
	if e, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("Cannot read pane %s: %s", pane, core.Clip(strings.TrimSpace(string(e.Stderr)), 200))
	}
	return strings.ToValidUTF8(string(b), "�"), err
}

func (r reviewRun) saveReport(a args.Args) error {
	var text string
	var err error
	switch {
	case a.Has("--file"):
		text, err = core.ReadText(a.Get("--file"))
	case a.Has("--from-pane"):
		pane := core.Str(core.Obj(read(r.dir, "status.json")["worker"])["pane_id"])
		if pane == "" {
			return refuse("No worker pane recorded. Pass the report with --file.")
		}
		text, err = paneText(pane)
	}
	if err != nil {
		return err
	}
	path := filepath.Join(r.dir, "report.md")
	if strings.TrimSpace(text) != "" {
		if err := core.AtomicText(path, []byte("# Worker report\n\n"+core.Sanitize(text, 50000)+"\n")); err != nil {
			return err
		}
	}
	if !core.IsFile(path) {
		return refuse("Missing report.md. Use --from-pane or --file.")
	}
	return nil
}

func (r reviewRun) finish(a args.Args) error {
	if len(r.spec) == 0 {
		return refuse("Session not found: %s", r.dir)
	}
	result := object{"run_dir": r.dir, "state": "completed"}
	var evidence []string
	if r.execution() {
		if r.trigger["native"] == true {
			return refuse("Use review retry on the parent to collect pending native reports")
		}
		if r.trigger["external"] == true {
			guard, err := core.Lock(filepath.Join(r.dir, ".rereview.lock"), true)
			if err != nil {
				return err
			}
			defer guard.Close()
			if err := r.importExternal(a); err != nil {
				return err
			}
		} else if err := r.saveReport(a); err != nil {
			return err
		}
		evidence = append(evidence, "report.md")
	} else if r.trigger["type"] == "local.review" {
		status, err := run.Status(r.dir)
		if err != nil {
			return err
		}
		if _, has := r.trigger["reviewer_slots"]; has {
			missing, err := missingReports(r.trigger, status)
			if err != nil {
				return err
			}
			if len(missing) > 0 {
				return refuse("Missing completion or report.md for %s", strings.Join(missing, ", "))
			}
		}
		unverified := strings.TrimSpace(a.Get("--unverified"))
		// A reopened review may still have an older finished head if saving
		// the latest one failed. Validate this finish against the live branch.
		reasons := r.project(r.recorded(), "").blockers()
		for _, reason := range reasons {
			if unverified == "" || reason.Code == "open-must-fix" {
				core.PrintJSON(object{"run_dir": r.dir, "would_stop": reasons}, true)
				return refusal(explain(r.dir, reasons))
			}
		}
		covered := r.covered()
		if tip := r.tip(); tip != "" && r.covers(tip) {
			covered = tip
		} else if r.trigger["external"] == true {
			return refuse("External reviews do not cover the current commit. Check pending requests and run review rereview.")
		}
		summary := r.atFinish(unverified)
		result["findings"], result["reviewed_head"] = summary, covered
		if a.Has("--unverified") && summary["error"] != nil {
			return refuse("Cannot finish review. Failed to record --unverified reason: %s", summary["error"])
		}
		if summary["ledger"] != nil {
			evidence = append(evidence, ledgerFile)
		}
	}
	summary := a.Get("--summary")
	err := r.complete(summary, evidence)
	if err != nil {
		return err
	}
	core.PrintJSON(result, false)
	if head, ok := result["reviewed_head"].(string); ok {
		if err := r.saveCoverage(nil, head); err != nil {
			return refuse("Review closed but could not record HEAD %s. Retry finish before landing: %s", core.Clip(head, 12), core.Sanitize(err.Error(), 300))
		}
	}
	return nil
}

func (r reviewRun) complete(summary string, evidence []string) error {
	_, err := run.Checkpoint(r.dir, map[string][]string{"--state": {"completed"}, "--actor": {"coordinator"}, "--summary": {summary}, "--done": {summary}, "--evidence": evidence, "--blocker": {}})
	return err
}
