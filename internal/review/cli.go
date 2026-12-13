package review

import (
	"errors"
	"fmt"
	"os"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/worker"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

var usage = strings.TrimSpace(ReviewCLI.Help(nil))

type refusal string

func (e refusal) Error() string                 { return string(e) }
func refuse(format string, values ...any) error { return refusal(fmt.Sprintf(format, values...)) }
func emit(v any, pretty bool) {
	data, _ := core.EncodeJSON(v, pretty)
	os.Stdout.Write(data)
}
func executable() string {
	exe, e := os.Executable()
	if e != nil {
		return "rkit"
	}
	return exe
}
func quote(s string) string { return worker.Quote(s) }
func readText(path string) (string, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return "", errors.New("No such file or directory (os error 2)")
	}
	if errors.Is(e, syscall.EISDIR) {
		return "", errors.New("Is a directory (os error 21)")
	}
	if os.IsPermission(e) {
		return "", errors.New("Permission denied (os error 13)")
	}
	if e != nil {
		return "", e
	}
	if !utf8.Valid(b) {
		return "", errors.New("stream did not contain valid UTF-8")
	}
	return string(b), nil
}

func parse(command string, argv []string) (args.Args, error) {
	topic, ok := ReviewCLI.Child(command)
	if !ok {
		return args.Args{}, errors.New(usage)
	}
	a, e := topic.Parse(argv, args.Argparse)
	if e != nil {
		return a, e
	}
	switch command {
	case "start", "assess":
		if len(a.Pos) != 0 {
			return a, errors.New("Unexpected positional arguments")
		}
	case "dispose":
		if len(a.Pos) < 2 {
			return a, errors.New("Usage: rkit review dispose DIR ID... (--fixed COMMIT | --deferred REASON | --issue URL)")
		}
		return a, a.Exclusive("--fixed", "--deferred", "--issue")
	case "finish", "rereview", "pending", "retry":
		if len(a.Pos) != 1 {
			return a, errors.New("Expected one positional argument")
		}
		if command == "finish" {
			if err := topic.CheckRequired(a); err != nil {
				return a, err
			}
			return a, a.Exclusive("--file", "--from-pane")
		}
	}
	if a.Has("--over-limit") && strings.TrimSpace(a.Get("--over-limit")) == "" {
		return a, errors.New("Use --over-limit to record the user's decision to continue")
	}
	return a, nil
}

func Run(name string, argv []string) int {
	if name == "review" && len(argv) == 0 {
		fmt.Print(ReviewCLI.Help(argv))
		return 0
	}
	if name != "review-gate" && name != "review" {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if len(argv) == 0 {
		return hook()
	}
	if slices.Contains(argv, "--help") || slices.Contains(argv, "-h") {
		fmt.Print(ReviewCLI.Help(argv))
		return 0
	}
	cmd := argv[0]
	if cmd == "fingerprint" {
		return fingerprint(argv[1:])
	}
	a, err := parse(cmd, argv[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	err = execute(cmd, a)
	if err == nil {
		return 0
	}
	if cmd == "assess" && err.Error() != "" {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if _, ok := err.(refusal); !ok {
		fmt.Fprintln(os.Stderr, "Review failed:", core.Sanitize(err.Error(), 500))
	} else if err.Error() != "" {
		fmt.Fprintln(os.Stderr, err)
	}
	return 1
}

func execute(cmd string, a args.Args) error {
	switch cmd {
	case "start":
		return start(a)
	case "assess":
		d, err := diffRange(a, true)
		if err != nil {
			return err
		}
		human, err := Assess(d.cwd, d.target, d.head)
		if err != nil {
			return err
		}
		emit(object{"base_sha": d.fork, "head": d.head, "target": d.target, "human_review": human, "recommendations": recommendations(human, singleSeat(d, human))}, false)
		if human["required"] == true {
			return refusal("")
		}
		return nil
	case "stats":
		return stats(a)
	case "findings":
		if a.Has("--report") {
			text, e := readText(a.Get("--report"))
			if e != nil {
				return e
			}
			emit(parseReport(text, "", 1), true)
			return nil
		}
		if len(a.Pos) != 1 {
			return errors.New("Expected one positional argument")
		}
	}
	r := load(run.Resolve(core.ExpandHome(a.Pos[0])))
	if cmd == "finish" {
		return r.finish(a)
	}
	if r.trigger["type"] != "local.review" || r.execution() {
		return fmt.Errorf("Not a review parent session: %s", r.dir)
	}
	switch cmd {
	case "pending", "retry":
		return r.pending(cmd == "retry")
	case "dispose":
		return r.dispose(a)
	case "rereview":
		return r.rereview(a)
	}
	l := r.build()
	if a.Has("--markdown") {
		fmt.Println(l.table(""))
	} else {
		emit(l, true)
	}
	return nil
}

func (r reviewRun) execution() bool {
	return str(r.spec["mode"]) == "" || r.spec["mode"] == "execution"
}
