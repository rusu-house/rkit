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

const pullPattern = `https://github\.com/([^\s/]+)/([^\s/]+)/pull/([0-9]+)`

var (
	pullURL      = regexp.MustCompile("^" + pullPattern + "/?$")
	pullInOutput = regexp.MustCompile(pullPattern)
	shaPattern   = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
)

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

// Keep optional GitHub fields in their original form for JSON consumers.
// A missing isDraft or reviewDecision must never imply permission to merge.
type pullSnapshot struct {
	viewer, state, head                       string
	headName, baseName                        string
	base, author, mergeable                   any
	mergeState, decision, requests            any
	reviews                                   []any
	threads                                   []object
	completeReviews, readyForReview, canProbe bool
}

func snapshot(raw object, viewer string, threads []object) *pullSnapshot {
	decision, hasDecision := raw["reviewDecision"]
	pr := &pullSnapshot{
		viewer:          viewer,
		state:           core.Str(raw["state"]),
		head:            core.Str(raw["headRefOid"]),
		headName:        core.Str(raw["headRefName"]),
		baseName:        core.Str(raw["baseRefName"]),
		base:            raw["baseRefOid"],
		author:          core.At(raw, "author", "login"),
		mergeable:       raw["mergeable"],
		mergeState:      raw["mergeStateStatus"],
		decision:        decision,
		requests:        core.At(raw, "reviewRequests", "totalCount"),
		reviews:         core.Array(core.At(raw, "reviews", "nodes")),
		threads:         threads,
		completeReviews: core.At(raw, "reviews", "pageInfo", "hasPreviousPage") == false,
		readyForReview:  raw["isDraft"] == false,
	}
	pr.canProbe = raw["isCrossRepository"] == false && pr.mergeable == "MERGEABLE" && pr.mergeState == "CLEAN" &&
		pr.reviews != nil && core.Int(pr.requests, -1) == 0 && hasDecision && (decision == nil || decision == "APPROVED")
	return pr
}

type pageCursor struct {
	after string
	seen  map[string]bool
}

func (c *pageCursor) advance(page object) bool {
	next := core.Str(core.At(page, "pageInfo", "endCursor"))
	if next == "" || c.seen[next] {
		return false
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	c.after = next
	c.seen[next] = true
	return true
}

func (p pull) reviews() (*pullSnapshot, error) {
	const maxReviewPages = 40
	var first object
	var cursor pageCursor
	threads := []object{}
	missing := errors.New("unexpected GraphQL response: missing viewer or reviewThreads")
	for n := 1; ; n++ {
		data, err := p.query(prQuery, cursor.after, "-F", "number="+p.number)
		if err != nil {
			return nil, err
		}
		viewer := core.Str(core.At(data, "viewer", "login"))
		raw := core.Obj(core.At(data, "repository", "pullRequest"))
		if first == nil {
			first = raw
		} else if !reflect.DeepEqual(first["headRefOid"], raw["headRefOid"]) || !reflect.DeepEqual(first["baseRefOid"], raw["baseRefOid"]) {
			return nil, errors.New("PR head changed. Reload review threads.")
		}
		page := core.Obj(raw["reviewThreads"])
		nodes := core.Array(page["nodes"])
		more, ok := core.At(page, "pageInfo", "hasNextPage").(bool)
		if viewer == "" || core.Str(raw["headRefOid"]) == "" || !slices.Contains([]string{"OPEN", "CLOSED", "MERGED"}, core.Str(raw["state"])) || nodes == nil || !ok {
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
			return snapshot(raw, viewer, threads), nil
		}
		if n >= maxReviewPages || !cursor.advance(page) {
			return nil, errors.New("incomplete review pagination")
		}
	}
}

func (p pull) manualTree(base, head string) string {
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
