package review

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"slices"
	"strings"
	"time"
)

type object = map[string]any

func read(dir, file string) object { o, _ := core.Object(filepath.Join(dir, file)); return o }
func value(cwd string, args ...string) string {
	b, e := git(cwd, args...)
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
func ancestor(cwd, older, newer string) bool {
	_, err := git(cwd, "merge-base", "--is-ancestor", older, newer)
	return err == nil
}

var githubURL = regexp.MustCompile("(?i)github\\.com[:/]+([^/\\s]+)/([^/\\s]+?)(?:\\.git)?/*$")

func Repository(cwd, remote, branch string) string {
	named := remote == "" || (!strings.Contains(remote, "://") && !strings.Contains(remote, "@"))
	if remote == "" {
		for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
			remote = value(cwd, "config", "--get", key)
			if remote != "" {
				break
			}
		}
		if remote == "" {
			remote = "origin"
		}
	}
	if named {
		remote = value(cwd, "remote", "get-url", "--push", remote)
	}
	m := githubURL.FindStringSubmatch(remote)
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1] + "/" + m[2])
}
func Ledger(repo string) string {
	if repo == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(repo))
	return filepath.Join(core.StateRoot(), "runs", fmt.Sprintf("%s-%x", strings.ReplaceAll(repo, "/", "-"), sum[:4]))
}
func baseRef(cwd, remote string) string {
	if remote != "" && !strings.Contains(remote, "://") && !strings.Contains(remote, "@") {
		if base := value(cwd, "rev-parse", "--abbrev-ref", remote+"/HEAD"); base != "" {
			return base
		}
	}
	return value(cwd, "rev-parse", "--abbrev-ref", "origin/HEAD")
}

func missingReports(trigger, status object) ([]string, error) {
	var required []string
	invalid := fmt.Errorf("Invalid reviewer configuration")
	slots, explicit := trigger["reviewer_slots"]
	if explicit {
		for _, raw := range core.Array(slots) {
			slot := core.Obj(raw)
			if core.Obj(slot["routing"]) == nil {
				return nil, invalid
			}
			required = append(required, core.Str(slot["run_id"]))
		}
	} else if reviewers, ok := trigger["reviewers"]; ok {
		for _, v := range core.Array(reviewers) {
			required = append(required, core.Str(v))
		}
	} else {
		required = []string{"claude", "codex"}
	}
	if len(required) == 0 {
		return nil, invalid
	}
	for i, id := range required {
		if strings.TrimSpace(id) == "" || slices.Contains(required[:i], id) {
			return nil, invalid
		}
	}
	done := map[string]bool{}
	for id, item := range core.Obj(status["children"]) {
		dir := core.Str(core.Obj(item)["run_dir"])
		if dir == "" {
			continue
		}
		child := read(dir, "status.json")
		report, err := os.Stat(filepath.Join(dir, "report.md"))
		if err != nil || !report.Mode().IsRegular() || child["state"] != "completed" {
			continue
		}
		if !explicit {
			done[core.Str(core.Obj(child["worker"])["kind"])] = true
		} else if child["run_id"] == id {
			done[id] = true
		}
	}
	return slices.DeleteFunc(required, func(id string) bool { return done[id] }), nil
}

func reviewedHead(dir string, trigger object) string {
	if head := core.Str(core.Obj(read(dir, "artifacts/rereview.json")["finished"])["head"]); head != "" {
		return head
	}
	return core.Str(trigger["head"])
}

var fullSHA = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

type Review struct{ Dir, Base string }

// ExactReviews returns the finished reviews of exactly head.
func ExactReviews(ledgers []string, cwd, head, base string) ([]Review, string) {
	var found []Review
	var miss, fork string
	if base != "" {
		fork = value(cwd, "merge-base", base, head)
	}
	for _, ledger := range ledgers {
		entries, _ := os.ReadDir(ledger)
		for _, entry := range entries {
			name := entry.Name()
			dir := filepath.Join(ledger, name)
			spec := read(dir, "run.json")
			trigger := core.Obj(spec["trigger"])
			if spec["mode"] != "coordination" || trigger["type"] != "local.review" {
				continue
			}
			from := core.Str(trigger["base_sha"])
			if head == "" || reviewedHead(dir, trigger) != head || base != "" && ancestor(cwd, head, base) || fork != "" && (from == "" || !ancestor(cwd, from, fork)) {
				continue
			}
			status := read(dir, "status.json")
			missing, e := missingReports(trigger, status)
			switch {
			case e != nil:
				miss = name + ": " + e.Error()
			case len(missing) > 0:
				miss = name + " still needs completion and report.md from " + strings.Join(missing, ", ")
			case status["state"] != "completed":
				miss = name + " has all reports. Run review finish."
			case from == "":
				miss = name + " has no base_sha"
			case !fullSHA.MatchString(from) || value(cwd, "rev-parse", "--verify", "--quiet", from+"^{commit}") != from:
				miss = fmt.Sprintf("%s: base_sha %s must be a full lowercase commit SHA", name, from)
			case shortTeam(cwd, trigger, cmp.Or(base, from), head):
				miss = name + " has too few reviewers for this change. Run review start --full."
			default:
				found = append(found, Review{dir, from})
			}
		}
	}
	if len(found) > 0 {
		miss = ""
	}
	return found, miss
}

