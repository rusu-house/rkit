// Package memory keeps approved, non-executable advice outside the installed kit.
package memory

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"syscall"
)

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

type project struct{ root, key string }

func localGit(cwd string, argv ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, argv...)...)
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_OPTIONAL_LOCKS=0"}
	b, err := cmd.Output()
	return strings.TrimSuffix(string(b), "\n"), err
}

func locate(cwd string) (project, error) {
	var p project
	top, err := localGit(cwd, "rev-parse", "--show-toplevel")
	if err != nil || !filepath.IsAbs(top) {
		return p, errors.New("expected a local worktree")
	}
	p.root, err = filepath.EvalSymlinks(top)
	if err != nil {
		return p, err
	}
	common, err := localGit(p.root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || !filepath.IsAbs(common) {
		return p, errors.New("missing repository identity")
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return p, err
	}
	st, err := os.Stat(common)
	if err != nil {
		return p, err
	}
	info, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() {
		return p, errors.New("invalid repository identity")
	}
	p.key = digest(fmt.Sprintf("%s/%d/%d", common, info.Dev, info.Ino))
	return p, nil
}

type incident struct {
	Issue    string `json:"issue"`
	Task     string `json:"task_id"`
	At       string `json:"ts"`
	Source   string `json:"source_id"`
	Evidence string `json:"evidence"`
}
type exposure struct {
	Issue    string   `json:"issue"`
	Task     string   `json:"task_id"`
	At       string   `json:"ts"`
	Assessed bool     `json:"assessed"`
	Seconds  *float64 `json:"elapsed_seconds"`
}
type rule struct {
	Path     string `json:"path_hash,omitempty"`
	Failure  string `json:"failure,omitempty"`
	At       string `json:"approved_at"`
	Enabled  bool   `json:"enabled"`
	TextHash string `json:"text_hash"`
}
type state struct {
	Bindings  map[string]string `json:"bindings,omitempty"`
	Rules     map[string]rule   `json:"rules"`
	Ledger    []incident        `json:"ledger"`
	Exposures []exposure        `json:"exposures"`
}

func (p project) store(personal, write bool, fn func(*state) error) error {
	base := core.StateRoot()
	if !filepath.IsAbs(base) {
		return errors.New("expected absolute local state path")
	}
	dir := filepath.Join(base, "memory")
	if dir == p.root || strings.HasPrefix(dir, p.root+string(filepath.Separator)) {
		return errors.New("unsafe memory location")
	}
	if write {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	key := p.key
	if personal {
		key = "preferences"
	}
	path := filepath.Join(dir, key+".json")
	s := state{Rules: map[string]rule{}, Ledger: []incident{}, Exposures: []exposure{}}
	real, err := filepath.EvalSymlinks(dir)
	if os.IsNotExist(err) && !write {
		return fn(&s)
	}
	if err != nil || real != dir || dir == p.root || strings.HasPrefix(dir, p.root+string(filepath.Separator)) {
		return errors.New("unsafe memory location")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("expected private directory")
	}
	if write {
		guard, err := core.Lock(path+".lock", true)
		if err != nil {
			return err
		}
		defer guard.Close()
	}
	if fi, err := os.Lstat(path); err == nil {
		if !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
			return errors.New("unsafe memory file")
		}
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &s) != nil || s.Rules == nil {
			return errors.New("invalid memory data")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := fn(&s); err != nil {
		return err
	}
	if write {
		return core.AtomicJSON(path, s)
	}
	return nil
}
