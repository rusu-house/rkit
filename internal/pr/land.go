package pr

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"rkit/internal/core"
	"rkit/internal/review"
	"rkit/internal/run"
)

func landCLI(argv []string) (int, error) {
	a, err := Land.Parse(argv)
	if err != nil {
		return 2, err
	}
	if len(a.Pos) != 1 {
		return 2, errors.New("Specify one worktree")
	}
	l, err := preflight(a.Pos[0], a.Has("--dry-run"))
	if err == nil {
		err = l.run(a.Values["--check"])
	}
	if err != nil {
		return 1, fmt.Errorf("land: %w", err)
	}
	return 0, nil
}

type landing struct {
	cwd, branch, head string
	ledger, common    string
	dry               bool
}

func preflight(path string, dry bool) (landing, error) {
	l := landing{dry: dry}
	if _, err := os.Stat(path); err != nil {
		return l, fmt.Errorf("Worktree %s not found. Specify the feature worktree.", path)
	}
	cwd, err := gitText(path, "rev-parse", "--show-toplevel")
	if err != nil || cwd == "" {
		return l, fmt.Errorf("%s is not a Git worktree: %v", path, err)
	}
	l.cwd = cwd
	l.branch, _ = gitText(cwd, "branch", "--show-current")
	switch l.branch {
	case "":
		return l, errors.New("Detached HEAD. Specify a worktree on a feature branch.")
	case "main", "master":
		return l, errors.New("Cannot land from main. Specify the feature worktree.")
	}
	status, err := landGit(cwd, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return l, err
	}
	// Agents leave the verify skill untracked for the user to review.
	if slices.ContainsFunc(strings.Split(status, "\n"), func(line string) bool {
		return line != "" && !strings.HasPrefix(line, "?? .claude/skills/verify/")
	}) {
		return l, errors.New("Commit worktree changes before landing")
	}
	l.head, err = landGit(cwd, "rev-parse", "HEAD")
	if err != nil {
		return l, err
	}
	l.ledger = review.Ledger(review.Repository(cwd, "origin", l.branch))
	if l.ledger == "" {
		return l, errors.New("Cannot identify the origin repository")
	}
	l.common, err = landGit(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return l, err
}

func (l landing) run(flags []string) error {
	lock, err := core.Lock(filepath.Join(l.common, "rkit-land.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	const attempts = 3
	for n := 1; n <= attempts; n++ {
		moved, err := l.attempt(n, flags)
		if err != nil || !moved {
			return err
		}
	}
	return fmt.Errorf("main advanced during all %d push attempts. Retry later.", attempts)
}

// Required checks come from the default branch, and delivery goes to main.
func mainIsDefault(cwd string) error {
	if ref := core.Git(cwd, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); ref != "" && ref != "refs/remotes/origin/main" {
		return errors.New("Delivery requires main as the default branch. If it was renamed, run git remote set-head origin --auto")
	}
	return nil
}

func (l landing) reviews(base string) ([]review.Review, error) {
	if review.DocumentsOnly(l.cwd, base, l.head) {
		return nil, nil
	}
	found, miss := review.ExactReviews([]string{l.ledger}, l.cwd, l.head, "origin/main")
	if len(found) > 0 {
		slices.Reverse(found)
		return found, nil
	}
	message := fmt.Sprintf("Review incomplete for %s at %s. ", l.branch, core.Clip(l.head, 12))
	if miss != "" {
		message += miss + ". "
	} else if dir, head := review.EarlierReview(l.ledger, l.cwd, l.branch, l.head, "origin/main"); dir != "" {
		return nil, fmt.Errorf("%s%s reviewed through %s. Run review rereview %s, then finish after all reports arrive.", message, filepath.Base(dir), core.Clip(head, 12), dir)
	}
	return nil, errors.New(message + "Run review start.")
}

func (l landing) attempt(n int, flags []string) (bool, error) {
	if _, err := landGit(l.cwd, "fetch", "--quiet", "origin", "main"); err != nil {
		return false, err
	}
	if err := mainIsDefault(l.cwd); err != nil {
		return false, err
	}
	base, err := landGit(l.cwd, "rev-parse", "origin/main")
	if err != nil {
		return false, err
	}
	if landCommand(l.cwd, "merge-base", "--is-ancestor", l.head, base).Run() == nil {
		return false, fmt.Errorf("Changes from %s are already on main", l.branch)
	}
	checks, err := run.DeliveryChecks(l.cwd, flags)
	if err != nil {
		return false, err
	}
	reviews, err := l.reviews(base)
	if err != nil {
		return false, err
	}
	w, err := l.checkout(n)
	if err != nil {
		return false, err
	}
	dirs := make([]string, len(reviews))
	for i, r := range reviews {
		dirs[i] = r.Dir
	}
	entry := object{
		"branch": l.branch, "original_head": l.head, "base": base, "attempt": n,
		"documents_only": reviews == nil, "human_review": nil, "review_candidates": dirs,
		"checks": checks, "check_log": filepath.Join(w.dir, "check.log"), "dry_run": l.dry,
	}
	sha, err := l.verify(w, base, reviews, checks, entry)
	var moved bool
	if err == nil && !l.dry {
		moved, err = pushMain(l.cwd, sha)
	}
	w.close()
	entry["at"] = core.Timestamp()
	switch {
	case err != nil:
		entry["state"], entry["error"] = "refused", err.Error()
	case moved:
		entry["state"] = "main-moved"
	case l.dry:
		entry["state"], entry["landed"] = "checked", sha
	default:
		entry["state"], entry["landed"] = "landed", sha
	}
	path := filepath.Join(w.dir, "land.json")
	if writeErr := core.AtomicJSON(path, entry); writeErr != nil {
		fmt.Fprintln(os.Stderr, "Cannot write landing record:", writeErr)
	}
	if err == nil && !moved {
		if l.dry {
			fmt.Printf("dry-run: checks and review passed. No push performed (%s)\n", sha)
		} else {
			fmt.Printf("Landed %s on main: %s (record: %s)\n", l.branch, sha, path)
		}
	}
	return moved, err
}

func (l landing) verify(w workspace, base string, reviews []review.Review, checks []run.DeliveryCheck, entry object) (string, error) {
	if _, err := landGit(w.tree, "rebase", "--quiet", base); err != nil {
		landCommand(w.tree, "rebase", "--abort").Run()
		return "", errors.New("Rebase conflict. Update the worker branch against main and run review start.")
	}
	sha, err := landGit(w.tree, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	// Each retry must use the policy from that attempt's destination commit.
	human, err := review.Assess(w.tree, base, sha)
	if err != nil {
		return "", err
	}
	entry["human_review"] = human
	if human["enforced"] == true && human["required"] == true {
		path := cmp.Or(core.Str(human["path"]), "Cannot verify a plain text change")
		return "", fmt.Errorf("Human review required (%s). Open a PR.", path)
	}
	if reviews == nil {
		if !review.DocumentsOnly(w.tree, base, sha) {
			return "", errors.New("Rebased diff no longer qualifies as docs only. Run review start.")
		}
	} else {
		chosen, err := l.match(w.tree, base, sha, reviews)
		if err != nil {
			return "", err
		}
		entry["review_run"], entry["reviewed_base"] = chosen.Dir, chosen.Base
	}
	unchanged, err := run.RequiredInputs(w.tree)
	if err != nil {
		return "", err
	}
	return sha, w.check(checks, unchanged)
}

func (l landing) match(tree, base, sha string, reviews []review.Review) (review.Review, error) {
	sent, err := reviewedDiff(tree, base, sha)
	if err != nil {
		return review.Review{}, err
	}
	for _, candidate := range reviews {
		diff, err := reviewedDiff(l.cwd, candidate.Base, l.head)
		if err != nil {
			return review.Review{}, err
		}
		if bytes.Equal(diff, sent) {
			return candidate, nil
		}
	}
	return review.Review{}, errors.New("Rebased diff differs from the reviewed changes. Update against main and restart review.")
}
