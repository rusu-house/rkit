package args

import (
	"fmt"
	"slices"
	"strings"
)

// Topic describes one public CLI path. Values and Switches are the parser's
// allowlists. Required is checked after parsing positional arguments.
type Topic struct {
	Name, Summary, Pos         string
	Values, Switches, Required string
	Notes, Example             string
	Children                   []Topic
	OptionalAction             bool
	Forward                    bool
}

func (t Topic) Child(name string) (Topic, bool) {
	for _, child := range t.Children {
		if child.Name == name {
			return child, true
		}
	}
	return Topic{}, false
}

func (t Topic) Parse(argv []string) (Args, error) {
	return Parse(argv, t.Values, t.Switches)
}

func (t Topic) CheckRequired(a Args) error {
	for _, k := range strings.Fields(t.Required) {
		if !a.Has(k) {
			return fmt.Errorf("Missing %s", k)
		}
	}
	return nil
}

// CheckOnce rejects repeated options and empty values.
func (t Topic) CheckOnce(a Args) error {
	valued := strings.Fields(t.Values)
	for k, v := range a.Values {
		if len(v) > 1 {
			return fmt.Errorf("Specify %s only once", k)
		}
		if strings.TrimSpace(v[0]) == "" && slices.Contains(valued, k) {
			return fmt.Errorf("Missing value for %s", k)
		}
	}
	return nil
}

// Help follows only the command path. A positional argument on a group
// precedes its action (inbox DIR [options] ACTION).
func (t Topic) Help(argv []string) string {
	path := "rkit " + t.Name
	for len(t.Children) > 0 {
		if t.Pos != "" {
			path += " " + t.Pos
			if t.Values != "" {
				path += " [options]"
			}
			argv = t.afterGroupArgs(argv)
		}
		if len(argv) == 0 {
			break
		}
		next, ok := t.Child(argv[0])
		if !ok {
			break
		}
		path += " " + next.Name
		t, argv = next, argv[1:]
	}
	return t.render(path)
}

func (t Topic) render(path string) string {
	required := strings.Fields(t.Required)
	var opts []string
	for _, flag := range strings.Fields(t.Values) {
		if !slices.Contains(required, flag) {
			opts = append(opts, option(flag))
		}
	}
	opts = append(opts, strings.Fields(t.Switches)...)
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: %s", path)
	if len(t.Children) > 0 {
		if t.OptionalAction {
			b.WriteString(" [ACTION]")
		} else {
			b.WriteString(" ACTION")
		}
	} else if t.Pos != "" {
		b.WriteString(" " + t.Pos)
	}
	for _, flag := range required {
		b.WriteString(" " + option(flag))
	}
	if len(opts) > 0 && len(t.Children) == 0 {
		b.WriteString(" [options]")
	}
	if t.Forward {
		b.WriteString(" [-- AGENT_ARGS...]")
	}
	fmt.Fprintf(&b, "\n%s\n", t.Summary)
	if len(t.Children) > 0 {
		b.WriteString("\nActions:\n")
		for _, c := range t.Children {
			fmt.Fprintf(&b, "  %-18s %s\n", c.Name, c.Summary)
		}
	}
	if len(opts) > 0 {
		b.WriteString("\nOptions:\n")
		width := 0
		for _, o := range opts {
			if width+len(o)+2 > 82 {
				b.WriteByte('\n')
				width = 0
			}
			b.WriteString("  " + o)
			width += len(o) + 2
		}
		b.WriteByte('\n')
	}
	if t.Notes != "" {
		b.WriteString("\n" + t.Notes + "\n")
	}
	if len(t.Children) > 0 {
		fmt.Fprintf(&b, "\nDetails: %s %s --help\n", strings.ReplaceAll(path, " [options]", ""), t.Children[0].Name)
	}
	if t.Example != "" {
		b.WriteString("\nExample:\n  " + strings.ReplaceAll(t.Example, "\n", "\n  ") + "\n")
	}
	return b.String()
}

func (t Topic) afterGroupArgs(argv []string) []string {
	var dir bool
	for len(argv) > 0 {
		k, _, inline := strings.Cut(argv[0], "=")
		if slices.Contains(strings.Fields(t.Values), k) {
			if !inline && len(argv) > 1 {
				argv = argv[1:]
			}
		} else if dir || len(argv) == 2 && (argv[1] == "--help" || argv[1] == "-h") {
			break
		} else {
			dir = true
		}
		argv = argv[1:]
	}
	return argv
}

func option(flag string) string {
	var value string
	switch flag {
	case "--check":
		value = "COMMAND"
	case "--cwd", "--root", "--run-dir", "--parent-run-dir", "--skills", "--worktree":
		value = "DIR"
	case "--target", "--plan", "--context", "--file", "--instructions", "--report", "--settings", "--config", "--question-file":
		value = "FILE"
	case "--why", "--constraint", "--background", "--suggestion", "--reserve-summary", "--summary", "--acceptance", "--reason", "--brief", "--body", "--question", "--objective", "--prompt", "--note", "--unverified", "--deferred", "--next-action", "--decision-needed", "--blocker", "--done":
		value = "TEXT"
	case "--timeout", "--interval", "--stable-seconds", "--no-checks-after", "--review-grace", "--lease-seconds":
		value = "SECONDS"
	case "--days", "--older-than-days", "--limit", "--expected-revision", "--max-attempts", "--seat", "--variant", "--stable-polls", "--max-errors":
		value = "N"
	case "--task-id", "--run-id", "--session-id", "--message", "--expected-assignment", "--coordinator-pane", "--split-pane", "--resume":
		value = "ID"
	case "--split-direction":
		value = "right|down"
	case "--split-ratio":
		value = "RATIO"
	case "--worktree-branch":
		value = "BRANCH"
	case "--task-class":
		value = "CLASS"
	case "--name-prefix":
		value = "PREFIX"
	case "--request-token":
		value = "TOKEN"
	case "--expect":
		value = "HASH"
	case "--worker-json", "--trigger-json":
		value = "JSON"
	case "--fixed":
		value = "COMMIT"
	case "--issue", "--pr-url":
		value = "URL"
	case "--since":
		value = "YYYY-MM-DD"
	case "--base", "--worktree-base":
		value = "REF"
	default:
		value = strings.ToUpper(strings.TrimPrefix(flag, "--"))
	}
	return flag + " " + value
}

// Stop at the forwarding boundary. The agent may have its own help flag.
func WantsHelp(argv []string) bool {
	for _, arg := range argv {
		switch arg {
		case "--":
			return false
		case "--help", "-h":
			return true
		}
	}
	return false
}
