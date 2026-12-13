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
	Notes: "Local only. No prompts, reports or commands are copied. Use retro after checking evidence. Prefer regression tests. Rules never change permissions.",
	Children: []args.Topic{
		{Name: "candidates", Summary: "List unverified references for this checkout", Example: "rkit memory candidates"},
		{Name: "retro", Summary: "Confirm one candidate after local verification", Values: "--issue --candidate --evidence --task-id", Required: "--issue --candidate --evidence --task-id", Notes: "Evidence: test, history or reproduction. Use a stable non-secret task ID to join sources. No automatic approval.", Example: "rkit memory retro --issue compatibility --candidate HASH --evidence test --task-id task1"},
		{Name: "status", Summary: "List approved conditions and approval times without source records", Switches: "--personal", Example: "rkit memory status"},
		{Name: "catalog", Summary: "List available issues, advice and failure conditions", Example: "rkit memory catalog"},
		{Name: "approve", Summary: "Approve or replace one scoped rule at a local terminal", Values: "--issue --path --failure", Switches: "--personal", Required: "--issue", Notes: "Choose one repository-relative file or one failure condition. Only prefer-tests is a personal preference.", Example: "rkit memory approve --issue compatibility --failure legacy"},
		{Name: "disable", Summary: "Suspend one rule", Values: "--issue", Required: "--issue", Switches: "--personal", Example: "rkit memory disable --issue compatibility"},
		{Name: "delete", Summary: "Remove a rule, keeping evaluation records", Values: "--issue", Required: "--issue", Switches: "--personal", Example: "rkit memory delete --issue compatibility"},
		{Name: "recall", Summary: "Show only advice matching changed files or a failure", Values: "--failure", Example: "rkit memory recall --failure test"},
		{Name: "observe", Summary: "Record one applicable task, including successes", Values: "--issue --task-id --seconds --outcome", Required: "--issue --task-id --outcome", Notes: "Outcome: pass, incident (confirmed by retro), or pending. Time in seconds. A repeated task updates the same exposure.", Example: "rkit memory observe --issue compatibility --task-id task1 --outcome pass --seconds 12"},
		{Name: "export", Summary: "Export pseudonymous exposures and incidents for this repository", Example: "rkit memory export"},
	}}

func Run(_ string, argv []string) int {
	if len(argv) == 0 {
		fmt.Print(Topic.Help(nil))
		return 0
	}
	if err := execute(argv, os.Stdout, approve); err != nil {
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

func execute(argv []string, out io.Writer, confirm func(string) bool) error {
	op := argv[0]
	topic, ok := Topic.Child(op)
	if !ok {
		return invalid
	}
	a, err := topic.Parse(argv[1:], args.Strict)
	if err != nil || len(a.Pos) != 0 || topic.CheckRequired(a) != nil {
		return invalid
	}
	for k, vs := range a.Values {
		if len(vs) != 1 || k != "--personal" && strings.TrimSpace(vs[0]) == "" {
			return invalid
		}
	}
	emit := json.NewEncoder(out).Encode
	if op == "catalog" {
		return emit(map[string]any{"issues": advice, "conditions": conditions})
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
	if op == "candidates" {
		list, err := candidates(p.root)
		if err != nil {
			return err
		}
		return emit(list)
	}
	if op == "recall" {
		hints, err := p.match(a.Get("--failure"), "")
		if err != nil {
			return err
		}
		return emit(hints)
	}
	if op == "status" {
		return p.store(personal, false, func(s *state) error { return emit(s.Rules) })
	}
	if op == "export" {
		return p.store(false, false, func(s *state) error {
			return emit(map[string]any{"ledger": s.Ledger, "exposures": s.Exposures})
		})
	}
	return p.store(personal, true, func(s *state) error {
		switch op {
		case "retro":
			return s.retro(p, a)
		case "observe":
			return s.observe(a)
		}
		scope := "repository " + strconv.Quote(p.root)
		if personal {
			scope = "personal (all repositories)"
		}
		summary := op + " " + scope + " [" + issue + "] " + advice[issue]
		r, exists := s.Rules[issue]
		if op == "approve" {
			if !personal && !slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == issue }) {
				return invalid
			}
			path, f := a.Get("--path"), a.Get("--failure")
			if (path == "") == (f == "") {
				return invalid
			}
			r = rule{Enabled: true, Failure: f, TextHash: digest(advice[issue])}
			if path != "" {
				if !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path {
					return invalid
				}
				r.Path = digest(path)
				summary += " file=" + strconv.Quote(path)
			} else {
				summary += " failure=" + f
			}
		} else if !exists {
			return invalid
		}
		if !confirm(summary) {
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
		default:
			return invalid
		}
		return nil
	})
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
		task, issue := digest(a.Get("--task-id")), a.Get("--issue")
		// Retain the association even if this is a second source for an
		// existing incident. A later retry cannot bind it to a different task.
		key := digest(issue + "/" + c.ID)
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
	e := exposure{Issue: a.Get("--issue"), Task: digest(a.Get("--task-id")), At: timestamp()}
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
	hints := []string{}
	var changed map[string]bool
	for _, personal := range []bool{false, true} {
		err := p.store(personal, false, func(s *state) error {
			for id, r := range s.Rules {
				if !r.Enabled || advice[id] == "" || r.TextHash != digest(advice[id]) || personal != (id == "prefer-tests") {
					continue
				}
				if r.Path != "" {
					if failure != "" && file == "" || file != "" && digest(file) != r.Path {
						continue
					}
					if changed == nil {
						changed = map[string]bool{}
						for _, argv := range [][]string{{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", "--no-renames", "--name-only", "-z", "HEAD", "--"}, {"ls-files", "--others", "--exclude-standard", "-z"}} {
							paths, err := localGit(p.root, argv...)
							if err != nil {
								return err
							}
							for _, path := range strings.Split(paths, "\x00") {
								if path != "" {
									changed[digest(path)] = true
								}
							}
						}
					}
					if !changed[r.Path] {
						continue
					}
				} else if failure == "" || failure != r.Failure {
					continue
				}
				hints = append(hints, advice[id])
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(hints)
	return hints, nil
}

func timestamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }
