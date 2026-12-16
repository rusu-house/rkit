package pr

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"rkit/internal/core"
	"rkit/internal/dispatch"
	"rkit/internal/origin"
	"rkit/internal/run"
)

type recovery struct {
	now           time.Time
	list, startup bool
	session       string
	project       func() project
	pane          func() string
	failed        int
}

func sessions(args []string) (int, error) {
	if len(args) == 0 {
		return resume([]string{"--list"}, true)
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		fmt.Print(run.Session.Help(args))
		return 0, nil
	}
	if len(args) == 1 {
		switch args[0] {
		case "list":
			return resume([]string{"--list"}, true)
		case "restore":
			return resume(nil, false)
		}
	}
	return 2, errors.New("Usage: rkit session [list|restore]")
}

func resume(argv []string, interactive bool) (int, error) {
	if os.Getenv("RKIT_RUN_DIR") != "" {
		return 0, nil
	}
	r := recovery{now: time.Now(), project: sync.OnceValue(currentProject), pane: sync.OnceValue(workerPane)}
	usage := errors.New("Usage: rkit resume-runs [--list]")
	if len(argv) > 1 {
		return 2, usage
	}
	if len(argv) == 1 {
		switch argv[0] {
		case "--list":
			r.list = true
		case "--session-start":
			event := readEvent()
			if event["hook_event_name"] != "SessionStart" || event["source"] != "resume" {
				return 0, nil
			}
			r.startup, r.session = true, core.Str(event["session_id"])
		case "--help", "-h":
			fmt.Println("rkit resume-runs [--list]\n--list  Show saved state without restarting monitors")
			return 0, nil
		default:
			return 2, usage
		}
	}
	rows := r.unfinished(filepath.Join(core.StateRoot(), "runs"))
	if len(rows) > 0 {
		render(rows, r.project(), r.startup)
	} else if interactive && r.failed == 0 {
		fmt.Println("No unfinished sessions.")
	}
	if r.failed > 0 {
		err := fmt.Errorf("Cannot verify %d ledgers or sessions", r.failed)
		if r.list {
			return 1, err
		}
		fmt.Fprintln(os.Stderr, err)
	}
	return 0, nil
}

func (r *recovery) unfinished(root string) []active {
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil
	}
	if r.startup {
		r.project()
	} else if !r.list {
		dispatch.SpawnReaper()
	}
	owner := r.session
	if !r.startup {
		owner = origin.CallerSession()
	}
	var rows []active
	for _, repo := range r.directories(root) {
		for _, dir := range r.directories(repo) {
			id := filepath.Base(dir)
			if strings.HasPrefix(id, "goal-") && (owner != "" || r.startup) && r.pendingGoal(dir, owner) != nil {
				r.failed++
			}
			if r.startup && !strings.HasPrefix(id, "github-pr-") || !r.hasStatus(dir) {
				continue
			}
			row, err := r.gather(dir)
			if err != nil {
				r.failed++
			} else if row != nil {
				rows = append(rows, *row)
			}
		}
	}
	return rows
}

func (r *recovery) directories(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		r.failed++
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	return dirs
}

func (r *recovery) hasStatus(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "status.json"))
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		if !r.list {
			return false
		}
		if _, err := os.Stat(filepath.Join(dir, "run.json")); os.IsNotExist(err) {
			return false
		}
	}
	r.failed++
	return false
}

// A completed worker can leave the owner's verification goal outstanding.
func (r *recovery) pendingGoal(dir, owner string) error {
	record, err := run.Spec(dir)
	if err != nil {
		return err
	}
	if _, ok := core.Obj(record["trigger"])["assessment"]; !ok || owner == "" || core.At(record, "coordinator", "session_id") != owner || !r.project().sameRepo(dir, core.Str(record["cwd"])) {
		return nil
	}
	s, err := run.Status(dir)
	if err != nil || s["state"] == "cancelled" {
		return err
	}
	report, err := run.Assessment(dir)
	if err != nil || report["verdict"] == "met" {
		return err
	}
	rows, _ := report["results"].([]object)
	for _, row := range rows {
		if row["verdict"] == report["verdict"] {
			fmt.Printf("Unmet goal %s / %s: %s — %s\n", core.Str(row["goal"]), core.Str(row["verdict"]), core.Str(row["next"]), dir)
			return nil
		}
	}
	return errors.New("missing assessment")
}

func (r *recovery) gather(dir string) (*active, error) {
	record, err := run.Spec(dir)
	if err != nil {
		return nil, err
	}
	cwd, ci := core.Str(record["cwd"]), record["kind"] == "github-ci"
	if r.startup {
		owner := core.Str(core.At(record, "coordinator", "session_id"))
		// An upstream ledger can hold a fork's PR. Outside the origin key
		// require both a matching owner and a common Git directory.
		if !ci || owner != "" && owner != r.session || owner == "" && !r.project().origin(dir) {
			return nil, nil
		}
	}
	local := !r.list && r.project().sameRepo(dir, cwd)
	if r.startup && !local {
		return nil, nil
	}
	s, err := currentStatus(dir, local, ci)
	if err != nil || run.Terminal(s["state"]) {
		return nil, err
	}
	row := &active{dir: dir, cwd: cwd, goal: flat(record["objective"]), status: s}
	row.checks, row.optional = run.CheckCounts(record)
	if cmp.Or(core.Str(record["mode"]), "execution") == "execution" {
		if s["state"] == "running" || s["state"] == "waiting" {
			lease := core.Str(s["lease_expires_at"])
			expires := parseTime(lease)
			if lease != "" && expires.IsZero() {
				return nil, errors.New("Cannot parse lease expiry")
			}
			row.stale = expires.Before(r.now)
		}
		if local && ci && watching(s["state"]) {
			row.result, err = reconcileCI(dir, s, record, r.pane)
			if err != nil {
				return nil, err
			}
			row.status, err = run.Status(dir)
			if err != nil {
				return nil, err
			}
			if core.Int(row.status["revision"], 0) != core.Int(s["revision"], 0) {
				row.stale = false
			}
		}
	}
	row.idle = idle(row.status, r.now)
	return row, nil
}

func currentStatus(dir string, local, ci bool) (object, error) {
	if !local {
		return run.Status(dir)
	}
	if info, err := os.Stat(pendingPath(dir)); ci && err == nil && info.Mode().IsRegular() {
		if err := spawn("pr-monitor", "follow-push", dir); err != nil {
			return nil, err
		}
	}
	return run.Reconcile(dir)
}

func idle(status object, now time.Time) time.Duration {
	var last time.Time
	for _, key := range []string{"updated_at", "heartbeat_at", "created_at"} {
		if seen := parseTime(core.Str(status[key])); seen.After(last) {
			last = seen
		}
	}
	if last.IsZero() {
		return 0
	}
	return now.Sub(last)
}

func parseTime(text string) time.Time {
	if t := run.ParseTime(text); !t.IsZero() {
		return t
	}
	t, _ := time.Parse("2006-01-02T15:04", strings.Replace(text, " ", "T", 1))
	return t
}
