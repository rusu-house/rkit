package dispatch

import (
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultBrief = "Assignment {assignment_id}. Do not start other Herdr workers. Read {run_json} and {status_json} first. Report what you established, with evidence, and what you could not."
const inputContract = "If a file or path this assignment names cannot be read or does not exist, do not substitute another document you guess is the target: stop, name the path and the exact error, and end with a final report that starts with BLOCKED so the coordinator can fix the input."

func quotedExe() (string, error) {
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		if p := core.InstalledBin(home); core.IsRkit(p) {
			real, err := filepath.EvalSymlinks(p)
			return quote(real), err
		}
	}
	p, err := os.Executable()
	return quote(p), err
}

func history(dir string) string {
	s, _ := status(dir)
	var attempts []object
	for _, v := range array(s["attempts"]) {
		if a := obj(v); a != nil {
			attempts = append(attempts, a)
		}
	}
	if len(attempts) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\n\nEarlier attempts on this run (%d); do not repeat their approach:\n", len(attempts))
	if n := len(attempts) - 3; n > 0 {
		fmt.Fprintf(&out, "- %d earlier attempt(s) omitted; see %s.\n", n, filepath.Join(dir, "attempts"))
		attempts = attempts[n:]
	}
	for _, a := range attempts {
		w := obj(a["worker"])
		var labels []string
		for _, key := range []string{"kind", "model", "role"} {
			if value := str(w[key]); value != "" {
				labels = append(labels, value)
			}
		}
		who := fallback(strings.Join(labels, "/"), fallback(a["actor"], "unknown"))
		summary := fallback(strings.TrimRight(str(a["summary"]), "."), "no summary recorded")
		fmt.Fprintf(&out, "- attempt %s (%s) ended %s: %s.", compact(a["attempt"]), who, str(a["state"]), summary)
		if next := str(a["next_action"]); next != "" {
			fmt.Fprintf(&out, " Recorded next action: %s.", strings.TrimRight(next, "."))
		}
		if report := str(a["report"]); report != "" {
			fmt.Fprintf(&out, " Report: %s", report)
			if data, err := os.ReadFile(report); err == nil {
				var fields []string
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(line, "# Worker report") {
						fields = append(fields, strings.Fields(line)...)
					}
				}
				if len(fields) > 0 {
					fmt.Fprintf(&out, "\n  Report excerpt: %s", core.Sanitize(strings.Join(fields, " "), 400))
				}
			}
		}
		out.WriteByte('\n')
	}
	out.WriteString("Read those reports before acting. Start from what they observed, and where an approach produced no evidence, choose a different one rather than retrying it.\n\n")
	return out.String()
}

func roleOf(w, meta object) string {
	if str(w["role"]) == "" && meta["kind"] == "github-ci" {
		return "ci-manager"
	}
	return str(w["role"])
}
func instructions(file string) (string, error) {
	data, err := os.ReadFile(filepath.Join(assetRoot(), "shared/agents", file))
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(string(data), "---", 3)
	return strings.TrimSpace(parts[len(parts)-1]), nil
}
func assignmentPrompt(dir string, w, current object, role string) (string, error) {
	exe, err := quotedExe()
	if err != nil {
		return "", err
	}
	template := fallback(w["brief"], str(current["brief"]))
	if template == "" {
		registry, _ := core.Object(filepath.Join(assetRoot(), config.Registry))
		template = fallback(obj(obj(registry["roles"])[role])["brief"], defaultBrief)
	}
	assignment := str(w["assignment_id"])
	body := template
	ci := strings.NewReplacer("{hooks_dir}/pr_watch.py", exe+" pr-watch", "<hooks_dir>/pr_watch.py", exe+" pr-watch", "{harness_bin}", exe, "<absolute harness path>", exe)
	if role == "ci-manager" {
		body = ci.Replace(body)
	}
	for _, pair := range [][2]string{{"{assignment_id}", assignment}, {"{run_json}", filepath.Join(dir, "run.json")}, {"{status_json}", filepath.Join(dir, "status.json")}, {"{run_dir}", dir}, {"{hooks_dir}", filepath.Join(assetRoot(), "claude/hooks")}} {
		body = strings.ReplaceAll(body, pair[0], pair[1])
	}
	if assignment != "" && !strings.Contains(template, "{assignment_id}") && !strings.Contains(template, assignment) {
		body = "Assignment " + assignment + ". " + body
	}
	guide := ""
	if role == "ci-manager" {
		meta, err := spec(dir)
		if err != nil {
			return "", err
		}
		native := obj(meta["trigger"])["native_watch"] == true
		if build := hosts[str(w["kind"])].ciPrompt; build != nil {
			note, err := build(exe, native, ci)
			if err != nil {
				return "", err
			}
			body += note
		}
	} else {
		guide = " A hook shows you the rkit worker guide with this assignment (messaging the coordinator, asking the advisor, where you may write, the report format). If it did not arrive, run `" + exe + " worker guide " + quote(dir) + "`."
	}
	if w["private_review_copy"] == true {
		body += "\nYou may run local tests and create temporary test outputs in this dedicated review checkout. Keep the reviewed source intact."
	}
	if hosts[str(w["kind"])].reviewerPrompt && role == "reviewer" && str(w["settings"]) == "" {
		note, err := instructions("code-reviewer.md")
		if err != nil {
			return "", err
		}
		body += "\n\n" + note
	}
	return "[HERDR-WORKER] " + body + " " + history(dir) + inputContract + guide + " The files are the source of truth; Herdr prompts are wake-up notifications only.", nil
}
