package review

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"slices"
	"strings"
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

// ExactReviews is used before landing. A push can also follow up on an earlier review.
func ExactReviews(ledgers []string, cwd, head, base string) ([]Review, string) {
	return reviews(ledgers, cwd, head, base, true)
}
func reviews(ledgers []string, cwd, head, base string, exact bool) ([]Review, string) {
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
			reviewed := core.Str(trigger["head"])
			if exact {
				reviewed = reviewedHead(dir, trigger)
				if reviewed != head {
					continue
				}
			}
			from := core.Str(trigger["base_sha"])
			if reviewed == "" || !ancestor(cwd, reviewed, head) || base != "" && ancestor(cwd, reviewed, base) || fork != "" && (from == "" || !ancestor(cwd, from, fork)) {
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
				if !exact {
					return found, ""
				}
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
