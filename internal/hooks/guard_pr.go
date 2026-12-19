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
func guardPR(event object, reviewed func(dir, base string) error) int {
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
		pr := prOptions(g.args)
		if pr.inert {
			continue
		}
		origin, all := remotes(dir)
		known := pr.repo != "" && !strings.ContainsAny(pr.repo, "$`")
		if known && !slices.Contains(all, repository(pr.repo)) {
			continue
		}
		toOrigin := known && repository(pr.repo) == origin || pr.repo == "" && !slices.ContainsFunc(all, func(name string) bool { return name != origin })
		reason := ""
		switch {
		case g.dir == "":
			reason = "Cannot tell which worktree the PR is for. Run gh pr create from that worktree."
		case moved:
			reason = "The commit for the PR changes in the same command. Run gh pr create on its own after the review."
		case origin == "":
			reason = "Cannot tell which repository to check, because origin is missing or fetches from one repository and pushes to another."
		case !toOrigin:
			reason = "The review is checked against origin, but the PR can go to another repository. Run gh pr create -R " + origin + "."
		case pr.head:
			reason = "With --head, the PR can offer a branch other than the one checked out. Switch to the branch and run gh pr create without --head."
		default:
			if err := reviewed(dir, pr.base); err != nil {
				reason = err.Error()
			}
		}
		if reason != "" {
			return stop("unreviewed-pr", prCreate, reason+" To check, review and open the PR in one step, use rkit pr ship --publish.")
		}
	}
	return 0
}

type prTarget struct {
	repo, base  string
	head, inert bool // whether it names a head branch, and whether it creates nothing
}

func prOptions(args []string) prTarget {
	var pr prTarget
	for i := 0; i < len(args); i++ {
		flag, value, joined := strings.Cut(args[i], "=")
		if !strings.HasPrefix(flag, "--") {
			flag = args[i]
			// Short flags without a value can share a word with the next flag.
			for len(flag) > 2 && strings.ContainsRune("defw", rune(flag[1])) {
				flag = "-" + flag[2:]
			}
			value, joined = "", false
			if len(flag) > 2 {
				flag, value, joined = flag[:2], strings.TrimPrefix(flag[2:], "="), true
			}
		}
		switch flag {
		case "--help", "-h", "--dry-run":
			on, err := strconv.ParseBool(value)
			pr.inert = !joined || err == nil && on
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
			pr.head = true
		case "--repo", "-R":
			pr.repo = value
		case "--base", "-B":
			pr.base = value
		}
	}
	return pr
}

// remotes returns the repository of origin and those of all remotes. Origin is
// empty if it fetches from one repository and pushes to another.
func remotes(dir string) (origin string, all []string) {
	split := false
	for _, line := range strings.Split(core.Git(dir, "remote", "-v"), "\n") {
		words := strings.Fields(line)
		if len(words) < 2 {
			continue
		}
		name := repository(words[1])
		if words[0] == "origin" {
			split = split || origin != "" && origin != name
			origin = name
		}
		all = append(all, name)
	}
	if split {
		origin = ""
	}
	return origin, all
}

func repository(url string) string {
	url = strings.TrimSuffix(strings.TrimRight(strings.ToLower(url), "/"), ".git")
	url = strings.ReplaceAll(url, ":", "/")
	return path.Join(path.Base(path.Dir(url)), path.Base(url))
}
