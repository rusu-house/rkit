package hooks

import (
	"cmp"
	"os"
	"path"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strconv"
	"strings"
)

const prCreate = "gh pr create"

var newCommits = strings.Fields("commit merge rebase cherry-pick revert am pull reset")

// guardPR requires a finished review of the commit that a new PR would offer,
// in repositories that set rkit.review.
func guardPR(event object, reviewed func(dir string) error) int {
	command := withoutInertDocuments(shell.WithoutProse(core.Str(core.Obj(event["tool_input"])["command"])))
	if !strings.Contains(command, "gh") {
		return 0
	}
	cwd := core.Str(event["cwd"])
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	calls := gitScript(command, cwd)
	moved := false
	for _, g := range calls {
		moved = moved || slices.Contains(newCommits, g.name) || g.movesTo() != ""
		if g.name != prCreate {
			continue
		}
		dir := cmp.Or(g.dir, cwd)
		if core.Git(dir, "config", "--bool", "--get", "rkit.review") != "true" {
			continue
		}
		head, repo, inert := prOptions(g.args)
		if inert || repo != "" && !strings.ContainsAny(repo, "$`") && !hasRemote(dir, repo) {
			continue
		}
		reason := ""
		switch {
		case g.dir == "":
			reason = "Cannot tell which worktree the PR is for. Run gh pr create from that worktree."
		case moved:
			reason = "The commit for the PR changes in the same command. Run gh pr create on its own after the review."
		case head:
			reason = "With --head, the PR can offer a branch other than the one checked out. Switch to the branch and run gh pr create without --head."
		default:
			if err := reviewed(dir); err != nil {
				reason = err.Error()
			}
		}
		if reason != "" {
			return stop("unreviewed-pr", prCreate, reason+" To check, review and open the PR in one step, use rkit pr ship --publish.")
		}
	}
	return 0
}

// prOptions reports whether the PR names a head branch, and its repository.
// Nothing is created if inert.
func prOptions(args []string) (head bool, repo string, inert bool) {
	for i := 0; i < len(args); i++ {
		flag, value, joined := strings.Cut(args[i], "=")
		if !strings.HasPrefix(flag, "--") && len(flag) > 2 {
			flag, value, joined = args[i][:2], strings.TrimPrefix(args[i][2:], "="), true
		}
		switch flag {
		case "--help", "-h", "--dry-run":
			on, err := strconv.ParseBool(value)
			inert = !joined || err == nil && on
			continue
		case "--head", "-H", "--repo", "-R", "--title", "-t", "--body", "-b", "--body-file", "-F", "--base", "-B":
		default:
			continue
		}
		if !joined && i+1 < len(args) {
			i++
			value = args[i]
		}
		switch flag {
		case "--head", "-H":
			head = true
		case "--repo", "-R":
			repo = value
		}
	}
	return head, repo, inert
}

func hasRemote(dir, repo string) bool {
	repo = strings.ToLower(strings.TrimSuffix(strings.TrimRight(repo, "/"), ".git"))
	name := path.Join(path.Base(path.Dir(repo)), path.Base(repo))
	for _, word := range strings.Fields(strings.ToLower(core.Git(dir, "remote", "-v"))) {
		word = strings.TrimSuffix(word, ".git")
		if strings.HasSuffix(word, "/"+name) || strings.HasSuffix(word, ":"+name) {
			return true
		}
	}
	return false
}
