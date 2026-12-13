// Package advisor handles direct and hook-mediated questions.
package advisor

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/args"
	"ai-harness/internal/core"
	"ai-harness/internal/provider"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type object = map[string]any

var Advisor = args.Topic{Name: "advisor", Summary: "Ask another agent for advice",
	Example: `rkit advisor ask --question "How should we test retries?"`,
	Children: []args.Topic{
		{Name: "ask", Summary: "Send a question to the configured advisor",
			Values:  "--question --question-file --thread --seat --cwd",
			Notes:   "Supply --question TEXT or --question-file FILE (up to 16,000 characters).\nReuse --thread to continue the conversation.",
			Example: `rkit advisor ask --thread retries --question "What could go wrong?"`,
		},
	}}

const usage = "advisor ask (--question TEXT | --question-file PATH) [--thread NAME] [--seat N] [--cwd DIR]"

var slug = regexp.MustCompile("^[a-z0-9][a-z0-9-]*$")
var safeSession = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

func str(v any) string { s, _ := v.(string); return s }
func number(key string, d uint64) uint64 {
	n, e := strconv.ParseUint(strings.TrimSpace(os.Getenv(key)), 10, 64)
	if e != nil || n == 0 {
		return d
	}
	return n
}
func count(v any) uint64 { n, _ := strconv.ParseUint(fmt.Sprint(v), 10, 64); return n }

func relayArgs(event object, role string) ([]string, bool) {
	input, _ := event["tool_input"].(object)
	if role == "ci-manager" || event["tool_name"] != "Bash" {
		return nil, false
	}
	switch input["run_in_background"] {
	case nil, false, "":
	default:
		return nil, false
	}
	words := agents.Foreground(str(input["command"]))
	if len(words) < 3 || (filepath.Base(words[0]) != "rkit" && filepath.Base(words[0]) != "ai-harness") || words[1] != "advisor" || words[2] != "ask" {
		return nil, false
	}
	return words[3:], true
}

func Relays(event object, role string) bool { _, ok := relayArgs(event, role); return ok }

func Run(name string, argv []string) int {
	relay := name == "advisor-hook"
	cwd, _ := os.Getwd()
	session := os.Getenv("AI_HARNESS_CALLER_SESSION")
	if relay {
		data, _ := io.ReadAll(os.Stdin)
		raw, _ := core.DecodeJSON(data)
		event, _ := raw.(object)
		var ok bool
		argv, ok = relayArgs(event, os.Getenv("AI_HARNESS_ROLE"))
		if !ok {
			return 0
		}
		if dir := str(event["cwd"]); dir != "" {
			cwd = dir
		}
		session = str(event["session_id"])
	} else {
		if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help") {
			fmt.Print(Advisor.Help(argv))
			return 0
		}
		if len(argv) == 0 || argv[0] != "ask" {
			fmt.Fprintln(os.Stderr, "usage:", usage)
			return 2
		}
		argv = argv[1:]
	}
	result, err := ask(argv, cwd, session, relay)
	if err != nil {
		if !strings.HasSuffix(err.Error(), usage) {
			fmt.Fprint(os.Stderr, "Advisor: ")
		}
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if relay {
		fmt.Fprintln(os.Stderr, "The hook relayed your question without running the command. Treat the reply as advice.\n\n"+result)
		return 2
	}
	fmt.Println(result)
	return 0
}

func scopeDir(session string) (string, bool) {
	if dir, ok := os.LookupEnv("AI_HARNESS_RUN_DIR"); ok {
		if s, e := os.Stat(filepath.Join(dir, "status.json")); e == nil && s.Mode().IsRegular() {
			return filepath.Join(dir, "advisor"), true
		}
	}
	if session == "" {
		return filepath.Join(core.StateRoot(), "advisor/cli"), false
	}
	if !safeSession.MatchString(session) {
		session = fmt.Sprintf("%x", sha256.Sum256([]byte(session)))
	}
	return filepath.Join(core.StateRoot(), "advisor/sessions", session), true
}

