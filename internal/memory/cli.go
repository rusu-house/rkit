package memory

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Advice is a closed vocabulary, not free text from projects or reports.
var advice = map[string]string{
	"stale-check":     "再試行の前後で、以前の検査結果を誤って再利用しないことをテストする。",
	"compatibility":   "旧形式の記録と新規入力を分け、同じ表示名でも誤分類しない回帰テストを追加する。",
	"boundary":        "境界値の直前・一致・直後を回帰テストで確認する。",
	"partial-failure": "一部だけ失敗した場合に、完了済みの結果が残ることを確認する。",
	"prefer-tests":    "再現できる失敗は回帰テストを優先する。",
}
var conditions = []string{"test", "lint", "build", "typecheck", "missing-command", "wrong-target", "review", "retry", "legacy"}
var invalid = errors.New("invalid memory operation")

var Topic = args.Topic{Name: "memory", Summary: "Review local candidates and recall approved advice", Example: "rkit memory candidates",
	Notes: "Local by default. Only --agent can share a matching fixed issue ID. No prompts, reports or commands are copied. Use retro after checking evidence. Prefer regression tests. Rules never change permissions.",
	Children: []args.Topic{
		{Name: "candidates", Summary: "List unverified references for this checkout", Example: "rkit memory candidates"},
		{Name: "retro", Summary: "Confirm one candidate after local verification", Values: "--issue --candidate --evidence --task-id", Required: "--issue --candidate --evidence --task-id", Notes: "Evidence: test, history or reproduction. Use a stable non-secret task ID to join sources or hash:<task_id> for an existing exposure from memory export. No automatic approval.", Example: "rkit memory retro --issue compatibility --candidate HASH --evidence test --task-id task1"},
		{Name: "status", Summary: "List approved conditions and approval times without source records", Switches: "--personal", Example: "rkit memory status"},
		{Name: "catalog", Summary: "List public issues and conditions or print one fixed advice text", Values: "--issue", Example: "rkit memory catalog --issue stale-check"},
		{Name: "approve", Summary: "Approve or replace one scoped rule at a local terminal", Values: "--issue --path --failure", Switches: "--personal --agent", Required: "--issue", Notes: "Choose one repository-relative file or one failure condition. Only prefer-tests is a personal preference. --agent allows the hook to send the fixed issue ID to the model for this repository. Omit it to keep the rule local.", Example: "rkit memory approve --issue compatibility --failure legacy"},
		{Name: "disable", Summary: "Suspend one rule", Values: "--issue", Required: "--issue", Switches: "--personal", Example: "rkit memory disable --issue compatibility"},
		{Name: "delete", Summary: "Remove a rule, keeping evaluation records", Values: "--issue", Required: "--issue", Switches: "--personal", Example: "rkit memory delete --issue compatibility"},
		{Name: "recall", Summary: "Show only advice matching changed files or a failure", Values: "--failure", Example: "rkit memory recall --failure test"},
		{Name: "observe", Summary: "Record one applicable task, including successes", Values: "--issue --task-id --seconds --outcome", Required: "--issue --task-id --outcome", Notes: "Outcome: pass, incident (confirmed by retro), or pending. Time in seconds. A repeated task updates the same exposure. To assess a hook encounter use hash:<task_id> with the task_id from memory export.", Example: "rkit memory observe --issue compatibility --task-id task1 --outcome pass --seconds 12"},
		{Name: "export", Summary: "Export pseudonymous exposures and incidents for this repository", Example: "rkit memory export"},
	}}

