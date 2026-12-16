package pr

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/review"
	"rkit/internal/run"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type shipment struct {
	landing
	repo, base, verification, approval string
	checks                             []run.DeliveryCheck
	human                              bool
	workflow                           string
}

func ship(a args.Args) error {
	timeout, err := checkShipArgs(a)
	if err != nil {
		return err
	}
	l, err := preflight(".", false)
	if err != nil {
		return err
	}
	if core.RealPath(".") != l.cwd {
		return errors.New("Run pr ship at the repository root")
	}
	lock, err := lockWorktree(l.cwd)
	if err != nil {
		return err
	}
	defer lock.Close()
	s := shipment{landing: l, workflow: a.Get("--ci-workflow"), repo: review.Repository(l.cwd, "origin", l.branch)}
	if err := s.findBase(a.Has("--publish")); err != nil {
		return err
	}
	risk, err := s.checkAndReview(a)
	if err != nil {
		return err
	}
	if !a.Has("--publish") {
		core.PrintJSON(object{"head": s.head, "review": s.approval, "checks": s.checks, "verification": s.verification, "human_review": risk, "published": false}, true)
		return nil
	}
	p, err := s.publish(a)
	if err != nil {
		return err
	}
	fmt.Println(p.url)
	if !a.Has("--merge") {
		return nil
	}
	return s.merge(p, time.Now().Add(timeout), a.Has("--allow-no-ci"))
}

func checkShipArgs(a args.Args) (time.Duration, error) {
	if len(a.Pos) > 0 || a.Has("--merge") && !a.Has("--publish") || !a.Has("--merge") && (a.Has("--allow-no-ci") || a.Has("--timeout") || a.Has("--ci-workflow")) || !a.Has("--publish") && (a.Has("--title") || a.Has("--body-file")) {
		return 0, errors.New("Use pr ship [--publish [--merge [--allow-no-ci]]]. See --help")
	}
	if os.Getenv("RKIT_ROLE") != "" || os.Getenv("RKIT_RUN_DIR") != "" {
		return 0, errors.New("Only the coordinator can ship")
	}
	seconds, err := strconv.Atoi(a.Default("--timeout", "600"))
	if err != nil || seconds < 1 || seconds > 86400 {
		return 0, errors.New("Use --timeout 1..86400 seconds")
	}
	if a.Has("--ci-workflow") && (strings.TrimSpace(a.Get("--ci-workflow")) == "" || a.Has("--allow-no-ci")) {
		return 0, errors.New("Specify a non-empty --ci-workflow without --allow-no-ci")
	}
	return time.Duration(seconds) * time.Second, nil
}

func (s *shipment) findBase(fetch bool) error {
	if err := s.origin(); err != nil {
		return err
	}
	if fetch {
		if err := s.fetchMain(); err != nil {
			return err
		}
	}
	var err error
	s.base, err = gitText(s.cwd, "rev-parse", "--verify", "refs/remotes/origin/main")
	if err != nil || s.base == s.head || core.Git(s.cwd, "merge-base", s.base, s.head) != s.base {
		return errors.New("Update the feature branch with origin/main first")
	}
	if ref := core.Git(s.cwd, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); ref != "" && ref != "refs/remotes/origin/main" {
		return errors.New("pr ship requires main as the default branch")
	}
	return nil
}

func (s *shipment) checkAndReview(a args.Args) (object, error) {
	risk, err := review.Assess(s.cwd, s.base, s.head)
	if err != nil {
		return nil, err
	}
	s.human = risk["required"] == true && risk["enforced"] == true
	s.checks, err = run.DeliveryChecks(s.cwd, a.Values["--check"])
	if err != nil {
		return nil, err
	}
	s.verification, err = run.VerifyShip(s.head, s.checks)
	if err != nil {
		return nil, err
	}
	if err := s.current(); err != nil {
		return nil, err
	}
	s.approval, err = review.ForShip(s.cwd, s.branch, s.base, s.head, s.repo, a.Get("--context"), risk)
	if err != nil {
		return nil, err
	}
	return risk, s.current()
}

