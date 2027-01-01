package review

import (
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
	cwd := core.RealPath(a.Default("--cwd", "."))
	if root := gitValue(cwd, "rev-parse", "--show-toplevel"); root != "" {
		cwd = root
	}
	root := run.RepoDir(Repository(cwd, "", gitValue(cwd, "branch", "--show-current")))
	if root == "" {
		return refuse("No GitHub remote found")
	}
	core.PrintJSON(collect(root, since), true)
	return nil
}

type reviewStats struct {
	ByTeamSize    map[int]*teamStats        `json:"by_team_size"`
	Findings      map[string]int            `json:"findings"`
	FirstVerdicts map[string]map[string]int `json:"first_verdicts"`
	Ledger        string                    `json:"ledger"`
	MustFix       map[string]int            `json:"must_fix"`
	Reviews       map[string]int            `json:"reviews"`
	Rounds        map[int]int               `json:"rounds"`
	Since         string                    `json:"since"`
	Unverified    []unverifiedReview        `json:"unverified"`
}

type unverifiedReview struct {
	Reason string `json:"reason"`
	Run    string `json:"run"`
}

func collect(root, since string) reviewStats {
	stats := reviewStats{
		Ledger: root, Since: since, Reviews: map[string]int{}, Rounds: map[int]int{},
		ByTeamSize: map[int]*teamStats{}, FirstVerdicts: map[string]map[string]int{},
		Findings: map[string]int{}, MustFix: map[string]int{}, Unverified: []unverifiedReview{},
	}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		r := load(filepath.Join(root, entry.Name()))
		if r.trigger["type"] != "local.review" || r.spec["mode"] != "coordination" {
			continue
		}
		created := core.Str(r.spec["created_at"])
		if since != "" && (len(created) < 10 || created[:10] < since) {
			continue
		}
		state := core.Str(read(r.dir, "status.json")["state"])
		stats.add(entry.Name(), state, r.recorded())
	}
	return stats
}

func (s *reviewStats) add(id, state string, l *ledger) {
	s.Reviews["total"]++
	switch state {
	case "completed":
		s.Reviews["closed"]++
	case "failed", "cancelled":
		s.Reviews[state]++
	default:
		s.Reviews["open"]++
	}
	if size := len(l.Reviewers); size > 0 {
		if s.ByTeamSize[size] == nil {
			s.ByTeamSize[size] = &teamStats{Slots: make([]slotStats, size)}
		}
		s.ByTeamSize[size].add(l)
	}
	most := 0
	for _, rv := range l.Reviewers {
		most = max(most, len(rv.Rounds))
		kind := strings.TrimRight(rv.ID, "0123456789")
		if s.FirstVerdicts[kind] == nil {
			s.FirstVerdicts[kind] = map[string]int{}
		}
		first := "判定なし"
		if len(rv.Rounds) > 0 && rv.Rounds[0].Verdict != "" {
			first = rv.Rounds[0].Verdict
		}
		s.FirstVerdicts[kind][first]++
	}
	if most > 0 {
		s.Rounds[most]++
	}
	for _, f := range l.Findings {
		s.Findings[f.Severity]++
		if f.Severity == must {
			s.MustFix[l.fixStatus(f)]++
		}
	}
	if reason := core.Str(core.Obj(l.Finish)["unverified"]); reason != "" {
		s.Unverified = append(s.Unverified, unverifiedReview{Run: id, Reason: reason})
	}
}

func (l *ledger) fixStatus(f *finding) string {
	kind := core.Str(core.Obj(f.Disposition)["kind"])
	switch kind {
	case "":
		return "undecided"
	case "fixed":
		if l.confirmed(f) {
			return "fixed_confirmed"
		}
		return "fixed_unconfirmed"
	default:
		return kind
	}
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

func (m *observed[T]) add(n T, ok bool) {
	if ok {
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
		usage := run.ExecUsage(rv.dir)
		seat.Calls += usage.Calls
		seat.Duration.add(usage.DurationMS())
		seat.Tokens.add(usage.Tokens())
		seat.Cost.add(usage.CostUSD())
	}

	sites := l.firstRoundLocations()
	if sites == nil {
		return
	}
	t.Comparable++
	for _, reviewers := range sites {
		first := len(t.Slots)
		for i := range reviewers {
			t.Slots[i].Locations++
			first = min(first, i)
			if len(reviewers) == 1 {
				t.Slots[i].Exclusive++
			}
		}
		t.Slots[first].Added++
	}
}

type sourceLine struct {
	path string
	line int
}

func firstLine(location string) (sourceLine, bool) {
	_, span, _ := strings.Cut(location, ":")
	start, _, _ := strings.Cut(span, "-")
	line, err := strconv.Atoi(start)
	path := fileOf(location)
	return sourceLine{path, line}, path != "" && err == nil && line > 0
}

// Each location maps to the slots that reported it. A nil result means
// the reports cannot be compared. An empty map means all reviewers passed.
func (l *ledger) firstRoundLocations() map[sourceLine]map[int]bool {
	head := core.Str(l.Head)
	if !core.IsFullObjectID(head) {
		return nil
	}
	slots := map[string]int{}
	for i, rv := range l.Reviewers {
		if _, duplicate := slots[rv.ID]; duplicate || len(rv.Rounds) == 0 {
			return nil
		}
		first := rv.Rounds[0]
		if first.Number != 1 || len(first.Target) < 7 || !strings.HasPrefix(head, strings.ToLower(first.Target)) {
			return nil
		}
		if first.Verdict != pass && first.Verdict != needsFix {
			return nil
		}
		slots[rv.ID] = i
	}
	sites := map[sourceLine]map[int]bool{}
	hasFinding := make([]bool, len(l.Reviewers))
	for _, f := range l.Findings {
		if f.Round != 1 || f.Severity != must {
			continue
		}
		i, known := slots[f.Reviewer]
		key, valid := firstLine(f.Location)
		if !known || !valid {
			return nil
		}
		if sites[key] == nil {
			sites[key] = map[int]bool{}
		}
		sites[key][i] = true
		hasFinding[i] = true
	}
	for i, rv := range l.Reviewers {
		if (rv.Rounds[0].Verdict == needsFix) != hasFinding[i] {
			return nil
		}
	}
	return sites
}