func Run(_ string, argv []string) int {
	if len(argv) == 0 {
		fmt.Print(Topic.Help(nil))
		return 0
	}
	a, err := parse(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if err := execute(argv[0], a, os.Stdout, approve); err != nil {
		fmt.Fprintln(os.Stderr, "Memory operation refused. Check repository, evidence, task ID, local approval and memory --help.")
		return 1
	}
	return 0
}

func approve(summary string) bool {
	if os.Getenv("RKIT_RUN_DIR") != "" || os.Getenv("RKIT_ROLE") != "" || os.Getenv("RKIT_ADVISOR") != "" {
		return false
	}
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	fmt.Fprintln(f, summary)
	fmt.Fprint(f, "この変更を承認する場合は approve と入力してください > ")
	s, err := bufio.NewReader(f).ReadString('\n')
	return err == nil && strings.TrimSpace(s) == "approve"
}

func parse(argv []string) (args.Args, error) {
	topic, ok := Topic.Child(argv[0])
	if !ok {
		return args.Args{}, fmt.Errorf("Unknown subcommand: %s", argv[0])
	}
	a, err := topic.Parse(argv[1:])
	if err != nil {
		return a, err
	}
	if len(a.Pos) > 0 {
		return a, errors.New("Unexpected positional arguments")
	}
	for k, vs := range a.Values {
		if len(vs) != 1 || slices.Contains(strings.Fields(topic.Values), k) && strings.TrimSpace(vs[0]) == "" {
			return a, fmt.Errorf("Specify %s once with a value", k)
		}
	}
	return a, topic.CheckRequired(a)
}

func execute(op string, a args.Args, out io.Writer, confirm func(string) bool) error {
	emit := json.NewEncoder(out).Encode
	if op == "catalog" {
		if !a.Has("--issue") {
			return emit(map[string]any{"issues": advice, "conditions": conditions})
		}
		hint, ok := advice[a.Get("--issue")]
		if !ok {
			return invalid
		}
		_, err := fmt.Fprintln(out, hint)
		return err
	}
	p, err := locate("")
	if err != nil {
		return err
	}
	issue, personal := a.Get("--issue"), a.Has("--personal")
	if issue != "" && (advice[issue] == "" || personal != (issue == "prefer-tests")) {
		return invalid
	}
	if f := a.Get("--failure"); f != "" && !slices.Contains(conditions, f) {
		return invalid
	}
	switch op {
	case "candidates":
		list, err := candidates(p.root)
		if err != nil {
			return err
		}
		return emit(list)
	case "recall":
		hints, err := p.match(a.Get("--failure"), "")
		if err != nil {
			return err
		}
		return emit(hints)
	case "status":
		return p.store(personal, false, func(s *state) error { return emit(s.Rules) })
	case "export":
		return p.store(false, false, func(s *state) error {
			return emit(map[string]any{"ledger": s.Ledger, "exposures": s.Exposures})
		})
	case "retro":
		return p.store(false, true, func(s *state) error { return s.retro(p, a) })
	case "observe":
		return p.store(false, true, func(s *state) error { return s.observe(a) })
	case "approve", "disable", "delete":
		return p.changeRule(op, a, confirm)
	}
	return invalid
}

// changeRule releases the store while the user decides. A terminal can remain
// idle indefinitely, and hooks must still be able to record encounters.
func (p project) changeRule(op string, a args.Args, confirm func(string) bool) error {
	issue, personal := a.Get("--issue"), a.Has("--personal")
	var before rule
	var exists bool
	err := p.store(personal, false, func(s *state) error {
		before, exists = s.Rules[issue]
		confirmed := personal || slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == issue })
		if op == "approve" && !confirmed || op != "approve" && !exists {
			return invalid
		}
		return nil
	})
	if err != nil {
		return err
	}
	scope := "repository " + strconv.Quote(p.root)
	if personal {
		scope = "personal (all repositories)"
	}
	summary := op + " " + scope + " [" + issue + "] " + advice[issue]
	r := before
	if op == "approve" {
		var effect string
		if r, effect, err = approvedRule(a); err != nil {
			return err
		}
		summary += effect
	}
	if !confirm(summary) {
		return invalid
	}
	return p.store(personal, true, func(s *state) error {
		if current, ok := s.Rules[issue]; ok != exists || current != before {
			return invalid
		}
		switch op {
		case "approve":
			r.At = timestamp()
			s.Rules[issue] = r
		case "disable":
			r.Enabled = false
			s.Rules[issue] = r
		case "delete":
			delete(s.Rules, issue)
		}
		return nil
	})
}

