package review

import (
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
	requests := append([]any{}, array(kept["requests"])...)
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
	old := str(r.trigger["branch"])
	cwd := str(r.spec["cwd"])
	if old == "" || cwd == "" || r.trigger["native"] != true || value(cwd, "rev-parse", "--verify", "--quiet", "refs/heads/"+old) != "" {
		return old
	}
	name := value(cwd, "branch", "--show-current")
	head := value(cwd, "rev-parse", "HEAD")
	if name == "" || !ancestor(cwd, str(r.trigger["head"]), head) {
		return old
	}
	for _, v := range array(read(r.dir, requestsFile)["requests"]) {
		if !ancestor(cwd, str(obj(v)["head"]), head) {
			return old
		}
	}
	return name
}

func (r reviewRun) tip() string {
	return value(str(r.spec["cwd"]), "rev-parse", "--verify", "--quiet", "refs/heads/"+r.branch()+"^{commit}")
}

// For repeated attempts only the final request for a round can establish
// coverage. An undecided report cannot extend the chain of reviewed commits.
func (r reviewRun) reach(requests []any, rv reviewer) []string {
	latest := map[uint64]int{}
	for i, v := range requests {
		if obj(v)["run_dir"] == rv.dir {
			latest[number(obj(v)["round"])] = i
		}
	}
	decided := func(n uint64) bool {
		if n == 0 || n > uint64(len(rv.Rounds)) {
			return false
		}
		verdict := rv.Rounds[n-1].Verdict
		return verdict != "" && verdict != undecided
	}
	heads := []string{str(r.trigger["base_sha"])}
	if decided(1) {
		heads = append(heads, str(r.trigger["head"]))
	}
	for i, v := range requests {
		req := obj(v)
		n := number(req["round"])
		if req["run_dir"] != rv.dir || latest[n] != i || !decided(n) {
			continue
		}
		head := str(req["head"])
		if r.trigger["external"] == true {
			receipt := str(req["report_header"])
			text, err := readText(filepath.Join(rv.dir, rv.Rounds[n-1].Report))
			if err != nil || receipt == "" || !strings.HasPrefix(text, "# "+receipt+"\n") || !strings.HasPrefix(head, rv.Rounds[n-1].Target) {
				continue
			}
		}
		if slices.Contains(heads, str(req["since"])) && !slices.Contains(heads, head) {
			heads = append(heads, head)
		}
	}
	return heads
}
func (r reviewRun) covered() string {
	start := str(r.trigger["head"])
	tip := r.tip()
	requests := array(read(r.dir, requestsFile)["requests"])
	var common []string
	for _, rv := range r.buildFor(nil).Reviewers {
		if rv.dir == "" {
			return start
		}
		heads := r.reach(requests, rv)
		if common == nil {
			common = heads
		} else {
			common = slices.DeleteFunc(common, func(head string) bool { return !slices.Contains(heads, head) })
		}
	}
	if common == nil {
		return start
	}
	for i := len(requests) - 1; i >= 0; i-- {
		head := str(obj(requests[i])["head"])
		if slices.Contains(common, head) && tip != "" && ancestor(str(r.spec["cwd"]), head, tip) {
			return head
		}
	}
	if slices.Contains(common, start) {
		return start
	}
	return str(r.trigger["base_sha"])
}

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
	if x, y := str(a.spec["created_at"]), str(b.spec["created_at"]); x != y {
		return x > y
	}
	return str(a.trigger["requested_at"]) >= str(b.trigger["requested_at"])
}

func countedFrom(root, cwd, branch, head, base string) (reviewRun, int) {
	var latest reviewRun
	done := 0
	for _, r := range repositoryReviews(root) {
		start := str(r.trigger["head"])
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
		_, err := run.Checkpoint(r.dir, map[string][]string{"--state": {"blocked"}, "--actor": {"coordinator"}, "--summary": {summary}, "--blocker": {summary}, "--next-action": {"Ask the user whether to continue with the remaining findings"}})
		if err != nil {
			return err
		}
	}
	fmt.Println(r.build().table(""))
	return refuse("Review limit reached (%d/%d). Report open findings. Retry with --over-limit '<reason>' only if approved.", done, reviewLimit)
}
