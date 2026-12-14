package run

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"slices"
	"strings"
	"time"
)

const reportFormat = "Start your final message with DONE, PARTIAL or BLOCKED on the first line. DONE means the acceptance criteria in run.json are met. PARTIAL and BLOCKED need a line starting with Tried: (what you attempted) and one starting with Options: (ways forward, naming the one you recommend)."
const guideUsage = "Usage: rkit worker guide DIR"

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

var plainPath = regexp.MustCompile("^[A-Za-z0-9_@%+=:,./-]+$")

func quote(path string) string {
	if plainPath.MatchString(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}
func executable() string {
	name, err := os.Executable()
	if err != nil {
		return "rkit"
	}
	return name
}
func guide(args []string) int {
	if help(args) {
		fmt.Println(guideUsage)
		return 0
	}
	dir := os.Getenv("RKIT_RUN_DIR")
	if len(args) == 1 && !strings.HasPrefix(args[0], "-") {
		dir = args[0]
	} else if len(args) > 0 || dir == "" {
		fmt.Fprintln(os.Stderr, guideUsage)
		return 2
	}
	s, err := status(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	role := str(object(s["worker"])["role"])
	if role == "" {
		role = env("RKIT_ROLE", "worker")
	}
	fmt.Println(renderGuide(dir, role))
	return 0
}
func paths(v any) []string {
	var list []string
	for _, item := range array(v) {
		if p := str(item); p != "" {
			list = append(list, p)
		}
	}
	return list
}
func scopeLines(scope obj) []string {
	if scope == nil {
		return nil
	}
	write := strings.Join(paths(scope["write"]), ", ")
	if write == "" {
		write = "nowhere. Put everything in your final message."
	}
	lines := []string{"Where you work:", "  write: " + write}
	var refused []string
	if guarded := paths(scope["guarded"]); len(guarded) > 0 {
		refused = append(refused, "writes to "+strings.Join(guarded, ", "))
	}
	for _, item := range [][3]string{
		{"secrets", "refused", "credentials and .env files"},
		{"secrets", "credentials", "credentials, and .env files inside the trees you were given"},
		{"network", "closed", "network from commands"},
		{"network", "registries", "network from commands, except to the hosts opened for them"},
		{"publish", "refused", "gh and git push"},
	} {
		if scope[item[0]] == item[1] {
			refused = append(refused, item[2])
		}
	}
	if len(refused) > 0 {
		lines = append(lines, "  refused: "+strings.Join(refused, "; "))
	}
	read := object(scope["read"])
	if read["web"] == true {
		open := []string{"web search and fetch"}
		servers := paths(read["mcp"])
		if slices.Equal(servers, []string{"*"}) {
			open = append(open, "the read tools of every MCP server")
		} else if len(servers) > 0 {
			open = append(open, "the read tools of these MCP servers: "+strings.Join(servers, ", "))
		}
		if repo := str(read["github"]); repo != "" {
			open = append(open, "pull requests, issues and CI runs of "+repo+" through the rkit gh_read tool")
		}
		lines = append(lines, "  open for reading: "+strings.Join(open, "; ")+". Use them to check facts, such as what was actually agreed. Tools that send or change something are refused.")
	}
	if hosts := paths(scope["packages"]); len(hosts) > 0 {
		lines = append(lines, "  open for commands: "+strings.Join(hosts, ", ")+". What your package managers fetch from there goes into caches of your own.")
	}
	if scope["containers"] == true {
		lines = append(lines, "  containers: the rkit container_run tool runs a command on an archive you pack, in a container with no network. Tests that open local ports pass there.")
	}
	return append(lines, "  Inside these limits nothing is forbidden by name: run tests, linters, scripts and in-process subagents. Do not start other Herdr workers.")
}
func clockLine(dir string) string {
	s, _ := status(dir)
	at := str(object(s["worker"])["assignment_sent_at"])
	if at == "" {
		at = str(object(s["worker_session"])["bound_at"])
	}
	start := ParseTime(at)
	if start.IsZero() {
		return ""
	}
	minutes := int(time.Since(start) / time.Minute)
	spent := "under a minute"
	if minutes >= 60 {
		spent = fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
	} else if minutes > 0 {
		spent = fmt.Sprintf("%d min", minutes)
	}
	return "Time: " + spent + " since you took the assignment at " + at + ". No deadline or token cap is set for this run: spend what the acceptance criteria need, unless your brief asks for speed."
}
func renderGuide(dir, role string) string {
	exe, run := quote(executable()), quote(Resolve(dir))
	watcher := role == "ci-manager"
	messaging := "Messaging the coordinator and asking the advisor are not delegation. Use them whenever they help."
	if watcher {
		messaging = "Messaging the coordinator is not delegation. Use it whenever it helps."
	}
	lines := []string{"rkit worker guide (role: " + role + ")", "Work session: " + run + ". Hooks record status.json and progress.md; you do not update them.", messaging, "Coordinator: " + exe + " inbox " + run + " <command>, each as one plain foreground command. The hook answers it without running the shell.",
		"  send --kind question --key UNIQUE --body '...'", "  list", "  pull", "  ack --message ID --token TOKEN", "  reply --message ID --key UNIQUE --body '...'", "  --kind is one of: question, request, note",
		"  A message body holds up to 4096 bytes. The coordinator reads a message when it next checks its inbox, so keep working on what does not depend on the answer and look for a reply with list."}
	scope, _ := core.Object(filepath.Join(dir, ".role-scope.json"))
	if watcher {
		lines = append(lines, "Where you work: only the commands your brief names.")
	} else {
		lines = append(lines, "Advisor: "+exe+" advisor ask --question '...' as one plain foreground command, when a judgment call stalls you.")
		lines = append(lines, scopeLines(scope)...)
		lines = append(lines, "Ask the coordinator for decisions outside your assignment. Respect permission refusals.")
	}
	report := "Report: " + reportFormat + " It is saved as report.md."
	if slices.Contains(paths(scope["write"]), filepath.Join(Resolve(dir), "artifacts")) {
		report += " Put large evidence under " + run + "/artifacts."
	}
	if !watcher {
		report += " " + "If your brief asks you to save a file where you cannot write, put its full text in the report instead: the coordinator saves it, so that alone does not make the report PARTIAL."
	}
	lines = append(lines, report)
	switch role {
	case "implementer", "migrator":
		lines = append(lines, "Report body: one line per acceptance criterion in run.json, giving the command, what you expected, what happened, the exit code and the commit it ran on. For a criterion you could not run, write `not run` and why. The coordinator hands this to the reviewers.",
			"If part of the work needs writes outside your write scope, finish and check the rest, report PARTIAL, and under Options list each remaining part with the paths it touches and the check that shows it is done, so the coordinator can assign it.")
	case "investigator":
		lines = append(lines, "Report body: answer each question in the objective with evidence (file:line, or the command and its output). For anything you could not establish, say why and how it changes the conclusion.",
			"If a question needs sources you cannot read from here, answer the rest, report PARTIAL, and under Options list each open question with where to look, so the coordinator can assign it.")
	case "planner":
		lines = append(lines, "Report body: for each acceptance criterion, how it will be verified and who does it. Then the assumptions the plan rests on and every decision a human has to make.")
	}
	if !watcher {
		if timing := clockLine(dir); timing != "" {
			lines = append(lines, timing)
		}
		lines = append(lines, "Show this again: "+exe+" worker guide "+run)
	}
	return strings.Join(lines, "\n")
}
