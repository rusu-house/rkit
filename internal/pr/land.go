package pr

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"rkit/internal/core"
	"rkit/internal/review"
)

const landUsage = "Usage: rkit land <worktree> [--dry-run]"

func landCLI(argv []string) (int, error) {
	if slices.Contains(argv, "-h") || slices.Contains(argv, "--help") {
		fmt.Print(Land.Help(argv))
		return 0, nil
	}
	var path string
	var supplied, dry bool
	for _, arg := range argv {
		switch {
		case arg == Land.Switches:
			dry = true
		case strings.HasPrefix(arg, "-"):
			return 2, fmt.Errorf("land: unknown option %s\n%s", arg, landUsage)
		case supplied:
			return 2, fmt.Errorf("land: expected one worktree\n%s", landUsage)
		default:
			path, supplied = arg, true
		}
	}
	if !supplied {
		return 2, fmt.Errorf("land: %s", landUsage)
	}
	l, err := preflight(path, dry)
	if err == nil {
		err = l.run()
	}
	if err != nil {
		return 1, fmt.Errorf("land: %w", err)
	}
	return 0, nil
}

type landing struct {
	cwd, branch, head       string
	ledger, common, command string
	dry                     bool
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
	status, err := landGit(cwd, "status", "--porcelain")
	if err != nil {
		return l, err
	}
	if status != "" {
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
	command, _ := gitText(cwd, "config", "--get", "rkit.landCheck")
	if command == "" {
		command, _ = gitText(cwd, "config", "--get", "ai-harness.landCheck")
	}
	l.command = fallback(command, "make check")
	l.common, err = landGit(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return l, err
}

func (l landing) run() error {
	lock, err := core.Lock(filepath.Join(l.common, "rkit-land.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	const attempts = 3
	for n := 1; n <= attempts; n++ {
		moved, err := l.attempt(n)
		if err != nil || !moved {
			return err
		}
	}
	return fmt.Errorf("main advanced during all %d push attempts. Retry later.", attempts)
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
	message := fmt.Sprintf("Review incomplete for %s at %s. ", l.branch, clip(l.head, 12))
	if miss != "" {
		message += miss + ". "
	} else if dir, head := review.EarlierReview(l.ledger, l.cwd, l.branch, l.head, "origin/main"); dir != "" {
		return nil, fmt.Errorf("%s%s reviewed through %s. Run review rereview %s, then finish after all reports arrive.", message, filepath.Base(dir), clip(head, 12), dir)
	}
	return nil, errors.New(message + "Run review start.")
}

func (l landing) attempt(n int) (bool, error) {
	if _, err := landGit(l.cwd, "fetch", "--quiet", "origin", "main"); err != nil {
		return false, err
	}
	base, err := landGit(l.cwd, "rev-parse", "origin/main")
	if err != nil {
		return false, err
	}
	if landCommand(l.cwd, "merge-base", "--is-ancestor", l.head, base).Run() == nil {
		return false, fmt.Errorf("Changes from %s are already on main", l.branch)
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
		"check_command": l.command, "check_log": filepath.Join(w.dir, "check.log"), "dry_run": l.dry,
	}
	sha, err := l.verify(w, base, reviews, entry)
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

func (l landing) verify(w workspace, base string, reviews []review.Review, entry object) (string, error) {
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
		path := fallback(str(human["path"]), "Cannot verify a plain text change")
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
	return sha, w.check(l.command)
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
