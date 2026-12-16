package review

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/origin"
	"strings"
)

func (q request) matches(r reviewRun) bool {
	if r.spec["cwd"] != q.cwd || r.trigger["native"] != true || r.trigger["base_sha"] != q.fork || r.trigger["target"] != q.target {
		return false
	}
	if digest := r.trigger["context_sha256"]; digest != nil {
		if q.contextHash() != digest {
			return false
		}
	} else {
		for _, slot := range r.reviewers() {
			b, err := os.ReadFile(filepath.Join(slot.dir, "artifacts/context.md"))
			if err != nil && !os.IsNotExist(err) || string(b) != q.context {
				return false
			}
		}
	}
	slots := core.Array(r.trigger["reviewer_slots"])
	if len(slots) != len(q.team) {
		return false
	}
	for i, seat := range slots {
		route := core.Obj(core.Obj(seat)["routing"])
		for _, k := range []string{"kind", "model", "effort"} {
			if core.Str(route[k]) != core.Str(q.team[i][k]) {
				return false
			}
		}
	}
	return true
}

func (r reviewRun) approved(head string) error {
	l := r.project(r.buildFor(nil), head)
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

// ForShip requires independent reports even for a documentation-only PR.
func ForShip(cwd, branch, base, head, repo, context string, human object) (string, error) {
	if err := nativeCoordinator(); err != nil {
		return "", err
	}
	q := request{diff: diff{cwd: cwd, branch: branch, base: "origin/main", fork: base, target: base, head: head}, root: Ledger(repo), native: true, external: true, session: origin.CallerSession(), human: human}
	var err error
	if context != "" {
		q.context, err = core.ReadText(context)
		if err != nil {
			return "", err
		}
	}
	r, done := countedFrom(q.root, cwd, branch, head, base)
	pending := r.dir != "" && read(r.dir, "status.json")["state"] != "completed"
	exact := r.dir != "" && !pending && reviewedHead(r.dir, r.trigger) == head
	if err := q.shipTeam(r, pending || exact); err != nil {
		return "", err
	}
	switch {
	case pending:
		again, err := q.resumeShip(r, repo)
		if err != nil {
			return "", err
		}
		if again {
			return ForShip(cwd, branch, base, head, repo, context, human)
		}
	case exact && q.matches(r):
		fmt.Fprintln(os.Stderr, "Reusing review:", r.dir)
	default:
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
	return q.completeShip(r, repo)
}

func (q *request) shipTeam(r reviewRun, current bool) error {
	var err error
	q.team, err = selectTeam(q.diff, q.human)
	if err != nil {
		return err
	}
	if len(q.team) == 0 {
		return errors.New("No configured reviewers")
	}
	// A smaller diff must not remove the reviewer who requested a fix.
	if current && len(core.Array(r.trigger["reviewer_slots"])) > len(q.team) {
		q.team, err = config.DefaultReviewTeam(false)
		if err != nil {
			return err
		}
	}
	q.forkChecks, err = forkChecks(q.root, q.cwd, q.fork, q.head, r.dir, q.team)
	if errors.Is(err, errReviewer) && len(q.team) == 1 {
		q.team, err = config.DefaultReviewTeam(false)
		if err != nil {
			return err
		}
		q.forkChecks, err = forkChecks(q.root, q.cwd, q.fork, q.head, r.dir, q.team)
	}
	if err != nil {
		return err
	}
	for range q.team {
		q.focus = append(q.focus, "read")
	}
	if q.forkChecks != "" {
		q.context += "\nVerify each inherited must-fix on this branch. Only pass if every listed issue is fixed:\n" + q.forkChecks
	}
	return nil
}

// If a fix outgrows single review, finish the original recheck first. The full
// team must then review the latest commit, so report true to ask for it.
func (q request) resumeShip(r reviewRun, repo string) (bool, error) {
	growing := len(core.Array(r.trigger["reviewer_slots"])) == 1 && len(q.team) > 1
	prior := q
	if growing {
		var err error
		prior.team, err = config.DefaultReviewTeam(true)
		if err != nil {
			return false, err
		}
	}
	if !prior.matches(r) {
		return false, fmt.Errorf("Review settings, base or context changed. Resolve the outstanding review first: %s", r.dir)
	}
	if err := prior.resume(r); err != nil {
		return false, err
	}
	if r.covered() != q.head {
		if err := r.rereview(args.Args{}); err != nil {
			return false, err
		}
	}
	if growing {
		if _, err := q.completeShip(r, repo); err != nil {
			return false, err
		}
	}
	return growing, nil
}

func (q request) completeShip(r reviewRun, repo string) (string, error) {
	cwd, branch, base, head := q.cwd, q.branch, q.fork, q.head
	if err := r.checkForks(q.root, cwd, base, head); err != nil {
		return "", err
	}
	if err := r.approved(head); err != nil {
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
	return r.dir, CheckShip(r.dir, cwd, branch, base, head, repo)
}

func CheckShip(dir, cwd, branch, base, head, repo string) error {
	r := load(dir)
	if err := r.checkForks(Ledger(repo), cwd, base, head); err != nil {
		return err
	}
	records, _ := ExactReviews([]string{Ledger(repo)}, cwd, head, base)
	for _, rec := range records {
		if rec.Dir == dir && rec.Base == base && r.spec["cwd"] == cwd && r.branch() == branch && r.tip() == head {
			return r.approved(head)
		}
	}
	return errors.New("Missing completed review for this branch, base and commit")
}

// Only resume the stored request, never silently retarget a pending slot.
func (q request) resume(r reviewRun) error {
	q.head = core.Str(r.trigger["head"])
	q.base = core.Str(r.trigger["base"])
	pending := false
	for i, slot := range r.reviewers() {
		status := read(slot.dir, "status.json")
		if status["state"] == "completed" {
			continue
		}
		pending = true
		if status == nil || status["state"] == "queued" && status["worker"] == nil {
			parent := filepath.Base(r.dir)
			if slot.RunID != childID(parent, i) || slot.dir != filepath.Join(q.root, slot.RunID) {
				return errors.New("Unexpected review slot")
			}
			stored := core.Obj(core.Array(r.trigger["reviewer_slots"])[i])
			q.focus[i] = core.Str(stored["focus"])
			q.team[i] = core.Obj(stored["routing"])
			if _, err := q.launchChild(parent, slot.RunID, i, q.scope()); err != nil {
				return err
			}
		}
	}
	if pending {
		return r.pending(true)
	}
	return nil
}

func (r reviewRun) checkForks(root, cwd, base, head string) error {
	var team []object
	for _, seat := range core.Array(r.trigger["reviewer_slots"]) {
		team = append(team, core.Obj(core.Obj(seat)["routing"]))
	}
	required, err := forkChecks(root, cwd, base, head, r.dir, team)
	if err != nil {
		return err
	}
	if required != core.Str(r.trigger["fork_checks"]) {
		return errors.New("Cross-branch findings changed. Rerun pr ship")
	}
	return nil
}

// A separate fork cannot use another branch's confirmation. Include the
// issue and its reachable fix in a fresh request to the original reviewer.
var errReviewer = errors.New("Restore the original reviewer")

func forkChecks(root, cwd, base, head, except string, team []object) (string, error) {
	var checks strings.Builder
	for _, other := range repositoryReviews(root) {
		if other.dir == except || other.trigger["base_sha"] != base || !ancestor(cwd, core.Str(other.trigger["head"]), head) {
			continue
		}
		requests := core.Array(read(other.dir, requestsFile)["requests"])
		relevant := other.buildFor(func(dir string, round int) bool {
			if round == 1 {
				return true
			}
			for i := len(requests) - 1; i >= 0; i-- {
				req := core.Obj(requests[i])
				if req["run_dir"] == dir && core.Int(req["round"], 0) == int64(round) {
					target := core.Str(req["head"])
					// Only exclude a round when its commit is known and definitely unrelated.
					if fullSHA.MatchString(target) {
						if common := value(cwd, "merge-base", target, head); common != "" {
							return common == target
						}
					}
					break
				}
			}
			return true
		})
		for _, b := range relevant.blockers() {
			if b.Code == "open-must-fix" {
				return "", errors.New(explain(other.dir, []reason{b}))
			}
			if b.Code != "unconfirmed-fix" {
				continue
			}
			for _, id := range b.Findings {
				for _, f := range relevant.Findings {
					if f.ID != id {
						continue
					}
					fix := reachableFix(core.Obj(f.Disposition), cwd, core.Str(other.trigger["head"]), head)
					if fix == "" {
						return "", fmt.Errorf("Unverified fixes: record the fix on this branch with rkit review dispose %s %s --fixed COMMIT", other.dir, id)
					}
					if !sameReviewer(other, f.Reviewer, team) {
						return "", fmt.Errorf("%w for %s in %s", errReviewer, id, other.dir)
					}
					fmt.Fprintf(&checks, "%s %s %s %s %s (fix %s)\n", filepath.Base(other.dir), id, f.Location, f.Condition, f.Summary, fix)
				}
			}
		}
	}
	return checks.String(), nil
}

func reachableFix(disposition object, cwd, start, head string) string {
	fixes := append(core.Array(disposition["previous_fixes"]), disposition["value"])
	for i := len(fixes) - 1; i >= 0; i-- {
		fix := core.Str(fixes[i])
		if !fullSHA.MatchString(fix) {
			fix = resolveFix(cwd, fix)
		}
		if fullSHA.MatchString(fix) && fix != start && ancestor(cwd, start, fix) && ancestor(cwd, fix, head) {
			return fix
		}
	}
	return ""
}

func sameReviewer(r reviewRun, who string, team []object) bool {
	slots := core.Array(r.trigger["reviewer_slots"])
	for i, rv := range r.reviewers() {
		if rv.ID != who || i >= len(slots) {
			continue
		}
		original := core.Obj(core.Obj(slots[i])["routing"])
		for _, route := range team {
			if original["kind"] == route["kind"] && original["model"] == route["model"] && original["effort"] == route["effort"] {
				return true
			}
		}
	}
	return false
}