// reviewRun contains a coordination run and the trigger that identifies its diff.
type reviewRun struct {
	dir           string
	spec, trigger object
}

func load(dir string) reviewRun {
	spec := read(dir, "run.json")
	return reviewRun{dir, spec, core.Obj(spec["trigger"])}
}

func branchReviews(ledger, branch string) []reviewRun {
	return slices.DeleteFunc(repositoryReviews(ledger), func(r reviewRun) bool { return r.trigger["branch"] != branch })
}

func repositoryReviews(ledger string) []reviewRun {
	entries, _ := os.ReadDir(ledger)
	var out []reviewRun
	for _, entry := range entries {
		r := load(filepath.Join(ledger, entry.Name()))
		if r.spec["mode"] == "coordination" && r.trigger["type"] == "local.review" && core.Str(r.trigger["head"]) != "" && read(r.dir, "status.json")["state"] != "cancelled" {
			out = append(out, r)
		}
	}
	return out
}

func (r reviewRun) merged(cwd, reviewed, base string) bool {
	if reviewed == core.Str(r.trigger["base_sha"]) {
		reviewed = core.Str(r.trigger["head"])
	}
	return base != "" && ancestor(cwd, reviewed, base)
}

func EarlierReview(ledger, cwd, branch, head, base string) (dir, reviewed string) {
	var newest string
	for _, r := range branchReviews(ledger, branch) {
		prev := reviewedHead(r.dir, r.trigger)
		if prev != head && ancestor(cwd, core.Str(r.trigger["head"]), head) && !r.merged(cwd, prev, base) && core.Str(r.spec["created_at"]) >= newest {
			newest = core.Str(r.spec["created_at"])
			dir, reviewed = r.dir, prev
		}
	}
	return
}

// Finished returns the reviews that approve exactly head, or an error that says
// what is missing. A change to documents only needs none.
func Finished(ledger, cwd, branch, head, fork, base string) ([]Review, error) {
	if DocumentsOnly(cwd, fork, head) {
		return nil, nil
	}
	found, miss := ExactReviews([]string{ledger}, cwd, head, base)
	if len(found) > 0 {
		slices.Reverse(found)
		return found, nil
	}
	message := fmt.Sprintf("Review incomplete for %s at %s. ", branch, core.Clip(head, 12))
	if miss != "" {
		message += strings.TrimSuffix(miss, ".") + ". "
		if strings.Contains(miss, "Run review") {
			return nil, errors.New(strings.TrimSpace(message))
		}
	} else if dir, reviewed := EarlierReview(ledger, cwd, branch, head, base); dir != "" {
		return nil, fmt.Errorf("%s%s reviewed through %s. Run review rereview %s, then finish after all reports arrive.", message, filepath.Base(dir), core.Clip(reviewed, 12), dir)
	}
	return nil, errors.New(message + "Run review start.")
}

// BeforePR returns an error unless the commit that a new PR would offer has a
// finished review. An empty target means the branch that gh would choose.
func BeforePR(dir, target string) error {
	branch, head := value(dir, "branch", "--show-current"), value(dir, "rev-parse", "HEAD")
	base := cmp.Or(baseRef(dir, ""), "origin/main")
	if target = cmp.Or(target, value(dir, "config", "--get", "branch."+branch+".gh-merge-base")); target != "" {
		base = "origin/" + target
	}
	if value(dir, "rev-parse", "--verify", "--quiet", base+"^{commit}") == "" {
		return fmt.Errorf("Cannot verify the review because %s is missing. Fetch it first.", base)
	}
	if _, err := Finished(Ledger(Repository(dir, "origin", branch)), dir, branch, head, base, base); err != nil {
		if target != "" {
			return fmt.Errorf("%w Start it with --base %s.", err, base)
		}
		return err
	}
	// Ask the remote, because its branch can have commits that were never fetched.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "ls-remote", "origin", "refs/heads/"+branch)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return errors.New("Cannot read the pushed branch from origin. Check the connection and retry.")
	}
	if pushed, _, _ := strings.Cut(string(out), "\t"); pushed != "" && !ancestor(dir, pushed, head) {
		return fmt.Errorf("origin/%s has commits that are missing here. Bring them in and review the result.", branch)
	}
	return nil
}
