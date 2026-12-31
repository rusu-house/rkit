package run

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func events(dir string) []object {
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil || !utf8.Valid(data) {
		return nil
	}
	var list []object
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if v, e := core.DecodeJSON(line); e == nil {
			list = append(list, core.Obj(v))
		}
	}
	return list
}
func ChildrenSettled(s object) bool {
	children := core.Obj(s["children"])
	for _, v := range children {
		c := core.Obj(v)
		reported := c["state"] == "blocked" && c["outcome"] == "done"
		if !Terminal(c["state"]) && !reported {
			return false
		}
	}
	return len(children) > 0
}

type elapsed struct {
	minutes []float64
	open    int
}

func (e *elapsed) add(from, to time.Time) {
	if from.IsZero() || to.IsZero() {
		e.open++
		return
	}
	e.minutes = append(e.minutes, max(0, float64(int64(to.Sub(from).Seconds()))/60))
}
func (e elapsed) report(kind string) object {
	n := len(e.minutes)
	result := object{"count": n + e.open, "median_minutes": nil, "p90_minutes": nil}
	if n > 0 {
		sort.Float64s(e.minutes)
		result["median_minutes"] = math.Round(5*(e.minutes[(n-1)/2]+e.minutes[n/2])) / 10
		result["p90_minutes"] = math.Round(10*e.minutes[(9*n+9)/10-1]) / 10
	}
	switch kind {
	case "stall":
		result["open"], result["recovered"] = e.open, n
	case "handoff":
		ten, hour := 0, 0
		for _, m := range e.minutes {
			if m > 10 {
				ten++
			}
			if m > 60 {
				hour++
			}
		}
		result["picked_up"], result["never"], result["over_10_minutes"], result["over_60_minutes"] = n, e.open, ten, hour
	}
	return result
}

type tally struct {
	observations                                                      map[string]int64
	checks                                                            map[string]int64
	since                                                             time.Time
	questions, reports                                                elapsed
	execution, coordination, unintegrated, silent, stuck, withOptions int
	outcomes                                                          map[string]int
	stalls                                                            map[string]*elapsed
	durations                                                         map[[2]string]*elapsed
	fields                                                            map[string][]reportField
}

type reportField struct {
	at         time.Time
	verified   bool
	unverified string
}

func reportFields(list []reportField) object {
	sort.Slice(list, func(i, j int) bool { return list[i].at.After(list[j].at) })
	missing, noVerified, noUnverified, notes := 0, 0, 0, []string{}
	for _, f := range list {
		if !f.verified {
			noVerified++
		}
		if f.unverified == "" {
			noUnverified++
		} else if len(notes) < 10 {
			notes = append(notes, f.unverified)
		}
		if !f.verified || f.unverified == "" {
			missing++
		}
	}
	return object{"reports": len(list), "missing_verified": noVerified, "missing_unverified": noUnverified, "missing_ratio": math.Round(100*float64(missing)/float64(len(list))) / 100, "unverified": notes}
}

func (t *tally) inside(v any) bool { return t.since.IsZero() || !ParseTime(v).Before(t.since) }
func (t *tally) count(r, s object, log []object, now time.Time) {
	t.countOpen(r, s, now)
	t.countQuestions(core.Array(s["inbox_messages"]))
	seen := map[[2]string]bool{}
	var done object
	for i, entry := range log {
		transition := entry["type"] == "run.transition"
		if transition && entry["state"] != "completed" {
			done = nil
		} else if transition && done == nil {
			done = entry
		}
		if !t.inside(entry["at"]) {
			continue
		}
		later := log[i+1:]
		switch {
		case transition && entry["state"] == "completed":
			t.observe(core.Obj(entry["observation"]))
		case transition && entry["state"] == "blocked" && strings.HasPrefix(core.Str(entry["actor"]), "worker:"):
			t.workerStop(entry, later, cmp.Or(core.Str(core.Obj(s["worker"])["role"]), "worker"))
		case entry["type"] == "session.check":
			t.countCheck(core.Obj(entry["result"]))
		case entry["type"] == "watch.stalled":
			key := [2]string{core.Str(entry["kind"]), core.Str(entry["since"])}
			if !seen[key] {
				seen[key] = true
				t.countStall(key, later)
			}
		}
	}
	created, completed := ParseTime(r["created_at"]), ParseTime(done["at"])
	if s["state"] == "completed" && !created.IsZero() && !completed.IsZero() && t.inside(done["at"]) {
		key := [2]string{mode(r), core.Str(r["kind"])}
		if t.durations[key] == nil {
			t.durations[key] = &elapsed{}
		}
		t.durations[key].add(created, completed)
	}
}

