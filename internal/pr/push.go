package pr

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/shell"
)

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
	return core.Obj(v)
}

// A push must identify one head. An empty branch means the checked out branch.
func pushTarget(p shell.Push) (remote, branch string, ok bool) {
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

func watching(state any) bool { return state == "queued" || state == "running" || state == "waiting" }

func hasTerminal(pane string) bool {
	_, err := exec.LookPath("herdr")
	return pane != "" && err == nil
}

func (h *hook) push(p shell.Push) {
	remote, branch, ok := pushTarget(p)
	if !ok || strings.Contains(h.output, "Everything up-to-date") {
		return
	}
	cwd := p.Tree(h.cwd)
	if branch == "" {
		branch = core.Git(cwd, "branch", "--show-current")
		if branch == "" {
			return
		}
	}
	pr := view(cwd, branch, "url,number,state,headRefOid,headRepository,headRepositoryOwner", 30*time.Second)
	found := pullInOutput.FindStringSubmatch(core.Str(pr["url"]))
	if found == nil || !strings.EqualFold(core.Str(pr["state"]), "OPEN") {
		return
	}
	num, dir := found[3], ledger(found)
	s, err := run.Status(dir)
	if err != nil {
		h.add(fmt.Sprintf("Pushed to PR #%s. This PR was opened outside the monitored workflow. Watch its CI manually.", num))
		return
	}
	owner, name := core.Str(core.At(pr, "headRepositoryOwner", "login")), core.Str(core.At(pr, "headRepository", "name"))
	if owner != "" && name != "" {
		head := strings.ToLower(owner + "/" + name)
		if dest := core.PushRepository(cwd, remote, branch, core.Git); dest != head {
			h.add(fmt.Sprintf("PR #%s monitoring did not restart. The push went to %s, but the PR head is %s. Work record: %s", num, cmp.Or(dest, "an unrecognised remote"), head, dir))
			return
		}
	}
	h.rewatch(dir, num, core.Str(pr["headRefOid"]), s)
}

func (h *hook) rewatch(dir, num, head string, s object) {
	pane := h.pane()
	state := core.Str(s["state"])
	if watching(state) {
		if head != "" {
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
		h.add(fmt.Sprintf("The CI monitor for PR #%s is %s. Monitoring did not restart automatically. Work record: %s", num, state, dir))
		return
	}
	_, err := run.Reopen(dir, options{
		"--actor": {"hook"}, "--summary": {"new push " + core.Clip(head, 12) + "; re-watching CI and review threads"},
		"--next-action":    {"start the worker and monitor checks"},
		"--trigger-json":   {core.Compact(object{"type": "github.pr.pushed", "head_sha": head, "session_id": h.session})},
		"--extra-attempts": {"3"}, "--expected-revision": {fmt.Sprint(core.Int(s["revision"], 0))},
	})
	if err != nil {
		h.add(fmt.Sprintf("PR #%s monitoring did not restart. %s. Work record: %s", num, core.Sanitize(err.Error(), 200), dir))
		return
	}
	h.add(startMonitor(dir, pane, "re-watching after push"))
}
