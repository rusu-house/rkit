package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"sort"
	"strconv"
	"time"
)

func runDirs(root string) []string {
	var all []string
	for _, ledger := range dirs(filepath.Join(root, "runs")) {
		all = append(all, dirs(ledger)...)
	}
	return all
}
func LastActivity(s object) time.Time {
	var last time.Time
	for _, key := range []string{"updated_at", "heartbeat_at", "created_at"} {
		if t := ParseTime(s[key]); t.After(last) {
			last = t
		}
	}
	return last
}
func cutoff(now time.Time, days int64) (time.Time, bool) {
	if days > 100000000 || days < -100000000 {
		return time.Time{}, false
	}
	at := now.UTC().AddDate(0, 0, -int(days))
	return at, at.Year() >= -262143 && at.Year() <= 262142
}
func sweep(o options) error {
	days := o.number("--older-than-days", 14)
	threshold, ok := cutoff(time.Now(), days)
	if !ok {
		return errors.New("age is out of range")
	}
	type oldRun struct {
		dir, state string
		last       time.Time
		parent     bool
	}
	var runs []oldRun
	for _, dir := range runDirs(o.get("--root", core.StateRoot())) {
		r, err := Spec(dir)
		var s object
		if err == nil {
			s, err = Status(dir)
		}
		if err != nil {
			if core.IsFile(filepath.Join(dir, "run.json")) {
				fmt.Fprintln(os.Stderr, "session: skipping unreadable record:", err)
			}
			continue
		}
		last := LastActivity(s)
		if !Terminal(s["state"]) && !last.IsZero() && last.Before(threshold) {
			runs = append(runs, oldRun{dir, core.Str(s["state"]), last, mode(r) == "coordination"})
		}
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].parent != runs[j].parent {
			return !runs[i].parent
		}
		return runs[i].dir < runs[j].dir
	})
	now := time.Now()
	for _, run := range runs {
		result := "would cancel"
		if o.has("--apply") {
			result = cancel(run.dir, o.get("--actor", "coordinator"), days)
		}
		fmt.Printf("%s: [%s, idle %dd] %s\n", result, run.state, int64(now.Sub(run.last).Hours()/24), run.dir)
	}
	if len(runs) == 0 {
		fmt.Printf("No unfinished sessions idle for %d+ days\n", days)
	} else if !o.has("--apply") {
		fmt.Printf("Preview: %d session(s). Add --apply to cancel.\n", len(runs))
	}
	return nil
}
func cancel(dir, actor string, days int64) string {
	s, err := Status(dir)
	if err != nil {
		return "skipped: " + err.Error()
	}
	if Terminal(s["state"]) {
		return "already " + core.Str(s["state"])
	}
	threshold, _ := cutoff(time.Now(), days)
	if last := LastActivity(s); last.IsZero() || !last.Before(threshold) {
		return "skipped: active again"
	}
	_, err = change("update", dir, options{"--state": {"cancelled"}, "--actor": {actor}, "--summary": {fmt.Sprintf("swept: no activity for %d+ days (was %s)", days, core.Str(s["state"]))}, "--expected-revision": {strconv.FormatInt(rev(s), 10)}, "sweep": {""}})
	if err != nil {
		return "skipped: " + err.Error()
	}
	return "cancelled"
}
