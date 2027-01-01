package memory

import (
	"bufio"
	"cmp"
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
	task := cmp.Or(r.Task, fallback)
	if err != nil || strings.TrimSpace(task) == "" {
		return Candidate{}, false
	}
	return Candidate{Source: source, Task: core.Digest(task), At: at.UTC().Format(time.RFC3339Nano), Category: category}, true
}

// Reject links in the source path, including parent directories.
func directPath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && resolved == path
}

func sourceFile(path string) *os.File {
	if !directPath(path) {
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
		if err := scanSignals(filepath.Join(dir(home), "signals.jsonl"), source, p.key, add); err != nil {
			return nil, err
		}
	}
	for _, repo := range sourceDirs(filepath.Join(core.StateRoot(), "runs")) {
		for _, dir := range sourceDirs(repo) {
			readFindings(dir, p.key, add)
		}
	}
	return out, nil
}

func scanSignals(path, source, repoID string, add func(Candidate)) error {
	f := sourceFile(path)
	if f == nil {
		return nil
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	for line := 1; scan.Scan(); line++ {
		var r sourceRecord
		if json.Unmarshal(scan.Bytes(), &r) != nil || r.RepoID != repoID {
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
	if scan.Err() != nil {
		return errors.New("Cannot scan local signals")
	}
	return nil
}

func readFindings(dir, repoID string, add func(Candidate)) {
	var r struct {
		sourceRecord
		Trigger struct {
			RepoID string `json:"repo_id"`
		} `json:"trigger"`
	}
	if !sourceJSON(filepath.Join(dir, "run.json"), &r) || r.Trigger.RepoID != repoID || r.Kind != "review" || r.Run != filepath.Base(dir) {
		return
	}
	c, ok := r.candidate("review", r.Run, r.Created, "review")
	if !ok {
		return
	}
	var report struct {
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
	}
	if !sourceJSON(filepath.Join(dir, "artifacts", "findings.json"), &report) {
		return
	}
	for idx, finding := range report.Findings {
		if strings.TrimSpace(finding.ID) != "" {
			c.Index = idx + 1
			c.ID = core.Digest(r.Run + "/" + finding.ID)
			add(c)
		}
	}
}

func sourceDirs(path string) []string {
	if !directPath(path) {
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
