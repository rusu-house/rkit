package review

import (
	"ai-harness/internal/args"
	"ai-harness/internal/core"
	"ai-harness/internal/run"
	"bufio"
	"os"
	"path/filepath"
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
	return object{"ledger": root, "since": since, "reviews": reviews, "max_rounds": maxRounds, "first_verdicts": verdicts, "findings": findings, "must_fix": fixes, "unverified": unverified, "skips": skips}
}