func (t *tally) countOpen(r, s object, now time.Time) {
	old := func(field string, limit time.Duration) bool {
		at := ParseTime(s[field])
		return !at.IsZero() && now.Sub(at) >= limit
	}
	if mode(r) == "coordination" {
		t.coordination++
		if !Terminal(s["state"]) && ChildrenSettled(s) && old("updated_at", 7*24*time.Hour) {
			t.unintegrated++
		}
		return
	}
	t.execution++
	if s["state"] == "running" && old("heartbeat_at", time.Hour) {
		t.silent++
	}
}

func (t *tally) countQuestions(inbox []any) {
	for _, row := range inbox {
		m := core.Obj(row)
		if m["sender"] != "worker" || m["kind"] != "question" || !t.inside(m["created_at"]) {
			continue
		}
		var answer time.Time
		for _, v := range inbox {
			reply := core.Obj(v)
			if id, ok := reply["id"].(string); ok && id == m["answered_by"] {
				answer = ParseTime(reply["created_at"])
				break
			}
		}
		t.questions.add(ParseTime(m["created_at"]), answer)
	}
}

func (t *tally) countCheck(result object) {
	state := core.Str(result["state"])
	if state != "passed" && state != "failed" {
		return
	}
	if t.checks == nil {
		t.checks = map[string]int64{}
	}
	t.checks[state]++
	t.checks["duration_ms"] += core.Int(result["duration_ms"], 0)
}

func (t *tally) countStall(key [2]string, later []object) {
	if t.stalls[key[0]] == nil {
		t.stalls[key[0]] = &elapsed{}
	}
	stall := t.stalls[key[0]]
	stall.open++
	for _, next := range later {
		if next["type"] != "watch.recovered" || next["kind"] != key[0] || next["since"] != key[1] {
			continue
		}
		if m, ok := next["minutes"].(json.Number); ok {
			if n, err := m.Float64(); err == nil {
				stall.minutes = append(stall.minutes, n)
				stall.open--
			}
		}
		return
	}
}
func (t *tally) workerStop(entry object, later []object, role string) {
	outcome, ok := entry["outcome"].(string)
	summary := core.Str(entry["summary"])
	if ok || strings.HasPrefix(summary, "worker reported") || strings.HasPrefix(summary, "worker stopped without") {
		var pickup time.Time
		for _, event := range later {
			actor := core.Str(event["actor"])
			if !strings.HasPrefix(actor, "worker:") && actor != "watcher" && actor != "reaper" && !strings.HasPrefix(core.Str(event["type"]), "watch.") {
				pickup = ParseTime(event["at"])
				break
			}
		}
		t.reports.add(ParseTime(entry["at"]), pickup)
	}
	if ok {
		t.outcomes[outcome]++
		if fields := core.Obj(entry["outcome_fields"]); fields != nil {
			t.fields[role] = append(t.fields[role], reportField{ParseTime(entry["at"]), fields["verified"] == true, core.Str(fields["unverified"])})
		}
		if outcome == "partial" || outcome == "blocked" {
			t.stuck++
			if entry["outcome_complete"] == true && entry["outcome_prompted"] != true {
				t.withOptions++
			}
		}
	}
}

type gap struct {
	start, end time.Time
	minutes    int64
}

