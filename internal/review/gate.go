package review

import (
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

func hook() int {
	mode := config.ReviewGate.Mode()
	if mode == "off" || os.Getenv("HERDR_ENV") != "1" && !origin.HasSessionBinding() {
		return 0
	}
	stop := func(rule, target, reason string) int {
		_ = core.AppendEvent(core.StateRoot(), "component.fired", "hook", object{"component": "review-gate", "rule": rule, "target": core.Sanitize(target, 120), "mode": mode}, 0600)
		if mode == "shadow" {
			return 0
		}
		fmt.Fprintln(os.Stderr, reason)
		return 2
	}
	data, _ := io.ReadAll(io.LimitReader(os.Stdin, 800001))
	if len(data) > 800000 || utf8.RuneCount(data) > 200000 {
		return stop("too-long", "command", "Blocked: command too long to inspect. Pass long text via --body-file or -F.")
	}
	raw, _ := core.DecodeJSON(data)
	event := obj(raw)
	if tool := event["tool_name"]; tool != nil && tool != "Bash" {
		return 0
	}
	cmd := str(obj(event["tool_input"])["command"])
	cwd := str(event["cwd"])
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	for _, s := range sites(cmd, cwd) {
		if rule, reason := s.check(cmd, str(event["session_id"])); rule != "" {
			return stop(rule, s.verb, reason)
		}
	}
	return 0
}

func (s site) recordSkip(dir, head, session string) {
	if dir == "" || core.PrivateDir(dir) != nil {
		return
	}
	entry := object{"at": core.Timestamp(), "branch": s.branch, "verb": s.verb, "reason": core.Sanitize(s.skip, 300), "session_id": session}
	if head != "" {
		entry["head"] = head
	}
	_ = core.AppendJSON(filepath.Join(dir, "review-skips.jsonl"), entry, 0666)
}
func skippedBefore(ledger, head string) bool {
	f, err := os.Open(filepath.Join(ledger, "review-skips.jsonl"))
	if err != nil {
		return false
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		row, _ := core.DecodeJSON(lines.Bytes())
		if obj(row)["head"] == head {
			return true
		}
	}
	return false
}

func (s site) check(command, session string) (string, string) {
	if s.refusal != "" && strings.TrimSpace(s.skip) == "" {
		return "unreadable", "Blocked: " + s.refusal
	}
	if root := value(s.cwd, "rev-parse", "--show-toplevel"); root != "" {
		s.cwd = root
	}
	if s.branch == "" {
		s.branch = value(s.cwd, "branch", "--show-current")
	}
	if s.refusal != "" {
		s.recordSkip(Ledger(Repository(s.cwd, s.remote, s.branch)), "", session)
		return "", ""
	}
	if s.branch == "" || s.branch == "main" || s.branch == "master" {
		return "", ""
	}
	head := value(s.cwd, "rev-parse", "--verify", "--quiet", s.source+"^{commit}")
	if head == "" {
		if s.verb == "gh pr create" {
			return "missing-branch", "Blocked: " + s.branch + " is missing locally. Fetch the branch to verify review status."
		}
		return "", ""
	}
	repo := Repository(s.cwd, s.remote, s.branch)
	if repo == "" {
		return "", ""
	}
	ledgers := []string{Ledger(repo)}
	if other := Ledger(Repository(s.cwd, "origin", s.branch)); other != "" && other != ledgers[0] {
		ledgers = append(ledgers, other)
	}
	base := baseRef(s.cwd, s.remote)
	if base != "" && value(s.cwd, "rev-list", "--count", base+".."+head) == "0" {
		return "", ""
	}
	if s.skipped {
		if strings.TrimSpace(s.skip) == "" {
			return "empty-skip-reason", "Blocked: AI_HARNESS_REVIEW_SKIP requires a reason"
		}
		s.recordSkip(ledgers[0], head, session)
		return "", ""
	}
	if s.docsCheck(command, repo, head, base) {
		return "", ""
	}
	for _, dir := range ledgers {
		if skippedBefore(dir, head) {
			return "", ""
		}
	}
	found, miss := reviews(ledgers, s.cwd, head, base, false)
	if len(found) > 0 {
		return "", ""
	}
	var failure string
	if s.verb == "git push" {
		var open bool
		open, failure = s.openPR(repo)
		if open {
			return "", ""
		}
	}
	return "unreviewed", s.blocked(head, miss, failure)
}
func (s site) openPR(repo string) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", s.branch, "--json", "state,headRepository,headRepositoryOwner")
	cmd.Dir = s.cwd
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, e := cmd.Output()
	if errors.Is(e, exec.ErrNotFound) {
		return true, ""
	}
	if ctx.Err() != nil {
		return false, "gh pr view timed out after 20 seconds"
	}
	if e != nil {
		if cmd.ProcessState == nil {
			return false, "Cannot start gh pr view (" + core.Sanitize(e.Error(), 200) + ")"
		}
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(msg), "no pull requests found") {
			return false, ""
		}
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		if msg == "" {
			return false, "gh pr view failed without output"
		}
		line, _, _ := strings.Cut(msg, "\n")
		return false, "gh pr view failed (" + core.Sanitize(line, 200) + ")"
	}
	raw, e := core.DecodeJSON(data)
	if e != nil {
		return false, "gh pr view returned invalid JSON"
	}
	pr := obj(raw)
	owner, name := str(obj(pr["headRepositoryOwner"])["login"]), str(obj(pr["headRepository"])["name"])
	return strings.EqualFold(str(pr["state"]), "OPEN") && (name == "" || owner == "" || strings.EqualFold(repo, owner+"/"+name)), ""
}
func (s site) blocked(head, miss, failure string) string {
	short := head[:min(7, len(head))]
	text := fmt.Sprintf("Blocked: no PR for %s and review incomplete at %s.", s.branch, short)
	if failure != "" {
		text = fmt.Sprintf("Blocked: cannot verify PR for %s and review incomplete at %s.\n  Cause: %s", s.branch, short, failure)
	}
	if miss != "" {
		text += "\n  Review: " + miss
	}
	exe := quote(executable())
	return text + "\n  Coordinator: run " + exe + " review start. Resolve findings and finish before retrying." +
		"\n  Workers: report back without pushing. Skipping review requires user approval."
}