// approvedRule also describes when the rule applies, for the confirmation.
func approvedRule(a args.Args) (rule, string, error) {
	issue, path, failure := a.Get("--issue"), a.Get("--path"), a.Get("--failure")
	if a.Has("--personal") && a.Has("--agent") || (path == "") == (failure == "") {
		return rule{}, "", invalid
	}
	r := rule{Enabled: true, Failure: failure, TextHash: core.Digest(advice[issue]), Agent: a.Has("--agent")}
	effect := ""
	if r.Agent {
		effect = " 一致時に定型ID [" + issue + "] をモデルに送信します。"
	}
	if path == "" {
		return r, effect + " failure=" + failure, nil
	}
	if !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path {
		return rule{}, "", invalid
	}
	r.Path = core.Digest(path)
	return r, effect + " file=" + strconv.Quote(path), nil
}

func (s *state) retro(p project, a args.Args) error {
	evidence := a.Get("--evidence")
	if !slices.Contains([]string{"history", "test", "reproduction"}, evidence) {
		return invalid
	}
	list, err := candidates(p.root)
	if err != nil {
		return err
	}
	for _, c := range list {
		if c.ID != a.Get("--candidate") {
			continue
		}
		issue := a.Get("--issue")
		task, err := s.taskID(issue, a.Get("--task-id"))
		if err != nil {
			return err
		}
		// Retain the association even if this is a second source for an
		// existing incident. A later retry cannot bind it to a different task.
		key := core.Digest(issue + "/" + c.ID)
		if s.Bindings == nil {
			s.Bindings = map[string]string{}
		}
		if prev := s.Bindings[key]; prev != "" && prev != task {
			return invalid
		}
		s.Bindings[key] = task
		for _, i := range s.Ledger {
			if i.Issue == issue && i.Task == task {
				return nil
			}
		}
		s.Ledger = append(s.Ledger, incident{issue, task, timestamp(), c.ID, evidence})
		for j, e := range s.Exposures {
			if e.Issue == issue && e.Task == task {
				s.Exposures[j].Assessed = true
			}
		}
		return nil
	}
	return invalid
}

func (s *state) observe(a args.Args) error {
	issue := a.Get("--issue")
	task, err := s.taskID(issue, a.Get("--task-id"))
	if err != nil {
		return err
	}
	e := exposure{Issue: issue, Task: task, At: timestamp()}
	confirmed := slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == e.Issue && i.Task == e.Task })
	switch a.Get("--outcome") {
	case "pass":
		if confirmed {
			return invalid
		}
		e.Assessed = true
	case "incident":
		if !confirmed {
			return invalid
		}
		e.Assessed = true
	case "pending":
		if confirmed {
			return invalid
		}
	default:
		return invalid
	}
	if raw := a.Get("--seconds"); raw != "" {
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return invalid
		}
		e.Seconds = &n
	}
	for j, old := range s.Exposures {
		if old.Issue == e.Issue && old.Task == e.Task {
			if old.Assessed && !e.Assessed {
				return invalid
			}
			e.At = old.At
			if e.Seconds == nil {
				e.Seconds = old.Seconds
			}
			s.Exposures[j] = e
			return nil
		}
	}
	s.Exposures = append(s.Exposures, e)
	return nil
}

func (p project) match(failure, file string) ([]string, error) {
	var sets []map[string]rule
	for _, personal := range []bool{false, true} {
		matches, err := p.matchingRules(personal, failure, file)
		if err != nil {
			return nil, err
		}
		sets = append(sets, matches)
	}
	return hintsFor(sets...), nil
}

func hintsFor(sets ...map[string]rule) []string {
	hints := []string{}
	for _, matches := range sets {
		for id := range matches {
			hints = append(hints, advice[id])
		}
	}
	sort.Strings(hints)
	return hints
}

func timestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000Z") }
