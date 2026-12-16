package review

import (
	"bytes"
	"fmt"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"slices"
	"strings"
)

const requestsFile = "artifacts/rereview.json"

func (r reviewRun) saveCoverage(request object, head string) error {
	lock, err := core.Lock(filepath.Join(r.dir, ".rereview.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	kept := read(r.dir, requestsFile)
	requests := append([]any{}, core.Array(kept["requests"])...)
	finished := kept["finished"]
	if request != nil {
		requests = append(requests, request)
	} else {
		finished = object{"head": head, "at": core.Timestamp()}
	}
	return core.AtomicJSON(filepath.Join(r.dir, requestsFile), object{"requests": requests, "finished": finished})
}

// A renamed native review can follow the checked-out branch only when
// the original ref is gone and the entire review history is still present.
func (r reviewRun) branch() string {
	old := core.Str(r.trigger["branch"])
	cwd := core.Str(r.spec["cwd"])
	if old == "" || cwd == "" || r.trigger["native"] != true || value(cwd, "rev-parse", "--verify", "--quiet", "refs/heads/"+old) != "" {
		return old
	}
	name := value(cwd, "branch", "--show-current")
	head := value(cwd, "rev-parse", "HEAD")
	if name == "" || !ancestor(cwd, core.Str(r.trigger["head"]), head) {
		return old
	}
	for _, v := range core.Array(read(r.dir, requestsFile)["requests"]) {
		if !ancestor(cwd, core.Str(core.Obj(v)["head"]), head) {
			return old
		}
	}
	return name
}

func (r reviewRun) tip() string {
	return value(core.Str(r.spec["cwd"]), "rev-parse", "--verify", "--quiet", "refs/heads/"+r.branch()+"^{commit}")
}

// For repeated attempts only the final request for a round can establish
// coverage. An undecided report cannot extend the chain of reviewed commits.
func (r reviewRun) reach(requests []any, rv reviewer) []string {
	latest := map[int64]int{}
	for i, v := range requests {
		if core.Obj(v)["run_dir"] == rv.dir {
			latest[core.Int(core.Obj(v)["round"], 0)] = i
		}
	}
	decided := func(n int64) bool {
		if n <= 0 || n > int64(len(rv.Rounds)) {
			return false
		}
		verdict := rv.Rounds[n-1].Verdict
		return verdict != "" && verdict != undecided
	}
	heads := []string{core.Str(r.trigger["base_sha"])}
	if decided(1) {
		heads = append(heads, core.Str(r.trigger["head"]))
	}
	for i, v := range requests {
		req := core.Obj(v)
		n := core.Int(req["round"], 0)
		if req["run_dir"] != rv.dir || latest[n] != i || !decided(n) {
			continue
		}
		head := core.Str(req["head"])
		if r.trigger["external"] == true {
			receipt := core.Str(req["report_header"])
			text, err := core.ReadText(filepath.Join(rv.dir, rv.Rounds[n-1].Report))
			if err != nil || receipt == "" || !strings.HasPrefix(text, "# "+receipt+"\n") || !strings.HasPrefix(head, rv.Rounds[n-1].Target) {
				continue
			}
		}
		if slices.Contains(heads, core.Str(req["since"])) && !slices.Contains(heads, head) {
			heads = append(heads, head)
		}
	}
	return heads
}

// covered returns the last commit that a reviewer has read. Each request starts
// from what that reviewer read before, so one reviewer is enough after the first
// round. Until every reviewer has decided once, only the base is covered.
func (r reviewRun) covered() string {
	start := core.Str(r.trigger["head"])
	tip := r.tip()
	requests := core.Array(read(r.dir, requestsFile)["requests"])
	var read []string
	for _, rv := range r.recorded().Reviewers {
		if rv.dir == "" {
			return start
		}
		heads := r.reach(requests, rv)
		if len(heads) == 1 {
			return heads[0]
		}
		read = append(read, heads...)
	}
	for i := len(requests) - 1; i >= 0; i-- {
		head := core.Str(core.Obj(requests[i])["head"])
		if slices.Contains(read, head) && tip != "" && ancestor(core.Str(r.spec["cwd"]), head, tip) {
			return head
		}
	}
	return start
}

// covers reports whether the reviewed commits still describe head. Merging the
// base changes the commit but not the diff, so it needs no new review.
func (r reviewRun) covers(head string) bool {
	cwd, done := core.Str(r.spec["cwd"]), r.covered()
	if done == head {
		return true
	}
	if !ancestor(cwd, done, head) {
		return false
	}
	base := core.Str(r.trigger["base"])
	reviewed, err := Diff(cwd, value(cwd, "merge-base", base, done), done)
	if err != nil || len(reviewed) == 0 {
		return false
	}
	current, err := Diff(cwd, value(cwd, "merge-base", base, head), head)
	return err == nil && bytes.Equal(reviewed, current)
}

func (r reviewRun) completed() bool { return read(r.dir, "status.json")["state"] == "completed" }

const reviewLimit = 3

func counted(root, cwd, branch, head string) (reviewRun, int) {
	base := baseRef(cwd, "")
	if base == "" {
		base = value(cwd, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main")
	}
	return countedFrom(root, cwd, branch, head, base)
}

// created_at has one-second precision. Never use commit hash ordering
// to break a tie between a recheck and an expanded team on the same branch.
func laterReview(a, b reviewRun) bool {
	if x, y := core.Str(a.spec["created_at"]), core.Str(b.spec["created_at"]); x != y {
		return x > y
	}
	return core.Str(a.trigger["requested_at"]) >= core.Str(b.trigger["requested_at"])
}

func countedFrom(root, cwd, branch, head, base string) (reviewRun, int) {
	var latest reviewRun
	done := 0
	for _, r := range repositoryReviews(root) {
		start := core.Str(r.trigger["head"])
		if !ancestor(cwd, start, head) || r.merged(cwd, reviewedHead(r.dir, r.trigger), base) {
			continue
		}
		if r.trigger["branch"] != branch && (r.spec["cwd"] != cwd || ancestor(cwd, start, base) || r.branch() != branch) {
			continue
		}
		most := 0
		for _, rv := range r.reviewers() {
			most = max(most, len(rounds(rv.dir)))
		}
		done += most
		if laterReview(r, latest) {
			latest = r
		}
	}
	return latest, done
}

func (r reviewRun) limit(done int) error {
	if !run.Terminal(read(r.dir, "status.json")["state"]) {
		summary := fmt.Sprintf("Review unresolved after %d rounds", done)
		_, err := run.Checkpoint(r.dir, map[string][]string{"--state": {"blocked"}, "--actor": {"coordinator"}, "--summary": {summary}, "--blocker": {summary}, "--next-action": {"Simplify, split or withdraw the change. Review the new version on a new branch"}})
		if err != nil {
			return err
		}
	}
	fmt.Println(r.build().table(""))
	return refuse("Review limit reached (%d/%d). Another round rarely settles it. Simplify, split or withdraw the change, and review the new version on a new branch.", done, reviewLimit)
}
