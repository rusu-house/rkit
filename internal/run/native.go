package run

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"rkit/internal/core"
)

// Fingerprint the private checkout without invoking Git in worker-controlled
// state. Include ignored outputs and symlink targets, never follow links.
func nativeArtifacts(tree string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(tree, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == tree {
			if !d.IsDir() {
				return errors.New("Missing native checkout")
			}
			return nil
		}
		if path == filepath.Join(tree, ".git") && d.IsDir() {
			return filepath.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name, err := filepath.Rel(tree, path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q:%o:", name, info.Mode())
		switch {
		case info.Mode().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			content := sha256.New()
			if _, err = io.Copy(content, f); err != nil {
				return err
			}
			h.Write(content.Sum(nil))
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%q", target)
		case !info.IsDir():
			return errors.New("Cannot verify special files in native checkout")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func VerifyNativeArtifacts(tree, want string) error {
	got, err := nativeArtifacts(tree)
	if err != nil || got != want {
		return errors.New("Cannot verify native artifacts. Inspect the original checkout and create a new session")
	}
	return nil
}

// FinishNative publishes only a current assignment's report. Verification
// still runs against the coordinator's tree, after any edits are integrated.
func FinishNative(dir, id, report string, failure error) error {
	guard, err := lock(dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	r, err := Spec(dir)
	if err != nil {
		return err
	}
	s, err := Status(dir)
	if err != nil {
		return err
	}
	w := core.Obj(s["worker"])
	actor := "worker:" + id
	if r["run_id"] != s["run_id"] || s["state"] != "running" || s["lease_owner"] != actor || w["executor"] != "native" || w["assignment_id"] != id {
		return ErrRevisionChanged
	}
	summary, next := "Agent returned a report", "Inspect report.md and the checkout, integrate edits, then verify the original worktree"
	if failure == nil {
		if report == "" {
			return errors.New("Empty agent report")
		}
		if w["write"] == true {
			tree := core.Str(w["cwd"])
			if core.Truth(w["pending_report_sha256"]) {
				if err := VerifyNativeArtifacts(tree, core.Str(w["artifacts_sha256"])); err != nil {
					return err
				}
			} else {
				w["artifacts_sha256"], failure = nativeArtifacts(tree)
				if failure != nil {
					failure = errors.New("Cannot fingerprint native artifacts")
				}
			}
		}
	}
	if failure == nil {
		// A coordinator killed just after writing report.md can finish this
		// assignment without another model call. Never trust a stray report.
		w["pending_report_sha256"] = core.Digest(report)
		touch(s)
		if err := save(dir, s); err != nil {
			return err
		}
		failure = core.AtomicText(filepath.Join(dir, "report.md"), []byte(report))
	}
	delete(w, "pending_report_sha256")
	if failure != nil {
		summary, next = "Agent failed: "+failure.Error(), "Inspect the checkout before retrying worker exec"
		if w["write"] == true {
			next += " with --retry in a fresh copy"
		}
	} else {
		w["report_sha256"] = core.Digest(report)
	}
	opts := options{"--state": {"blocked"}, "--actor": {actor}, "--summary": {summary}, "--next-action": {next}}
	if err = transition(dir, r, s, opts, nil, nil); err != nil {
		return err
	}
	return errors.Join(failure, progress(dir, s, display{}))
}
