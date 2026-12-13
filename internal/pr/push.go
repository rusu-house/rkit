package pr

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"ai-harness/internal/run"
)

func git(cwd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func view(cwd, ref, fields string, timeout time.Duration) object {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", ref, "--json", fields)
	cmd.Dir = cwd
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	v, _ := core.DecodeJSON(data)
	return obj(v)
}

// A push must identify one head. An empty branch means the checked out branch.
func pushTarget(p agents.Push) (remote, branch string, ok bool) {
	if p.Bulk || p.Tags || p.Delete || p.Prune || p.DryRun || len(p.Operands) > 2 {
		return "", "", false
	}
	if len(p.Operands) == 0 {
		return "", "", true
	}
	remote = p.Operands[0]
	if len(p.Operands) == 1 {
		return remote, "", true
	}
	ref := strings.TrimLeft(p.Operands[1], "+")
	if i := strings.LastIndexByte(ref, ':'); i >= 0 {
		if i == 0 {
			return "", "", false
		}
		ref = ref[i+1:]
	} else if ref == "@" {
		ref = "HEAD"
	}
	branch = strings.TrimPrefix(ref, "refs/heads/")
	if branch == "HEAD" {
		branch = ""
	}
	return remote, branch, !strings.HasPrefix(branch, "refs/")
}

var pushURL = regexp.MustCompile(`(?i)github\.com[:/]+([^/\s]+)/([^/\s]+?)(?:\.git)?/*$`)

func pushedRepo(cwd, remote, branch string) string {
	url := remote
	if !strings.Contains(remote, "://") && !strings.Contains(remote, "@") {
		if remote == "" {
			for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
				if remote = git(cwd, "config", "--get", key); remote != "" {
					break
				}
			}
		}
		url = git(cwd, "remote", "get-url", "--push", fallback(remote, "origin"))
	}
	if matched := pushURL.FindStringSubmatch(url); matched != nil {
		return strings.ToLower(matched[1] + "/" + matched[2])
	}
	return ""
}

func watching(state any) bool { return state == "queued" || state == "running" || state == "waiting" }

func hasTerminal(pane string) bool {
	_, err := exec.LookPath("herdr")
	return pane != "" && err == nil
}

func (h *hook) push(p agents.Push) {
	remote, branch, ok := pushTarget(p)
	if !ok || strings.Contains(h.output, "Everything up-to-date") {
		return
	}
	cwd := p.Tree(h.cwd)
	if branch == "" {
		branch = git(cwd, "branch", "--show-current")
		if branch == "" {
			return
		}
	}
	pr := view(cwd, branch, "url,number,state,headRefOid,headRepository,headRepositoryOwner", 30*time.Second)
	found := pullInOutput.FindStringSubmatch(str(pr["url"]))
	if found == nil || !strings.EqualFold(str(pr["state"]), "OPEN") {
		return
	}
	num, dir := found[3], ledger(found)
	s, err := status(dir)
	if err != nil {
		h.add(fmt.Sprintf("Pushed to PR #%s, which has no CI run (it was not opened through this route); watch it yourself or dispatch a ci-manager explicitly.", num))
		return
	}
	owner, name := str(at(pr, "headRepositoryOwner", "login")), str(at(pr, "headRepository", "name"))
	if owner != "" && name != "" {
		head := strings.ToLower(owner + "/" + name)
		if dest := pushedRepo(cwd, remote, branch); dest != head {
			h.add(fmt.Sprintf("PR #%s was not re-watched: the push went to %s, but the PR head is %s. Durable state: %s", num, fallback(dest, "an unrecognised remote"), head, dir))
			return
		}
	}
	h.rewatch(dir, num, str(pr["headRefOid"]), s)
}

func (h *hook) rewatch(dir, num, head string, s object) {
	r, _ := spec(dir)
	native := at(r, "trigger", "native_watch") == true
	pane, ok := h.pane()
	if !native {
		if !ok {
			return
		}
		if !hasTerminal(pane) {
			h.add(fmt.Sprintf("Pushed to PR #%s, but no Herdr coordinator pane is available to re-watch it. Watch it with %s yourself.", num, self("pr watch")))
			return
		}
	}
	state := str(s["state"])
	if watching(state) {
		if native && head != "" {
			deferred, err := deferPush(dir, head, pane)
			if err != nil {
				h.add(err.Error())
				return
			}
			if deferred {
				h.add(fmt.Sprintf("PR #%s: queued monitoring for %s after diagnosis.", num, head))
				return
			}
		}
		h.add(fmt.Sprintf("PR #%s is already being watched (%s); the watcher follows the new head.", num, state))
		return
	}
	if state != "completed" && state != "blocked" {
		h.add(fmt.Sprintf("PR #%s run is %s; not re-watched automatically. Durable state: %s", num, state, dir))
		return
	}
	reopened, err := run.Reopen(dir, options{
		"--actor": {"hook"}, "--summary": {"new push " + clip(head, 12) + "; re-watching CI and review threads"},
		"--next-action":    {"start the worker and monitor checks"},
		"--trigger-json":   {compact(object{"type": "github.pr.pushed", "head_sha": head, "session_id": h.session})},
		"--extra-attempts": {"3"}, "--expected-revision": {fmt.Sprint(number(s["revision"], 0))},
	})
	if err != nil {
		h.add(fmt.Sprintf("PR #%s was not re-watched: %s. Durable state: %s", num, core.Sanitize(err.Error(), 200), dir))
		return
	}
	h.add(startWorker(dir, num, pane, "re-watching after push", number(reopened["revision"], 0)))
}
