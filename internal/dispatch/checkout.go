package dispatch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"rkit/internal/core"
	"strings"
	"time"
)

var commitID = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")
var unknownCommit = errors.New("Cannot identify the commit to review")

// A reviewer gets its own index and objects. Neither host hooks nor global Git
// configuration should run when materializing a worker's source tree.
func copyGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	return command(ctx, cmd)
}

func fetchReview(dir, source, head, base string) error {
	args := []string{"fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--", source}
	if base != "" {
		args = append(args, base+":refs/review/base")
	} else {
		head = "+" + head
	}
	_, err := copyGit(dir, append(args, head+":refs/review/head")...)
	return err
}

// Advance moves a clean private review copy to a new revision, preserving
// tracked edits and refusing to overwrite ignored files.
func Advance(source, dir, head string) (bool, error) {
	if !commitID.MatchString(head) {
		return false, unknownCommit
	}
	if err := fetchReview(dir, source, head, ""); err != nil {
		return false, err
	}
	out, err := copyGit(dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil || strings.TrimSpace(out) != "" {
		return false, err
	}
	_, err = copyGit(dir, "checkout", "--no-overwrite-ignore", "--detach", head)
	return err == nil, nil
}

// ReviewCheckout prepares an isolated checkout at the requested review commit.
func ReviewCheckout(source, dir string, trigger object) error {
	head, base := core.Str(trigger["head"]), core.Str(trigger["base_sha"])
	if !commitID.MatchString(head) || !commitID.MatchString(base) {
		return unknownCommit
	}
	if err := os.Mkdir(dir, 0777); err != nil {
		return err
	}
	format := "sha1"
	if len(head) == 64 {
		format = "sha256"
	}
	git := func(args ...string) bool { _, err := copyGit(dir, args...); return err == nil }
	if _, err := copyGit(dir, "init", "--template=", "--object-format="+format, "."); err != nil {
		return err
	}
	if err := fetchReview(dir, source, head, base); err != nil {
		return err
	}
	tracked := strings.TrimPrefix(strings.TrimPrefix(core.Str(trigger["base"]), "refs/remotes/"), "remotes/")
	remote, _, ok := strings.Cut(tracked, "/")
	branch := core.Str(trigger["branch"])
	shadows := false
	if ok {
		tracking, alias := "refs/remotes/"+tracked, "refs/remotes/"+remote+"/HEAD"
		if git("check-ref-format", tracking) && git("update-ref", tracking, base) && !strings.EqualFold(tracking, alias) {
			git("symbolic-ref", alias, tracking)
		}
		shadows = strings.EqualFold(branch, remote) || strings.EqualFold(branch, tracked) || strings.EqualFold(branch, remote+"/HEAD")
	}
	if !strings.HasPrefix(branch, "-") && !shadows && git("check-ref-format", "--branch", branch) && git("checkout", "-B", branch, head) {
		return nil
	}
	_, err := copyGit(dir, "checkout", "--detach", head)
	return err
}

func worktreeGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return command(ctx, exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...))
}

func ensureWorktree(repo, path, branch, base string) error {
	if _, err := os.Stat(path); err == nil {
		rev := func(dir string, args ...string) string {
			out, err := worktreeGit(dir, append([]string{"rev-parse"}, args...)...)
			if err != nil {
				return ""
			}
			p, _ := core.Absolute(strings.TrimSpace(out))
			return p
		}
		top := rev(path, "--show-toplevel")
		common := rev(path, "--path-format=absolute", "--git-common-dir")
		own := rev(path, "--path-format=absolute", "--git-dir")
		source := rev(repo, "--path-format=absolute", "--git-common-dir")
		if top != path || common == "" || own == "" || common == own || common != source {
			return fmt.Errorf("%s is not a worktree of %s", path, repo)
		}
		return nil
	}
	args := []string{"worktree", "add", "-b", branch, path}
	if base != "" {
		args = append(args, base)
	}
	_, err := worktreeGit(repo, args...)
	if err != nil && strings.Contains(err.Error(), "already exists") {
		_, err = worktreeGit(repo, "worktree", "add", path, branch)
	}
	if err != nil {
		return fmt.Errorf("Cannot create worktree %s: %w", path, err)
	}
	return nil
}

func openWorktree(repo, path, branch, base string) (string, error) {
	workspace := func() (string, error) {
		result, err := herdr("worktree", "list", "--cwd", repo)
		_, entry := lookup(core.Array(result["worktrees"]), "path", path)
		return core.Str(entry["open_workspace_id"]), err
	}
	open, err := workspace()
	if err != nil {
		return "", err
	}
	if open == "" {
		action := "create"
		if _, err := os.Stat(path); err == nil {
			action = "open"
		}
		args := []string{"worktree", action, "--cwd", repo, "--path", path, "--no-focus"}
		if action == "create" {
			args = append(args, "--branch", branch)
			if base != "" {
				args = append(args, "--base", base)
			}
		}
		if _, err = herdr(args...); err != nil {
			return "", err
		}
		open, err = workspace()
		if err != nil {
			return "", err
		}
	}
	if open == "" {
		return "", fmt.Errorf("Herdr did not confirm opening %s. Create the worktree and pass --cwd.", path)
	}
	rows, err := herdr("pane", "list", "--workspace", open)
	if err != nil {
		return "", err
	}
	for _, v := range core.Array(rows["panes"]) {
		p := core.Obj(v)
		if !core.Truth(p["agent"]) && core.Str(p["pane_id"]) != "" {
			return core.Str(p["pane_id"]), nil
		}
	}
	return "", fmt.Errorf("No free pane in worktree workspace %s", open)
}
