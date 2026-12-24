package review

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/origin"
)

// ForShip requires independent reports even for a documentation-only PR. It
// continues the branch's own review and never looks at other branches.
func ForShip(cwd, branch, base, head, repo, context string, human object) (string, error) {
	if err := nativeCoordinator(); err != nil {
		return "", err
	}
	q := request{diff: diff{cwd: cwd, branch: branch, base: "origin/main", fork: base, target: base, head: head}, root: Ledger(repo), native: true, external: true, session: origin.CallerSession(), human: human}
	var err error
	if context != "" {
		if q.context, err = core.ReadText(context); err != nil {
			return "", err
		}
	}
	q.team, err = selectTeam(q.human, false)
	if err != nil {
		return "", err
	}
	if len(q.team) == 0 {
		return "", errors.New("No configured reviewers")
	}
	for range q.team {
		q.focus = append(q.focus, "read")
	}
	r, done := countedFrom(q.root, cwd, branch, head, base)
	switch {
	case r.dir == "":
	case r.asked(q):
		// A change that outgrew a single reviewer needs a review by the whole team.
		enough := len(core.Array(r.trigger["reviewer_slots"])) >= len(q.team)
		if enough && r.completed() && r.covers(head) {
			if err := r.approved(head); err != nil {
				return "", err
			}
			fmt.Fprintln(os.Stderr, "Reusing review:", r.dir)
			return r.dir, nil
		}
		if enough || !r.completed() {
			if err := r.advance(q); err != nil {
				return "", err
			}
		}
		if enough {
			return r.dir, r.approved(head)
		}
		_, done = countedFrom(q.root, cwd, branch, head, base)
	case !r.completed():
		return "", fmt.Errorf("Review context changed. Resolve the outstanding review first: %s", r.dir)
	}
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
	return r.dir, r.close(head)
}

// asked reports whether this review had the same instructions and base.
func (r reviewRun) asked(q request) bool {
	return r.spec["cwd"] == q.cwd && r.trigger["base"] == q.base && r.trigger["native"] == true && r.trigger["context_sha256"] == q.contextHash()
}

// advance collects missing reports, asks again about new commits and closes
// the review.
func (r reviewRun) advance(q request) error {
	if err := r.resume(q.context); err != nil {
		return err
	}
	if !r.covers(q.head) {
		if err := r.rereview(args.Args{}); err != nil {
			return err
		}
	}
	return r.close(q.head)
}

func (r reviewRun) close(head string) error {
	if err := r.approved(head); err != nil {
		return err
	}
	a, err := parse("finish", []string{r.dir, "--summary", "Independent review passed for " + head})
	if err != nil {
		return err
	}
	return r.finish(a)
}

func (r reviewRun) approved(head string) error {
	if err := r.passed(head); err != nil {
		return err
	}
	// An older parent can receive a new request after this review passed.
	// Check the verdicts, not the order in which the parents were created.
	var covered string
	for _, other := range branchReviews(filepath.Dir(r.dir), r.branch()) {
		if other.dir == r.dir {
			continue
		}
		if covered == "" {
			covered = r.covered()
		}
		if !other.requested(head, covered) {
			continue
		}
		if !other.completed() || other.passed(head) != nil {
			return fmt.Errorf("Another review of this change is incomplete or did not pass. Inspect rkit review findings %s --markdown", other.dir)
		}
	}
	return nil
}

func (r reviewRun) requested(head, covered string) bool {
	matches := func(v any) bool { return v == head || v == covered }
	receipt := read(r.dir, requestsFile)
	if matches(r.trigger["head"]) || matches(core.Obj(receipt["finished"])["head"]) {
		return true
	}
	for _, req := range core.Array(receipt["requests"]) {
		if matches(core.Obj(req)["head"]) {
			return true
		}
	}
	// Native and manually submitted reviews also keep the current commit
	// with the reviewer assignment, even if the parent lost its request file.
	for _, slot := range r.reviewers() {
		if matches(core.Obj(read(slot.dir, "status.json")["worker"])["head"]) {
			return true
		}
	}
	return false
}

func (r reviewRun) passed(head string) error {
	l := r.project(r.recorded(), head)
	if len(l.Reviewers) == 0 || len(l.blockers()) != 0 || !r.covers(head) {
		return fmt.Errorf("Incomplete review. Inspect rkit review findings %s --markdown", r.dir)
	}
	for _, rv := range l.Reviewers {
		if rv.last().Verdict != pass {
			return fmt.Errorf("Check the reviewer verdict in %s/report.md before shipping", rv.dir)
		}
	}
	return nil
}

func CheckShip(dir, cwd, branch, head string) error {
	r := load(dir)
	if !r.completed() || r.spec["cwd"] != cwd || r.branch() != branch || r.tip() != head {
		return errors.New("Missing completed review for this branch and commit")
	}
	return r.approved(head)
}

// resume starts the slots that never ran, with the stored request.
func (r reviewRun) resume(context string) error {
	q := request{context: context, external: true, native: true, root: filepath.Dir(r.dir), session: origin.CallerSession(), human: core.Obj(r.trigger["human_review"])}
	q.cwd, q.branch = core.Str(r.spec["cwd"]), core.Str(r.trigger["branch"])
	q.base, q.fork = core.Str(r.trigger["base"]), core.Str(r.trigger["base_sha"])
	q.target, q.head = core.Str(r.trigger["target"]), core.Str(r.trigger["head"])
	for _, v := range core.Array(r.trigger["reviewer_slots"]) {
		q.focus = append(q.focus, core.Str(core.Obj(v)["focus"]))
		q.team = append(q.team, core.Obj(core.Obj(v)["routing"]))
	}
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
