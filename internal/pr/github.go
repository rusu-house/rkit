package pr

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"rkit/internal/core"
)

var pullURL = regexp.MustCompile("^https://github\\.com/([^\\s/]+)/([^\\s/]+)/pull/([0-9]+)/?$")
var shaPattern = regexp.MustCompile("^[a-fA-F0-9]{40}$")

type pull struct{ url, owner, repo, number string }

func parseURL(url string) (pull, error) {
	parts := pullURL.FindStringSubmatch(strings.TrimSpace(url))
	if parts != nil {
		number, err := strconv.ParseUint(parts[3], 10, 64)
		if err == nil {
			return pull{url, parts[1], parts[2], strconv.FormatUint(number, 10)}, nil
		}
	}
	return pull{}, fmt.Errorf("Invalid GitHub PR URL: %s", url)
}

func (p pull) query(query, cursor string, fields ...string) (object, error) {
	args := []string{"api", "graphql", "-f", "query=" + query, "--hostname", "github.com", "-f", "owner=" + p.owner, "-f", "name=" + p.repo}
	args = append(args, fields...)
	if cursor != "" {
		args = append(args, "-f", "cursor="+cursor)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "gh", args...)
	command.WaitDelay = time.Second
	output, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, fmt.Errorf("gh api graphql could not run: %w", err)
		}
		reason := core.Clip(string(exit.Stderr), 300)
		if query == checkQuery {
			return nil, fmt.Errorf("commit checks unavailable: %s", reason)
		}
		return nil, fmt.Errorf("gh api graphql failed (exit %d): %s", exit.ExitCode(), reason)
	}
	v, err := core.DecodeJSON(output)
	if err != nil {
		return nil, fmt.Errorf("unexpected GraphQL response: %w", err)
	}
	if core.Obj(v)["errors"] != nil {
		if query == checkQuery {
			return nil, errors.New("could not verify commit for CI checks")
		}
		return nil, errors.New("incomplete review data")
	}
	return core.Obj(core.Obj(v)["data"]), nil
}

func (p pull) reviews() (object, error) {
	var pr object
	var viewer, cursor string
	seen := map[string]bool{}
	threads := []object{}
	for {
		data, err := p.query(prQuery, cursor, "-F", "number="+p.number)
		if err != nil {
			return nil, err
		}
		viewer = core.Str(core.At(data, "viewer", "login"))
		next := core.Obj(core.At(data, "repository", "pullRequest"))
		if pr != nil && (!reflect.DeepEqual(pr["headRefOid"], next["headRefOid"]) || !reflect.DeepEqual(pr["baseRefOid"], next["baseRefOid"])) {
			return nil, errors.New("PR head changed. Reload review threads.")
		}
		pr = next
		page := core.Obj(pr["reviewThreads"])
		nodes := core.Array(page["nodes"])
		more, ok := core.At(page, "pageInfo", "hasNextPage").(bool)
		missing := errors.New("unexpected GraphQL response: missing viewer or reviewThreads")
		if viewer == "" || core.Str(pr["headRefOid"]) == "" || !slices.Contains([]string{"OPEN", "CLOSED", "MERGED"}, core.Str(pr["state"])) || nodes == nil || !ok {
			return nil, missing
		}
		for _, node := range nodes {
			row := core.Obj(node)
			if _, ok := row["isResolved"].(bool); !ok || core.Str(row["id"]) == "" {
				return nil, missing
			}
			threads = append(threads, thread(row, viewer))
		}
		if !more {
			break
		}
		cursor = core.Str(core.At(page, "pageInfo", "endCursor"))
		if cursor == "" || seen[cursor] || len(seen) >= 39 {
			return nil, errors.New("incomplete review pagination")
		}
		seen[cursor] = true
	}
	requests := core.At(pr, "reviewRequests", "totalCount")
	reviews := core.Array(core.At(pr, "reviews", "nodes"))
	decision, hasDecision := pr["reviewDecision"]
	canProbe := pr["isCrossRepository"] == false && pr["mergeable"] == "MERGEABLE" && pr["mergeStateStatus"] == "CLEAN" && reviews != nil && core.Int(requests, -1) == 0 && hasDecision && (decision == nil || decision == "APPROVED")
	return object{
		"complete_reviews": core.At(pr, "reviews", "pageInfo", "hasPreviousPage") == false,
		"head_name":        pr["headRefName"], "base_name": pr["baseRefName"], "draft": pr["isDraft"],
		"viewer": viewer, "state": pr["state"], "head": pr["headRefOid"], "mergeable": pr["mergeable"],
		"author": core.At(pr, "author", "login"), "reviews": reviews, "threads": threads, "base": pr["baseRefOid"],
		"merge_state": pr["mergeStateStatus"], "review_decision": decision, "review_requests": requests, "can_probe": canProbe,
	}, nil
}

