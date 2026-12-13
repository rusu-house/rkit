package review

import (
	"bufio"
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/run"
	"strconv"
	"strings"
	"time"
)

func stats(a args.Args) error {
	since := a.Get("--since")
	if _, err := time.Parse("2006-01-02", since); err != nil && a.Has("--since") {
		return refuse("--since requires a UTC date in YYYY-MM-DD format, got %q", since)
	}
	cwd := run.Resolve(a.Default("--cwd", "."))
	if root := value(cwd, "rev-parse", "--show-toplevel"); root != "" {
		cwd = root
	}
	root := Ledger(Repository(cwd, "", value(cwd, "branch", "--show-current")))
	if root == "" {
		return refuse("No GitHub remote found")
	}
	emit(collect(root, since), true)
	return nil
}
func collect(root, since string) object {
	include := func(v any) bool { at := str(v); return since == "" || len(at) >= 10 && at[:10] >= since }
	reviews, findings, fixes := map[string]int{}, map[string]int{}, map[string]int{}
	verdicts := map[string]map[string]int{}
	unverified, skips := []object{}, []object{}
	maxRounds := 0
	teams := map[int]*teamStats{}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		r := load(filepath.Join(root, entry.Name()))
		if r.trigger["type"] != "local.review" || r.spec["mode"] != "coordination" || !include(r.spec["created_at"]) {
			continue
		}
		reviews["total"]++
		state := str(read(r.dir, "status.json")["state"])
		switch state {
		case "completed":
			reviews["closed"]++
		case "failed", "cancelled":
			reviews[state]++
		default:
			reviews["open"]++
		}
		l := r.build()
		if size := len(l.Reviewers); size > 0 {
			if teams[size] == nil {
				teams[size] = &teamStats{Slots: make([]slotStats, size)}
			}
			teams[size].add(l)
		}
		most := 0
		for _, rv := range l.Reviewers {
			most = max(most, len(rv.Rounds))
			kind := strings.TrimRight(rv.ID, "0123456789")
			if verdicts[kind] == nil {
				verdicts[kind] = map[string]int{}
			}
			first := "判定なし"
			if len(rv.Rounds) > 0 && rv.Rounds[0].Verdict != "" {
				first = rv.Rounds[0].Verdict
			}
			verdicts[kind][first]++
		}
		if most > 1 {
			reviews["rereviewed"]++
		}
		maxRounds = max(maxRounds, most)
		for _, f := range l.Findings {
			findings[f.Severity]++
			if f.Severity != must {
				continue
			}
			kind := str(obj(f.Disposition)["kind"])
			switch kind {
			case "":
				kind = "undecided"
			case "fixed":
				kind = "fixed_unconfirmed"
				if l.confirmed(f) {
					kind = "fixed_confirmed"
				}
			}
			fixes[kind]++
		}
		if reason := str(obj(l.Finish)["unverified"]); reason != "" {
			unverified = append(unverified, object{"run": entry.Name(), "reason": reason})
		}
	}
	if f, err := os.Open(filepath.Join(root, "review-skips.jsonl")); err == nil {
		defer f.Close()
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			v, e := core.DecodeJSON(scan.Bytes())
			row := obj(v)
			if e != nil || !include(row["at"]) {
				continue
			}
			cmd := str(row["verb"])
			if cmd == "" {
				cmd = "git push"
			}
			skips = append(skips, object{"command": cmd, "at": row["at"], "branch": row["branch"], "reason": row["reason"]})
		}
	}
	return object{"ledger": root, "since": since, "reviews": reviews, "max_rounds": maxRounds, "first_verdicts": verdicts, "findings": findings, "must_fix": fixes, "unverified": unverified, "skips": skips, "by_team_size": teams}
}

// Compare first reports on the same commit, in configured order. A shared
// path and starting line is a proxy for an overlap, not proof of one cause.
// Usage covers every attempt, including incomplete reviews and follow-ups.
type teamStats struct {
	Reviews    int         `json:"reviews"`
	Comparable int         `json:"comparable_first_rounds"`
	Slots      []slotStats `json:"slots"`
}

type slotStats struct {
	Reports   int               `json:"reports"`
	Locations int               `json:"first_must_fix_locations"`
	Added     int               `json:"new_vs_previous_slots"`
	Exclusive int               `json:"exclusive_locations"`
	Calls     int               `json:"recorded_native_calls"`
	Duration  observed[int64]   `json:"native_duration_ms"`
	Tokens    observed[int64]   `json:"native_tokens"`
	Cost      observed[float64] `json:"native_cost_usd"`
}

type observed[T int64 | float64] struct {
	Count int `json:"observed_reviews"`
	Sum   *T  `json:"sum"`
}

func (m *observed[T]) add(v any) {
	if n, ok := v.(T); ok {
		if m.Sum == nil {
			m.Sum = new(T)
		}
		*m.Sum += n
		m.Count++
	}
}

func (t *teamStats) add(l *ledger) {
	t.Reviews++
	for i, rv := range l.Reviewers {
		seat := &t.Slots[i]
		seat.Reports += len(rv.Rounds)
		if rv.dir == "" {
			continue
		}
		usage := run.NativeMetrics(rv.dir)
		calls, _ := usage["native_calls"].(int)
		seat.Calls += calls
		seat.Duration.add(usage["native_duration_ms"])
		seat.Tokens.add(usage["native_tokens"])
		seat.Cost.add(usage["native_cost_usd"])
	}
	head := str(l.Head)
	if !fullSHA.MatchString(head) {
		return
	}
	sites := map[string]map[string]bool{}
	counts := map[string]int{}
	for _, rv := range l.Reviewers {
		if len(rv.Rounds) == 0 || sites[rv.ID] != nil {
			return
		}
		first := rv.Rounds[0]
		if first.Number != 1 || len(first.Target) < 7 || !strings.HasPrefix(head, strings.ToLower(first.Target)) || first.Verdict != pass && first.Verdict != "要修正" {
			return
		}
		sites[rv.ID] = map[string]bool{}
	}
	for _, f := range l.Findings {
		if f.Round != 1 || f.Severity != must {
			continue
		}
		_, span, _ := strings.Cut(f.Location, ":")
		start, _, _ := strings.Cut(span, "-")
		line, err := strconv.Atoi(start)
		path := fileOf(f.Location)
		if path == "" || err != nil || line <= 0 || sites[f.Reviewer] == nil {
			return
		}
		key := path + ":" + strconv.Itoa(line)
		if !sites[f.Reviewer][key] {
			sites[f.Reviewer][key] = true
			counts[key]++
		}
	}
	for _, rv := range l.Reviewers {
		if (rv.Rounds[0].Verdict == pass) != (len(sites[rv.ID]) == 0) {
			return
		}
	}
	t.Comparable++
	seen := map[string]bool{}
	for i, rv := range l.Reviewers {
		seat := &t.Slots[i]
		for key := range sites[rv.ID] {
			seat.Locations++
			if !seen[key] {
				seat.Added++
				seen[key] = true
			}
			if counts[key] == 1 {
				seat.Exclusive++
			}
		}
	}
}
