package memory

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/adapter"
	"rkit/internal/core"
	"strings"
	"syscall"
	"time"
)

// Candidate is an unverified reference. Never copy an excerpt, command,
// finding summary, location or other free-form text to the shared store.
type Candidate struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Source   string `json:"source"`
	Task     string `json:"task_id"`
	At       string `json:"ts"`
	Category string `json:"category"`
}

type sourceRecord struct {
	CWD      string `json:"cwd"`
	Task     string `json:"task_id"`
	Session  string `json:"session"`
	TS       string `json:"ts"`
	Category string `json:"category"`
	Kind     string `json:"kind"`
	Run      string `json:"run_id"`
	Created  string `json:"created_at"`
}

func (r sourceRecord) candidate(root, source, fallback, ts, category string) (Candidate, bool) {
	// Do not infer scope from a directory prefix, old session ID or remote.
	if r.CWD != root {
		return Candidate{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	task := r.Task
	if task == "" {
		task = fallback
	}
	if err != nil || strings.TrimSpace(task) == "" {
		return Candidate{}, false
	}
	return Candidate{Source: source, Task: digest(task), At: at.UTC().Format(time.RFC3339Nano), Category: category}, true
}

// Only inspect ordinary files reached without following symbolic links.
func sourceFile(path string) *os.File {
	if !filepath.IsAbs(path) {
		return nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil
	}
	return f
}

func sourceJSON(path string, dst any) bool {
	f := sourceFile(path)
	if f == nil {
		return false
	}
	defer f.Close()
	const limit = 8 << 20
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	return err == nil && len(b) <= limit && json.Unmarshal(b, dst) == nil
}

func candidates(root string) ([]Candidate, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root || !filepath.IsAbs(root) {
		return nil, errors.New("Cannot establish repository scope")
	}
	out := []Candidate{}
	seen := map[string]bool{}
	add := func(c Candidate) {
		if !seen[c.ID] {
			out = append(out, c)
			seen[c.ID] = true
		}
	}

	home := os.Getenv("HOME")
	for _, source := range []string{adapter.Codex, adapter.Claude} {
		dir := adapter.Lookup(source).Learnings
		if dir == nil || !filepath.IsAbs(home) {
			continue
		}
		f := sourceFile(filepath.Join(dir(home), "signals.jsonl"))
		if f == nil {
			continue
		}
		scan := bufio.NewScanner(f)
		for line := 1; scan.Scan(); line++ {
			var r sourceRecord
			if json.Unmarshal(scan.Bytes(), &r) != nil {
				continue
			}
			switch r.Category {
			case "negation", "redo", "revert", "wrong-target", "missing-command", "build", "lint", "test", "typecheck":
			default:
				continue
			}
			if c, ok := r.candidate(root, source, r.Session, r.TS, r.Category); ok {
				c.Index = line
				c.ID = digest(strings.Join([]string{source, c.Task, c.At, c.Category}, "/"))
				add(c)
			}
		}
		f.Close()
		if scan.Err() != nil {
			return nil, errors.New("Cannot scan local signals")
		}
	}

	runs := filepath.Join(core.StateRoot(), "runs")
	for _, repo := range sourceDirs(runs) {
		for _, dir := range sourceDirs(repo) {
			var r sourceRecord
			if !sourceJSON(filepath.Join(dir, "run.json"), &r) || r.Kind != "review" || r.Run != filepath.Base(dir) {
				continue
			}
			c, ok := r.candidate(root, "review", r.Run, r.Created, "review")
			if !ok {
				continue
			}
			var report struct {
				Findings []struct {
					ID string `json:"id"`
				} `json:"findings"`
			}
			if !sourceJSON(filepath.Join(dir, "artifacts", "findings.json"), &report) {
				continue
			}
			for idx, finding := range report.Findings {
				if strings.TrimSpace(finding.ID) != "" {
					c.Index = idx + 1
					c.ID = digest(r.Run + "/" + finding.ID)
					add(c)
				}
			}
		}
	}
	return out, nil
}

func sourceDirs(path string) []string {
	if !filepath.IsAbs(path) {
		return nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return nil
	}
	var dirs []string
	entries, _ := os.ReadDir(path)
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(path, entry.Name()))
		}
	}
	return dirs
}