// Git checks out a branch in one worktree at a time, so this also keeps two
// runs from reviewing or publishing the same branch.
func lockWorktree(cwd string) (*os.File, error) {
	dir, err := gitText(cwd, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	lock, err := core.Lock(filepath.Join(dir, "rkit-ship.lock"), false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, fmt.Errorf("Another pr ship is running in %s. Wait for it to finish", cwd)
	}
	return lock, err
}

// Worktrees share origin/main, and Git refuses two updates of it at a time.
func (s shipment) fetchMain() error {
	lock, err := core.Lock(filepath.Join(s.common, "rkit-fetch.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	_, err = gitText(s.cwd, "fetch", "--no-tags", "origin", "refs/heads/main:refs/remotes/origin/main")
	return err
}

func (s shipment) origin() error {
	for _, mode := range [][]string{{"--all"}, {"--push", "--all"}} {
		url, err := gitText(s.cwd, append([]string{"remote", "get-url"}, append(mode, "origin")...)...)
		m := githubRemote.FindStringSubmatch(url)
		if err != nil || m == nil || strings.ContainsAny(url, "\r\n") || !strings.EqualFold(m[1]+"/"+m[2], s.repo) {
			return errors.New("Use one matching GitHub origin for fetch and push")
		}
	}
	return nil
}

func (s shipment) current() error {
	now, err := preflight(s.cwd, false)
	if err != nil {
		return err
	}
	if now.head != s.head || now.branch != s.branch || core.Git(s.cwd, "rev-parse", "refs/remotes/origin/main") != s.base {
		return errors.New("Branch or base changed. Rerun pr ship")
	}
	if err = s.origin(); err != nil {
		return err
	}
	if err = run.CheckShip(s.verification); err != nil {
		return err
	}
	if s.approval != "" {
		return review.CheckShip(s.approval, s.cwd, s.branch, s.head)
	}
	return nil
}

func shipGH(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_HOST=github.com")
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("gh pr %s: %s", args[1], core.Sanitize(string(e.Stderr), 400))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (s shipment) pushBranch() error {
	_, err := gitText(s.cwd, "push", "--no-follow-tags", "--recurse-submodules=no", "origin", s.head+":refs/heads/"+s.branch)
	return err
}

func (s shipment) publish(a args.Args) (pull, error) {
	title := a.Default("--title", core.Git(s.cwd, "log", "-1", "--format=%s", s.head))
	body := "Local checks and independent review passed for " + s.head + "."
	if a.Has("--body-file") {
		data, err := os.ReadFile(a.Get("--body-file"))
		if err != nil {
			return pull{}, err
		}
		body = string(data)
	}
	if strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" {
		return pull{}, errors.New("Missing PR title or body")
	}
	raw, err := shipGH("pr", "list", "--repo", s.repo, "--head", s.branch, "--state", "open", "--json", "url,isCrossRepository,baseRefName,headRefName")
	if err != nil {
		return pull{}, err
	}
	var rows []object
	if json.Unmarshal([]byte(raw), &rows) != nil || rows == nil || len(rows) > 1 {
		return pull{}, errors.New("Cannot identify a unique PR")
	}
	var url string
	if len(rows) == 1 {
		row := rows[0]
		if row["isCrossRepository"] != false || row["headRefName"] != s.branch || row["baseRefName"] != "main" {
			return pull{}, errors.New("Existing PR does not match this branch and base")
		}
		url = core.Str(row["url"])
	}
	if err = s.current(); err != nil {
		return pull{}, err
	}
	if err = s.pushBranch(); err != nil {
		return pull{}, err
	}
	if len(rows) == 0 {
		url, err = shipGH("pr", "create", "--repo", s.repo, "--base", "main", "--head", s.branch, "--title", title, "--body", body)
		if err != nil {
			return pull{}, err
		}
	}
	p, err := parseURL(url)
	if err != nil || !strings.EqualFold(p.owner+"/"+p.repo, s.repo) {
		return pull{}, errors.New("Unexpected PR URL")
	}
	return p, nil
}

// GitHub may omit the aggregate decision when the branch does not require
// approvals. Comments do not supersede a requested change or approval.
func (s shipment) reviewDecisions(pr object) error {
	reviews := core.Array(pr["reviews"])
	if reviews == nil || pr["complete_reviews"] != true {
		return errors.New("Review history is incomplete")
	}
	latest := map[string]object{}
	for _, raw := range reviews {
		row := core.Obj(raw)
		switch row["state"] {
		case "COMMENTED", "PENDING", "DISMISSED":
			continue
		case "APPROVED", "CHANGES_REQUESTED":
		default:
			return errors.New("Unknown GitHub review state")
		}
		who := strings.ToLower(core.Str(core.At(row, "author", "login")))
		if who == "" || core.Str(core.At(row, "commit", "oid")) == "" {
			return errors.New("Missing review author or commit")
		}
		latest[who] = row
	}
	approved := false
	for who, row := range latest {
		if row["state"] == "CHANGES_REQUESTED" {
			return fmt.Errorf("Resolve changes requested by %s", who)
		}
		if core.At(row, "author", "__typename") == "User" && !strings.HasSuffix(who, "[bot]") && core.At(row, "commit", "oid") == s.head && !strings.EqualFold(who, core.Str(pr["author"])) {
			approved = true
		}
	}
	if s.human && !approved {
		return errors.New("Project policy requires human approval on this commit")
	}
	return nil
}

func (s shipment) ready(pr object, checks []object, allowEmpty bool) (bool, error) {
	if pr["state"] != "OPEN" || pr["head"] != s.head || pr["base"] != s.base || pr["head_name"] != s.branch || pr["base_name"] != "main" || pr["draft"] != false {
		return false, errors.New("PR is a draft, closed, or no longer matches the reviewed branch and base")
	}
	if pr["mergeable"] == "CONFLICTING" || pr["review_decision"] == "CHANGES_REQUESTED" {
		return false, errors.New("Resolve conflicts or requested changes before retrying")
	}
	threads, ok := pr["threads"].([]object)
	if !ok {
		return false, errors.New("Missing review threads")
	}
	for _, t := range threads {
		if t["is_resolved"] != true {
			return false, errors.New("Resolve outstanding PR threads before retrying")
		}
	}
	if err := s.reviewDecisions(pr); err != nil {
		return false, err
	}
	pending, ci := false, false
	for _, c := range checks {
		switch c["bucket"] {
		case "pass":
			ci = ci || !reviewBot(c) && strings.EqualFold(core.Str(c["workflow"]), cmp.Or(s.workflow, "ci"))
		case "pending":
			pending = true
		default:
			return false, fmt.Errorf("Check %s did not pass: %v", c["name"], c["state"])
		}
	}
	return (ci || allowEmpty) && !pending && pr["can_probe"] == true, nil
}

func (s shipment) merge(p pull, until time.Time, allowEmpty bool) error {
	consecutive, failures := 0, 0
	for time.Now().Before(until) {
		pr, err := p.reviews()
		var checks []object
		if err == nil {
			checks, err = p.checks(s.head)
		}
		if err != nil {
			consecutive = 0
			failures++
			if failures >= 3 {
				return err
			}
			fmt.Fprintln(os.Stderr, "Retrying GitHub status read:", err)
		} else {
			failures = 0
			ready, err := s.ready(pr, checks, allowEmpty)
			if err != nil {
				return err
			}
			if ready {
				consecutive++
			} else {
				consecutive = 0
			}
			if consecutive >= 2 && time.Now().Before(until) {
				if merged, err := s.mergeNow(p); merged || err != nil {
					return err
				}
			}
		}
		time.Sleep(min(10*time.Second, time.Until(until)))
	}
	return fmt.Errorf("Timed out waiting for checks and approvals on %s. Rerun pr ship to resume", p.url)
}

// Merge one PR at a time. Another merge moves main, and this commit was only
// checked and reviewed against the previous one. While another merge runs,
// return false so that the caller reads approvals and checks again.
func (s shipment) mergeNow(p pull) (bool, error) {
	lock, err := core.Lock(filepath.Join(s.common, "rkit-merge.lock"), false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err = s.fetchMain(); err != nil {
		return false, err
	}
	if err = s.current(); err != nil {
		return false, err
	}
	if _, err = shipGH("pr", "merge", p.number, "--repo", s.repo, "--merge", "--match-head-commit", s.head); err != nil {
		return false, err
	}
	final, err := p.reviews()
	if err != nil {
		return false, err
	}
	if final["state"] != "MERGED" || final["head"] != s.head || final["base_name"] != "main" {
		return false, errors.New("Merge not confirmed. Inspect " + p.url)
	}
	fmt.Println("Merged", s.head)
	return true, nil
}
