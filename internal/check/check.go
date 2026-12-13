// Package check runs development checks independently of the distributed CLI.
package check

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"ai-harness/internal/core"
)

type runner struct {
	root        string
	out, stderr io.Writer
	writeErr    error
}

type output struct {
	io.Writer
	err error
}

func (w *output) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.Writer.Write(data)
	if err != nil {
		w.err = fmt.Errorf("Cannot write stdout: %w", err)
	}
	return n, w.err
}

func (r *runner) print(w io.Writer, format string, args ...any) {
	if r.writeErr != nil {
		return
	}
	if _, err := fmt.Fprintf(w, format+"\n", args...); err != nil {
		r.writeErr = err
	}
}

type outcome string

const (
	pass   outcome = "pass"
	fail   outcome = "fail"
	notRun outcome = "not-run"
)

func Run(root string, args []string, stdout, stderr io.Writer) int {
	out := output{Writer: stdout}
	r := runner{root: root, out: &out, stderr: stderr}
	result, err := r.execute(args)
	if out.err != nil {
		fmt.Fprintln(stderr, out.err)
		return 1
	}
	if result == "" && err == nil {
		help := len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
		dest := stderr
		if help {
			dest = &out
		}
		r.print(dest, "Usage: go run ./cmd/check <command>")
		r.print(dest, "  check | check-code | check-boundary [--list | --verbose]")
		for _, s := range r.steps("") {
			r.print(dest, "  %-24s %s", s.name, s.description)
		}
		if r.writeErr != nil {
			return 1
		}
		if help {
			return 0
		}
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if result == fail || r.writeErr != nil {
		return 1
	}
	return 0
}

func (r *runner) json() (outcome, error) {
	for _, file := range []string{"claude/settings.json", "claude/hooks/hooks.json", ".claude-plugin/plugin.json", ".claude-plugin/marketplace.json"} {
		r.print(r.out, "checking %s", file)
		if _, err := core.ReadJSON(filepath.Join(r.root, file)); err != nil {
			return fail, fmt.Errorf("Cannot parse %s as JSON: %w", file, err)
		}
	}
	return pass, nil
}

func (r *runner) gitleaks(span string) (outcome, error) {
	cmd := exec.Command("gitleaks", "git", "--redact", "--log-opts=-m "+span, ".")
	cmd.Dir, cmd.Stdout, cmd.Stderr = r.root, r.out, r.stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fail, errors.New("gitleaks not found. Install it and retry.")
		}
		if _, ok := err.(*exec.ExitError); ok {
			return fail, nil
		}
		return fail, fmt.Errorf("Cannot start gitleaks: %w", err)
	}
	return pass, nil
}

var shellWord = regexp.MustCompile("^[A-Za-z0-9_@%+=:,./-]+$")

func quote(word string) string {
	if shellWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", "'\\''") + "'"
}

func (r *runner) report(out io.Writer, steps []step) {
	path := filepath.Join(r.root, "target", "xtask", "check-times.json")
	times, _ := core.Object(path)
	if times == nil {
		times = map[string]any{}
	}
	r.print(out, "\nCheck results:")
	for _, s := range steps {
		if s.result == notRun {
			r.print(out, "  %-8s %s", s.result, s.name)
			continue
		}
		now := math.Round(10*s.took.Seconds()) / 10
		detail := fmt.Sprintf("%.1fs", now)
		if n, ok := times[s.name].(json.Number); ok {
			if secs, err := n.Float64(); err == nil {
				previous := math.Round(10*secs) / 10
				detail += fmt.Sprintf(" (previous %.1fs, %+.1fs)", previous, now-previous)
			}
		}
		r.print(out, "  %-8s %-16s %s", s.result, s.name, detail)
		if s.result == pass {
			times[s.name] = math.Round(1000*s.took.Seconds()) / 1000
		}
	}
	if err := core.AtomicJSON(path, times); err != nil {
		r.print(r.stderr, "Cannot save check timings: %v", err)
	}
}