type checkKey [5]string
type job struct {
	started        string
	dated, undated object
}

func worst(a, b object) object {
	priority := func(v object) int {
		switch v["bucket"] {
		case "fail", "cancel":
			return 4
		case "pending":
			return 3
		case "skipping":
			return 2
		case "pass":
			return 1
		}
		return 0
	}
	if priority(a) >= priority(b) {
		return a
	}
	return b
}
func (j *job) add(started string, check object) {
	// Undated reruns remain pending even if the most recent dated job passed.
	switch {
	case started == "":
		j.undated = worst(j.undated, check)
	case started > j.started:
		j.started = started
		j.dated = check
	case started == j.started:
		j.dated = worst(j.dated, check)
	}
}
func classify(state any) string {
	switch state {
	case "SUCCESS":
		return "pass"
	case "SKIPPED", "NEUTRAL":
		return "skipping"
	case "ERROR", "FAILURE", "TIMED_OUT", "ACTION_REQUIRED":
		return "fail"
	case "CANCELLED":
		return "cancel"
	default:
		return "pending"
	}
}
func recordCheck(jobs map[checkKey]*job, node object) error {
	kind := core.Str(node["__typename"])
	run := core.Obj(core.At(node, "checkSuite", "workflowRun"))
	workflow := core.Str(core.At(run, "workflow", "name"))
	var name, state, link, started any
	switch kind {
	case "StatusContext":
		name, state, link, started = node["context"], node["state"], node["targetUrl"], node["createdAt"]
	case "CheckRun":
		name, state, link, started = node["name"], node["status"], node["detailsUrl"], node["startedAt"]
		if state == "COMPLETED" {
			state = node["conclusion"]
		}
	default:
		return errors.New("unknown check context type")
	}
	key := checkKey{kind, core.Str(name), workflow, core.Str(run["event"]), core.Str(core.At(node, "checkSuite", "app", "id"))}
	if jobs[key] == nil {
		jobs[key] = &job{}
	}
	jobs[key].add(core.Str(started), object{"name": name, "state": state, "link": link, "workflow": workflow, "bucket": classify(state)})
	return nil
}
func (p pull) checks(head string) ([]object, error) {
	seen := map[string]bool{}
	jobs := map[checkKey]*job{}
	cursor := ""
	for {
		data, err := p.query(checkQuery, cursor, "-f", "sha="+head)
		if err != nil {
			return nil, err
		}
		commit := core.Obj(core.At(data, "repository", "object"))
		if head == "" || commit["oid"] != head {
			return nil, errors.New("could not verify commit for CI checks")
		}
		if rollup, present := commit["statusCheckRollup"]; present && rollup == nil && cursor == "" {
			break
		}
		page := core.Obj(core.At(commit, "statusCheckRollup", "contexts"))
		nodes := core.Array(page["nodes"])
		if nodes == nil {
			return nil, errors.New("missing check contexts")
		}
		for _, node := range nodes {
			if err := recordCheck(jobs, core.Obj(node)); err != nil {
				return nil, err
			}
		}
		more, ok := core.At(page, "pageInfo", "hasNextPage").(bool)
		if !ok {
			return nil, errors.New("missing check pagination")
		}
		if !more {
			break
		}
		cursor = core.Str(core.At(page, "pageInfo", "endCursor"))
		if cursor == "" || seen[cursor] {
			return nil, errors.New("invalid check pagination cursor")
		}
		seen[cursor] = true
	}
	keys := make([]checkKey, 0, len(jobs))
	for k := range jobs {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b checkKey) int { return slices.Compare(a[:], b[:]) })
	out := make([]object, 0, len(jobs))
	for _, k := range keys {
		j := jobs[k]
		out = append(out, worst(j.dated, j.undated))
	}
	return out, nil
}

func (p pull) manualTree(pr object) string {
	base, head := core.Str(pr["base"]), core.Str(pr["head"])
	if !shaPattern.MatchString(base) || !shaPattern.MatchString(head) {
		return ""
	}
	data, err := p.query(manualQuery, "", "-f", "policy="+base+":.github/pr-watch.json", "-f", "base="+base+":.github/workflows", "-f", "head="+head+":.github/workflows")
	repo := core.Obj(data["repository"])
	if err != nil || core.At(repo, "defaultBranchRef", "target", "oid") != base || core.At(repo, "policy", "isTruncated") != false {
		return ""
	}
	policy, err := core.DecodeJSON([]byte(core.Str(core.At(repo, "policy", "text"))))
	tree := core.Str(core.Obj(policy)["manual_pr_workflows_tree"])
	if err != nil || len(core.Obj(policy)) != 1 || !shaPattern.MatchString(tree) || core.At(repo, "base", "oid") != tree || core.At(repo, "head", "oid") != tree {
		return ""
	}
	return tree
}
