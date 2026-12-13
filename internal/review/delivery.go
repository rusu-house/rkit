package review

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/origin"
	"strconv"
	"strings"
)

// Only small, explicitly routine changes qualify for the configured single seat.
// Missing statistics, binaries and unfamiliar output keep the whole team.
func smallDiff(stats []byte) bool {
	rows := bytes.Split(bytes.TrimSuffix(stats, []byte{0}), []byte{0})
	if len(rows) > 8 {
		return false
	}
	remaining := 200
	for _, row := range rows {
		fields := bytes.SplitN(row, []byte{'\t'}, 3)
		if len(fields) != 3 || len(fields[2]) == 0 {
			return false
		}
		for _, v := range fields[:2] {
			n, err := strconv.Atoi(string(v))
			if err != nil || n < 0 || n > remaining {
				return false
			}
			remaining -= n
		}
	}
	return true
}

func deliveryTeam(d diff, human object) ([]object, error) {
	if human["required"] == false {
		stats, err := git(d.cwd, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", d.fork, d.head, "--")
		if err == nil && smallDiff(stats) {
			return config.DefaultReviewTeam(true)
		}
	}
	return config.DefaultReviewTeam(false)
}

func (q request) matches(r reviewRun) bool {
	if r.spec["cwd"] != q.cwd || r.trigger["native"] != true || r.trigger["base_sha"] != q.fork || r.trigger["target"] != q.target {
		return false
	}
	slots := array(r.trigger["reviewer_slots"])
	if len(slots) != len(q.team) {
		return false
	}
	for i, seat := range slots {
		route := obj(obj(seat)["routing"])
		for _, k := range []string{"kind", "model", "effort"} {
			if str(route[k]) != str(q.team[i][k]) {
				return false
			}
		}
	}
	return true
}

func (r reviewRun) approved(head string) error {
	l := r.build()
	if len(l.Reviewers) == 0 || len(l.blockers()) != 0 || r.covered() != head {
		return fmt.Errorf("Incomplete review. Inspect rkit review findings %s --markdown", r.dir)
	}
	for _, rv := range l.Reviewers {
		if rv.last().Verdict != pass || !strings.HasPrefix(head, rv.last().Target) || len(rv.last().Target) < 7 {
			return fmt.Errorf("Check the reviewer verdict in %s/report.md before shipping", rv.dir)
		}
	}
	return nil
}

// Delivery requires independent reports even for a documentation-only PR.
func Delivery(cwd, branch, base, head, repo, context string) (string, error) {
	if err := nativeCoordinator(); err != nil {
		return "", err
	}
	q := request{diff: diff{cwd: cwd, branch: branch, base: "origin/main", fork: base, target: base, head: head}, root: Ledger(repo), native: true, external: true, session: origin.CallerSession()}
	var err error
	if context != "" {
		q.context, err = readText(context)
		if err != nil {
			return "", err
		}
	}
	q.human, err = Assess(cwd, base, head)
	if err != nil {
		return "", err
	}
	q.team, err = deliveryTeam(q.diff, q.human)
	if err != nil {
		return "", err
	}
	if len(q.team) == 0 {
		return "", errors.New("No configured reviewers")
	}
	for range q.team {
		q.focus = append(q.focus, "read")
	}
	r, done := counted(q.root, cwd, branch, head)
	if r.dir != "" && read(r.dir, "status.json")["state"] != "completed" {
		if !q.matches(r) {
			return "", fmt.Errorf("Resolve the outstanding review first: %s", r.dir)
		}
		for _, slot := range r.reviewers() {
			if read(slot.dir, "status.json")["state"] != "completed" {
				if err = r.pending(true); err != nil {
					return "", err
				}
				break
			}
		}
		if r.covered() != head {
			if err = r.rereview(args.Args{}); err != nil {
				return "", err
			}
		}
	} else if r.dir != "" && q.matches(r) && reviewedHead(r.dir, r.trigger) == head {
		fmt.Fprintln(os.Stderr, "Reusing review:", r.dir)
	} else {
		if done >= reviewLimit {
			return "", r.limit(done)
		}
		id, err := q.create()
		if err != nil {
			return "", err
		}
		if err = q.launch(id); err != nil {
			return "", err
		}
		r = load(filepath.Join(q.root, id))
	}
	if err = r.approved(head); err != nil {
		return "", err
	}
	if read(r.dir, "status.json")["state"] != "completed" {
		a, err := parse("finish", []string{r.dir, "--summary", "Independent review passed for " + head})
		if err != nil {
			return "", err
		}
		if err = r.finish(a); err != nil {
			return "", err
		}
	}
	return r.dir, CheckDelivery(r.dir, cwd, branch, base, head, repo)
}

func CheckDelivery(dir, cwd, branch, base, head, repo string) error {
	r := load(dir)
	records, _ := ExactReviews([]string{Ledger(repo)}, cwd, head, base)
	for _, rec := range records {
		if rec.Dir == dir && rec.Base == base && r.spec["cwd"] == cwd && r.trigger["branch"] == branch && r.tip() == head {
			return r.approved(head)
		}
	}
	return errors.New("Missing completed review for this branch, base and commit")
}
