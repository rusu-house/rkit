package review

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"slices"
	"strconv"
	"strings"
)

const ledgerFile = "artifacts/findings.json"

type ledger struct {
	Finish    any        `json:"at_finish"`
	Findings  []*finding `json:"findings"`
	Head      any        `json:"head"`
	Notes     []object   `json:"notes"`
	Reviewers []reviewer `json:"reviewers"`
	Version   int        `json:"schema_version"`
}
type finding struct {
	Closure     *confirmation `json:"closure"`
	Condition   string        `json:"condition"`
	Disposition any           `json:"disposition"`
	ID          string        `json:"id"`
	Label       string        `json:"label"`
	Location    string        `json:"location"`
	Reviewer    string        `json:"reviewer"`
	Round       int           `json:"round"`
	Severity    string        `json:"severity"`
	Summary     string        `json:"summary"`
}
type confirmation struct {
	Round  int    `json:"round"`
	Status string `json:"status"`
}
type reviewer struct {
	ID     string  `json:"id"`
	Rounds []round `json:"rounds"`
	RunID  string  `json:"run_id"`
	dir    string
}
type round struct {
	Report  string `json:"report"`
	Number  int    `json:"round"`
	Target  string `json:"target"`
	Verdict string `json:"verdict"`
}

func (r reviewRun) reviewers() []reviewer {
	children := obj(read(r.dir, "status.json")["children"])
	dir := func(id string) string {
		if child, ok := obj(children[id])["run_dir"].(string); ok {
			return child
		}
		return filepath.Join(filepath.Dir(r.dir), id)
	}
	list := []reviewer{}
	if seats, ok := r.trigger["reviewer_slots"]; ok {
		for _, v := range array(seats) {
			slot := obj(v)
			id := str(slot["run_id"])
			list = append(list, reviewer{RunID: id, ID: str(obj(slot["routing"])["kind"]), dir: dir(id)})
		}
	} else {
		// Runs predating slots only identify the requested products.
		var ids []string
		for id := range children {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		byKind := map[string]reviewer{}
		for _, id := range ids {
			child := dir(id)
			kind := str(obj(read(child, "status.json")["worker"])["kind"])
			if _, exists := byKind[kind]; !exists {
				byKind[kind] = reviewer{ID: kind, RunID: id, dir: child}
			}
		}
		expected := []any{"claude", "codex"}
		if v, ok := r.trigger["reviewers"]; ok {
			expected = array(v)
		}
		for _, kind := range expected {
			rv := byKind[str(kind)]
			rv.ID = str(kind)
			list = append(list, rv)
		}
	}
	counts, order := map[string]int{}, map[string]int{}
	for _, rv := range list {
		counts[rv.ID]++
	}
	for i := range list {
		id := list[i].ID
		if id == "" {
			list[i].ID = fmt.Sprintf("r%d", i+1)
		} else if counts[id] > 1 {
			order[id]++
			list[i].ID += strconv.Itoa(order[id])
		}
	}
	return list
}

func regular(path string) bool { info, e := os.Stat(path); return e == nil && info.Mode().IsRegular() }
func number(n any) uint64 {
	v, _ := n.(json.Number)
	u, e := strconv.ParseUint(v.String(), 10, 64)
	if e != nil {
		return 0
	}
	return u
}

func rounds(child string) []string {
	if child == "" {
		return nil
	}
	type archive struct {
		rev      uint64
		at, path string
	}
	var old []archive
	entries, _ := os.ReadDir(filepath.Join(child, "followups"))
	for _, entry := range entries {
		path := filepath.Join("followups", entry.Name())
		if !regular(filepath.Join(child, path, "report.md")) {
			continue
		}
		s := read(filepath.Join(child, path), "status.json")
		old = append(old, archive{number(s["revision"]), str(s["updated_at"]), filepath.Join(path, "report.md")})
	}
	slices.SortFunc(old, func(a, b archive) int {
		return cmp.Or(cmp.Compare(a.rev, b.rev), cmp.Compare(a.at, b.at), cmp.Compare(a.path, b.path))
	})
	var paths []string
	// A crash between preserving and removing the previous report can
	// leave two files for one assignment. Only count completed, matching
	// receipts once, even if the new status has already been published.
	external := obj(read(child, "run.json")["trigger"])["external"] == true
	seen := map[string]bool{}
	add := func(path string) {
		if external {
			dir := filepath.Dir(filepath.Join(child, path))
			status := read(dir, "status.json")
			header := str(obj(status["worker"])["report_header"])
			if status["state"] != "completed" || header == "" || seen[header] {
				return
			}
			text, err := readText(filepath.Join(child, path))
			if err != nil || !strings.HasPrefix(text, "# "+header+"\n") {
				return
			}
			seen[header] = true
		}
		paths = append(paths, path)
	}
	for _, entry := range old {
		add(entry.path)
	}
	if regular(filepath.Join(child, "report.md")) {
		add("report.md")
	}
	return paths
}

func (r reviewRun) build() *ledger {
	head := ""
	if r.trigger["native"] == true && read(r.dir, "status.json")["state"] == "completed" {
		// A failed save after completion must still allow finish to be retried.
		head = str(obj(read(r.dir, requestsFile)["finished"])["head"])
	}
	return r.project(r.buildFor(nil), head)
}

// Keep the persisted ledger shared, but present only fixes on this review's branch.
func (r reviewRun) project(raw *ledger, head string) *ledger {
	if r.trigger["native"] != true {
		return raw
	}
	view := *raw
	view.Findings = append([]*finding(nil), raw.Findings...)
	for i, f := range raw.Findings {
		entry := obj(f.Disposition)
		if entry["kind"] != "fixed" {
			continue
		}
		if head == "" {
			head = r.tip()
		}
		fix := reachableFix(entry, str(r.spec["cwd"]), str(r.trigger["head"]), head)
		copy := *f
		copy.Disposition = nil
		if fix != "" {
			copy.Disposition = object{"kind": "fixed", "value": fix, "at": entry["at"]}
		}
		view.Findings[i] = &copy
	}
	return &view
}

// Filter before applying findings and closures. A fix on a different fork
// must not close an issue on this one, or introduce a new blocker here.
func (r reviewRun) buildFor(include func(dir string, round int) bool) *ledger {
	prev := read(r.dir, ledgerFile)
	kept := map[string]any{}
	for _, v := range array(prev["findings"]) {
		if d := obj(v)["disposition"]; d != nil {
			kept[str(obj(v)["id"])] = d
		}
	}
	l := &ledger{Version: 1, Head: r.trigger["head"], Reviewers: r.reviewers(), Findings: []*finding{}, Notes: []object{}, Finish: prev["at_finish"]}
	for i := range l.Reviewers {
		rv := &l.Reviewers[i]
		rv.Rounds = []round{}
		for j, path := range rounds(rv.dir) {
			if include != nil && !include(rv.dir, j+1) {
				continue
			}
			text, _ := readText(filepath.Join(rv.dir, path))
			rec := parseReport(text, rv.ID, j+1)
			rv.Rounds = append(rv.Rounds, round{path, j + 1, rec.Target, rec.Verdict})
			l.Notes = append(l.Notes, rec.Notes...)
			for _, c := range rec.Closures {
				l.apply(rv.ID, j+1, c)
			}
			for _, f := range rec.Findings {
				l.add(rv.ID, j+1, f, kept)
			}
		}
		if len(rv.Rounds) == 0 {
			l.Notes = append(l.Notes, note("no-report", rv.ID, 0, "", "Missing report.md"))
		}
	}
	return l
}

func (l *ledger) apply(who string, n int, c mark) {
	for _, f := range l.Findings {
		if f.Reviewer != who || f.Round >= n || f.ID != c.ID && strings.TrimPrefix(f.ID, who+"-") != c.ID {
			continue
		}
		if f.Closure == nil || f.Closure.Round != n || f.Closure.Status == closed {
			f.Closure = &confirmation{n, c.Status}
		}
		return
	}
}

func fileOf(location string) string {
	path, _, _ := strings.Cut(location, ":")
	for strings.HasPrefix(path, "./") {
		path = path[2:]
	}
	return path
}

// A label may be reused in a later report. Keep the first ID for the same
// file, but make a separate finding when the label identifies another file.
func (l *ledger) add(who string, n int, f item, kept map[string]any) {
	key := who + "-" + f.ID
	place := fileOf(f.Location)
	reused := false
	for _, prev := range l.Findings {
		if prev.Reviewer != who || prev.Label != f.ID {
			continue
		}
		reused = true
		if place != "" && fileOf(prev.Location) != place || place == "" && (f.Severity != prev.Severity || f.Condition != prev.Condition) {
			continue
		}
		if prev.Round != n {
			prev.Closure = &confirmation{n, open}
		}
		if place == "" {
			l.Notes = append(l.Notes, note("restated", who, n, key, "No location for "+f.ID+". Treated as a repeated finding."))
		}
		return
	}
	if reused {
		key += fmt.Sprintf("-r%d", n)
		l.Notes = append(l.Notes, note("reused-id", who, n, key, "Finding ID "+f.ID+" already refers to a different finding"))
	}
	l.Findings = append(l.Findings, &finding{ID: key, Reviewer: who, Label: f.ID, Round: n, Severity: f.Severity, Condition: f.Condition, Location: f.Location, Summary: core.Sanitize(f.Summary, 200), Disposition: kept[key]})
}

func (r reviewRun) update(change func(*ledger) error) (*ledger, error) {
	lock, err := core.Lock(filepath.Join(r.dir, ".findings.lock"), true)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	l := r.buildFor(nil)
	if err := change(l); err != nil {
		return nil, err
	}
	return l, core.AtomicJSON(filepath.Join(r.dir, ledgerFile), l)
}
