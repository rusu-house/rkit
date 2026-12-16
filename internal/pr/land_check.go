package pr

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/shell"
	"rkit/internal/worker"
)

type workspace struct {
	dir, tree, tmp, admin string
}

// Keep the suffix short enough for Unix sockets under macOS TMPDIR.
func scratchDir() (string, error) {
	parent, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return "", err
	}
	for {
		var buf [5]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		path := filepath.Join(parent, "ahl-"+base64.RawURLEncoding.EncodeToString(buf[:])[:6])
		err := os.Mkdir(path, 0777)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("Cannot create temporary directory: %w", err)
		}
		return path, nil
	}
}

func (l landing) checkout(attempt int) (workspace, error) {
	id := fmt.Sprintf("%s-%s-%d", time.Now().UTC().Format("20060102T150405"), core.Clip(l.head, 12), attempt)
	dir := filepath.Join(l.ledger, "land", id)
	w := workspace{dir: dir, tree: filepath.Join(dir, "tree")}
	if err := os.MkdirAll(dir, 0777); err != nil {
		return w, err
	}
	tmp, err := scratchDir()
	if err != nil {
		os.Remove(dir)
		return w, err
	}
	w.tmp = tmp
	if _, err := landGit(l.cwd, "worktree", "add", "--detach", "--quiet", w.tree, l.head); err != nil {
		os.RemoveAll(tmp)
		os.Remove(dir)
		return w, err
	}
	admin, err := landGit(w.tree, "rev-parse", "--absolute-git-dir")
	if err != nil {
		w.close()
		return w, err
	}
	if filepath.Dir(admin) == filepath.Join(l.common, "worktrees") {
		w.admin = admin
	}
	return w, nil
}

// A check can rewrite .git. Remove only the directories captured before it ran.
func (w workspace) close() {
	os.RemoveAll(w.tree)
	os.RemoveAll(w.tmp)
	if w.admin != "" {
		os.RemoveAll(w.admin)
	}
}

func (w workspace) settings() object {
	return object{
		"network": object{"allowedDomains": []string{}, "deniedDomains": []string{}},
		"filesystem": object{
			"denyRead":   append(worker.SecretPaths(), "~/.npm/_logs"),
			"allowRead":  []string{},
			"allowWrite": []string{w.tree, w.tmp},
			"denyWrite":  []string{},
		},
	}
}

func checkEnv(tmp string) []string {
	env := []string{
		"CARGO_NET_OFFLINE=true", "GIT_TERMINAL_PROMPT=0", "TMPDIR=" + tmp,
		"CLAUDE_CODE_TMPDIR=" + tmp, "GOCACHE=" + filepath.Join(tmp, "go-build"),
	}
	for _, key := range []string{
		"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE",
		"TERM", "CARGO_HOME", "RUSTUP_HOME", "RUSTUP_TOOLCHAIN", "RKIT_INTERNAL_PATTERNS",
	} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func (w workspace) check(checks []run.DeliveryCheck, unchanged func() error) error {
	if _, err := exec.LookPath("srt"); err != nil {
		return errors.New("Missing srt. Run npm install -g @anthropic-ai/sandbox-runtime before landing.")
	}
	env := checkEnv(w.tmp)
	settings := filepath.Join(w.dir, "srt-settings.json")
	if err := core.AtomicJSON(settings, w.settings()); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(w.dir, "check.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	for _, check := range checks {
		check.Announce()
		// srt runs a shell. Pass the same words that ship runs without one.
		words, _ := shell.Words(check.Command)
		for i, word := range words {
			words[i] = shell.Quote(word)
		}
		cmd := exec.Command("srt", "--settings", settings, "-c", strings.Join(words, " "))
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = w.tree, env, log, log
		err := cmd.Run()
		if _, failed := err.(*exec.ExitError); failed {
			return fmt.Errorf("Sandbox check failed: %s. Log: %s", check.Command, log.Name())
		}
		if err == nil {
			err = unchanged()
		}
		if err != nil {
			return err
		}
	}
	return nil
}
