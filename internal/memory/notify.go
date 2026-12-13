package memory

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
)

// Notify records a pending encounter even without a terminal. Only fixed
// identifiers separately approved for agent use can leave this package.
func Notify(cwd, path, failure, task string) []string {
	if os.Getenv("RKIT_RUN_DIR") != "" || os.Getenv("RKIT_ADVISOR") != "" || os.Getenv("RKIT_ROLE") != "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(core.StateRoot(), "memory")); err != nil {
		return nil
	}
	var out io.Writer
	if terminal, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		defer terminal.Close()
		out = terminal
	}
	return notify(out, cwd, path, failure, task)
}

func notify(out io.Writer, cwd, path, failure, task string) []string {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	p, err := locate(cwd)
	if err != nil {
		return nil
	}
	var file string
	if path != "" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil
		}
		file, err = filepath.Rel(p.root, abs)
		if err != nil || !filepath.IsLocal(file) || strings.Contains(file, "\x00") {
			return nil
		}
	} else if failure == "" {
		return nil
	}
	matches := p.encounter(failure, file, task)
	ids := agentIDs(matches)
	if out == nil {
		return ids
	}
	prefs, _ := p.matchingRules(true, failure, file)
	for _, set := range []map[string]rule{matches, prefs} {
		for id := range set {
			fmt.Fprintln(out, "rkit ·", advice[id])
		}
	}
	return ids
}

// AgentIssue restricts hook output to the built-in repository vocabulary.
func AgentIssue(id string) bool { return id != "prefer-tests" && advice[id] != "" }
