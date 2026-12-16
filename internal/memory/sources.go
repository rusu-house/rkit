package memory

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/agent"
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
	RepoID   string `json:"repo_id"`
	Task     string `json:"task_id"`
	Session  string `json:"session"`
	TS       string `json:"ts"`
	Category string `json:"category"`
	Kind     string `json:"kind"`
	Run      string `json:"run_id"`
	Created  string `json:"created_at"`
}

func (r sourceRecord) candidate(source, fallback, ts, category string) (Candidate, bool) {
	at, err := time.Parse(time.RFC3339Nano, ts)
	task := r.Task
	if task == "" {
		task = fallback
	}
	if err != nil || strings.TrimSpace(task) == "" {
		return Candidate{}, false
	}
	return Candidate{Source: source, Task: core.Digest(task), At: at.UTC().Format(time.RFC3339Nano), Category: category}, true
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
	// A directory can be reused. Only the identity saved at capture time
	// can bind a record to the current repository across worktrees.
	p, err := locate(root)
	if err != nil || p.key == "" {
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
	for _, source := range agent.BuiltIn() {
		dir := agent.Lookup(source).Learnings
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
			if json.Unmarshal(scan.Bytes(), &r) != nil || r.RepoID != p.key {
				continue
			}
			switch r.Category {
			case "negation", "redo", "revert", "wrong-target", "missing-command", "build", "lint", "test", "typecheck":
			default:
				continue
			}
			if c, ok := r.candidate(source, r.Session, r.TS, r.Category); ok {
				c.Index = line
				c.ID = core.Digest(strings.Join([]string{source, c.Task, c.At, c.Category}, "/"))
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
			var r struct {
				sourceRecord
				Trigger struct {
					RepoID string `json:"repo_id"`
				} `json:"trigger"`
			}
			if !sourceJSON(filepath.Join(dir, "run.json"), &r) || r.Trigger.RepoID != p.key || r.Kind != "review" || r.Run != filepath.Base(dir) {
				continue
			}
			c, ok := r.candidate("review", r.Run, r.Created, "review")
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
					c.ID = core.Digest(r.Run + "/" + finding.ID)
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