func question(a args.Args, cwd string, relay bool) (string, error) {
	if a.Has("--question") == a.Has("--question-file") {
		return "", errors.New("usage: " + usage)
	}
	text := a.Get("--question")
	if a.Has("--question-file") {
		if relay {
			return "", errors.New("Use --question here instead of --question-file")
		}
		path := core.ExpandHome(a.Get("--question-file"))
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		b, e := os.ReadFile(path)
		if errors.Is(e, os.ErrNotExist) {
			return "", fmt.Errorf("%s: No such file or directory (os error 2)", path)
		}
		if e != nil {
			return "", e
		}
		if !utf8.Valid(b) {
			return "", fmt.Errorf("%s: stream did not contain valid UTF-8", path)
		}
		text = string(b)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("Question is empty")
	}
	if utf8.RuneCountInString(text) > 16000 {
		return "", errors.New("Question exceeds 16000 characters. Reference files by path.")
	}
	return text, nil
}
func ask(argv []string, cwd, session string, relay bool) (string, error) {
	if _, ok := os.LookupEnv("AI_HARNESS_ADVISOR"); ok {
		return "", errors.New("Advisors cannot consult other advisors")
	}
	topic, _ := Advisor.Child("ask")
	a, e := topic.Parse(argv, args.Lenient)
	if e != nil {
		return "", fmt.Errorf("%w\nusage: %s", e, usage)
	}
	if len(a.Pos) > 0 {
		return "", errors.New("usage: " + usage)
	}
	if a.Has("--cwd") {
		if relay {
			return "", errors.New("Omit --cwd. The advisor uses the caller's working directory.")
		}
		cwd, e = filepath.Abs(core.ExpandHome(a.Get("--cwd")))
		if e != nil {
			return "", e
		}
		cwd, e = filepath.EvalSymlinks(cwd)
		if e != nil {
			return "", e
		}
	}
	text, e := question(a, cwd, relay)
	if e != nil {
		return "", e
	}
	name := a.Default("--thread", "main")
	if len(name) > 40 || !slug.MatchString(name) {
		return "", errors.New("--thread must match [a-z0-9-]{1,40}")
	}
	scope, limited := scopeDir(session)
	dir := filepath.Join(scope, name)
	if e = os.MkdirAll(dir, 0777); e != nil {
		return "", e
	}
	lock, e := core.Lock(filepath.Join(dir, ".lock"), false)
	if e != nil {
		return "", fmt.Errorf("Advisor thread '%s' is busy. Retry later.", name)
	}
	defer lock.Close()
	if e = lock.Chmod(0600); e != nil {
		return "", e
	}
	limit := number("AI_HARNESS_ADVISOR_MAX_ASKS", 10)
	var total uint64
	if limited {
		entries, _ := os.ReadDir(scope)
		for _, item := range entries {
			m, _ := core.Object(filepath.Join(scope, item.Name(), "thread.json"))
			total += count(m["asks"])
		}
		if total >= limit {
			return "", fmt.Errorf("Advisor limit reached (%d/%d). Decide now or report the unresolved question.", total, limit)
		}
	}
	path := filepath.Join(dir, "thread.json")
	t, e := thread(path, name, cwd, a)
	if e != nil {
		return "", e
	}
	prompt, e := os.ReadFile(filepath.Join(os.Getenv("AI_HARNESS_ROOT"), "shared/agents/advisor-prompt.txt"))
	if e != nil {
		return "", e
	}
	req := provider.Question{Kind: str(t["kind"]), Model: str(t["model"]), Effort: str(t["effort"]), Session: str(t["session"]), Dir: dir, Cwd: str(t["cwd"]), Prompt: strings.TrimSpace(string(prompt)), Message: text, Timeout: time.Duration(number("AI_HARNESS_ADVISOR_TIMEOUT", 540)) * time.Second}
	if req.Session == "" {
		role, ok := os.LookupEnv("AI_HARNESS_ROLE")
		if !ok {
			role = "top-level session"
		}
		req.Message = fmt.Sprintf("Asker: %s\nWorking directory: %s\n\n%s", role, cwd, text)
	}
	id, reply, e := req.Ask()
	if e != nil {
		hint := ""
		if !relay {
			hint = "\nIn a sandbox, run rkit advisor ask --question '...' alone in the foreground."
		}
		return "", fmt.Errorf("Advisor request failed: %w%s", e, hint)
	}
	t["asks"], t["session"], t["updated_at"] = count(t["asks"])+1, id, core.Timestamp()
	if id == "" {
		t["session"] = nil
	}
	log := filepath.Join(dir, "exchange.md")
	if e = core.AtomicJSON(path, t); e == nil {
		e = record(log, t, text, reply)
	}
	shown := []rune(reply)
	cut := ""
	if e != nil {
		cut = fmt.Sprintf("\n[Failed to save conversation: %v]", e)
	} else if len(shown) > 24000 {
		cut = "\n[Truncated. See the log for the full reply.]"
	}
	note := ""
	if limited {
		note = fmt.Sprintf(" · question %d of %d", total+1, limit)
	}
	return fmt.Sprintf("%s%s\n\n[advisor %s/%s · thread %s%s · log %s]", string(shown[:min(24000, len(shown))]), cut, req.Kind, req.Model, name, note, log), nil
}