func mergeGaps(list []gap) object {
	sort.Slice(list, func(i, j int) bool { return list[i].start.Before(list[j].start) })
	var merged []gap
	for _, g := range list {
		if len(merged) == 0 || g.start.After(merged[len(merged)-1].end) {
			merged = append(merged, g)
			continue
		}
		prev := &merged[len(merged)-1]
		if g.end.After(prev.end) {
			prev.end = g.end
		}
		prev.minutes = max(prev.minutes, g.minutes)
	}
	var total int64
	for _, g := range merged {
		switch {
		case g.minutes > 0 && total > math.MaxInt64-g.minutes:
			total = math.MaxInt64
		case g.minutes < 0 && total < math.MinInt64-g.minutes:
			total = math.MinInt64
		default:
			total += g.minutes
		}
	}
	return object{"count": len(merged), "minutes": total}
}

func stats(o options) (object, error) {
	root, now := o.get("--root", core.StateRoot()), time.Now()
	var days any
	t := tally{outcomes: map[string]int{}, stalls: map[string]*elapsed{}, durations: map[[2]string]*elapsed{}, fields: map[string][]reportField{}}
	if o.has("--days") {
		n := o.number("--days", 0)
		days = n
		since, ok := cutoff(now, n)
		if !ok {
			return nil, errors.New("--days is out of range")
		}
		t.since = since
	}
	var tasks taskTotals
	for _, dir := range runDirs(root) {
		r, s, e := readRecord(dir)
		if e != nil {
			continue
		}
		log := events(dir)
		t.count(r, s, log, now)
		if measuredTask(r) && t.inside(r["created_at"]) {
			tasks.add(measure(r, s, log))
		}
	}
	stalls, durations := object{}, map[string]object{}
	for k, e := range t.stalls {
		stalls[k] = e.report("stall")
	}
	for k, e := range t.durations {
		if durations[k[0]] == nil {
			durations[k[0]] = object{}
		}
		durations[k[0]][k[1]] = e.report("duration")
	}
	t.outcomes["stuck"], t.outcomes["stuck_with_options_unprompted"] = t.stuck, t.withOptions
	result := object{
		"window_days": days,
		"runs":        object{"execution": t.execution, "coordination": t.coordination},
		"reports":     t.reports.report("handoff"),
		"questions":   t.questions.report("handoff"),
		"outcomes":    t.outcomes,
		"stalls":      stalls,
		"durations":   durations,
		"now": object{
			"parents_unintegrated_over_7_days": t.unintegrated,
			"running_silent_over_60_minutes":   t.silent,
		},
	}
	t.addEventStats(root, result)
	if tasks.total > 0 {
		result["tasks"] = tasks.report()
	}
	if t.observations != nil {
		result["observe"] = t.observations
	}
	if t.checks != nil {
		result["verification"] = t.checks
	}
	if len(t.fields) > 0 {
		fields := object{}
		for role, list := range t.fields {
			fields[role] = reportFields(list)
		}
		result["report_fields"] = fields
	}
	return result, nil
}

// Coordinator and component events are recorded at the state root,
// independently of any individual session.
func (t *tally) addEventStats(root string, result object) {
	var gaps []gap
	held, left := 0, 0
	components := map[string]map[string]map[string]int{}
	for _, event := range events(root) {
		if !t.inside(event["at"]) {
			continue
		}
		switch event["type"] {
		case "coordinator.held":
			held++
		case "coordinator.left":
			left++
		case "watch.gap":
			start, end := ParseTime(event["from"]), ParseTime(event["at"])
			if m, ok := event["minutes"].(json.Number); ok && !start.IsZero() && !end.IsZero() {
				if n, e := m.Int64(); e == nil {
					gaps = append(gaps, gap{start, end, n})
				}
			}
		case "component.fired":
			c, r := core.Str(event["component"]), core.Str(event["rule"])
			if components[c] == nil {
				components[c] = map[string]map[string]int{}
			}
			if components[c][r] == nil {
				components[c][r] = map[string]int{}
			}
			components[c][r][core.Str(event["mode"])]++
		}
	}
	result["gaps"] = mergeGaps(gaps)
	result["coordinator_stops"] = object{"held": held, "left": left}
	result["components"] = components
}
