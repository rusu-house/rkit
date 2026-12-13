// Package dispatch assigns durable runs to verified Herdr terminals.
package dispatch

import (
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type object = map[string]any
type options = map[string][]string
type bindings = map[string]string

func obj(v any) object  { m, _ := v.(object); return m }
func array(v any) []any { a, _ := v.([]any); return a }
func str(v any) string  { s, _ := v.(string); return s }
func num(v any) int64   { n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64); return n }
func truth(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case object:
		return len(x) > 0
	case json.Number, int64, int:
		return num(v) != 0
	}
	return true
}
func fallback(v any, d string) string {
	if s := str(v); s != "" {
		return s
	}
	return d
}
func has(s string, values ...string) bool { return slices.Contains(values, s) }
func compact(v any) string {
	data, _ := core.EncodeJSON(v, false)
	return strings.TrimSpace(string(data))
}
func sha(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func emit(v any, pretty bool) int {
	data, err := core.EncodeJSON(v, pretty)
	if err != nil {
		return fail(2, err)
	}
	os.Stdout.Write(data)
	return 0
}
func fail(code int, reason any) int     { fmt.Fprintln(os.Stderr, reason); return code }
func status(dir string) (object, error) { return core.Object(filepath.Join(dir, "status.json")) }
func spec(dir string) (object, error)   { return core.Object(filepath.Join(dir, "run.json")) }
func regular(p string) bool             { info, err := os.Stat(p); return err == nil && info.Mode().IsRegular() }
func folder(p string) bool              { info, err := os.Stat(p); return err == nil && info.IsDir() }

// Resolve links before processing "..", even if a later component is
// missing. A dangling symlink is not a safe path for a future checkout.
func absolute(path string) (string, error) {
	raw := path
	if home, ok := os.LookupEnv("HOME"); ok && (raw == "~" || strings.HasPrefix(raw, "~/")) {
		raw = home + raw[1:]
	}
	if !filepath.IsAbs(raw) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		raw = cwd + "/" + raw
	}
	resolved := "/"
	for _, name := range strings.Split(raw, "/") {
		if name == "" || name == "." {
			continue
		}
		resolved = filepath.Join(resolved, name)
		if name == ".." {
			continue
		}
		info, err := os.Lstat(resolved)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			resolved, err = filepath.EvalSymlinks(resolved)
		}
		if err != nil {
			var pe *os.PathError
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return "", fmt.Errorf("%s: %w", path, err)
		}
	}
	return resolved, nil
}
func lock(path string, wait time.Duration) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	end := time.Now().Add(wait)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(end) {
			f.Close()
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func poll(interval time.Duration) {
	scale, _ := strconv.ParseFloat(strings.TrimSpace(os.Getenv("AI_HARNESS_POLL_SCALE")), 64)
	if scale > 0 && scale <= 1 {
		interval = time.Duration(float64(interval) * scale)
	}
	time.Sleep(interval)
}
func herdr(argv ...string) (object, error) {
	result, err := origin.Herdr(argv...)
	return obj(result["result"]), err
}
func get(kind, target string) (object, error) {
	row, err := herdr(kind, "get", target)
	return obj(row[kind]), err
}
func command(ctx context.Context, cmd *exec.Cmd) (string, error) {
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s timed out", cmd.Args[0])
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		for _, s := range [][]byte{exit.Stderr, data} {
			if msg := strings.TrimSpace(string(s)); msg != "" {
				return "", errors.New(msg)
			}
		}
	}
	return string(data), err
}

func recordedTerminal(worker object) string {
	return fallback(worker["terminal_id"], str(obj(worker["preview_binding"])["terminal_id"]))
}
func quote(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, "\n\t |&;<>()$`\\\"'*?[#~=%") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
func minutes(name string, fallback, high int) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil {
		return fallback
	}
	return min(high, max(0, n))
}

func count(name string, d, floor int) int {
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil {
		return d
	}
	return max(n, floor)
}
func lookup(items []any, key string, id any) (string, object) {
	if items == nil {
		return "unknown", nil
	}
	for _, item := range items {
		if str(obj(item)[key]) == str(id) {
			return "present", obj(item)
		}
	}
	return "absent", nil
}
func paneTerminal(id string) (string, error) {
	pane, err := get("pane", id)
	if err != nil {
		return "", err
	}
	if pane["pane_id"] != id {
		return "", errors.New("Worker pane no longer exists")
	}
	return str(pane["terminal_id"]), nil
}
func validateTerminal(worker object) (string, error) {
	observed, err := paneTerminal(str(worker["pane_id"]))
	if err != nil {
		return "", err
	}
	expected := recordedTerminal(worker)
	if observed == "" || expected != "" && expected != observed {
		return "", errors.New("Worker pane terminal changed")
	}
	return observed, nil
}

var errShellBusy = errors.New("Shell not ready")

func waitShell(id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		row, err := herdr("pane", "process-info", "--pane", id)
		if err != nil {
			return err
		}
		info := obj(row["process_info"])
		if truth(info["shell_pid"]) && info["foreground_process_group_id"] == info["shell_pid"] {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w in pane %s. Foreground process: %s", errShellBusy, id, compact(info["foreground_processes"]))
		}
		time.Sleep(200 * time.Millisecond)
	}
}
func startAgent(name, kind, pane string, argv []string, terminal string) error {
	deadline := time.Now().Add(10 * time.Second)
	args := append([]string{"agent", "start", name, "--kind", kind, "--pane", pane, "--"}, argv...)
	for {
		_, err := herdr(args...)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || !strings.Contains(err.Error(), "agent_pane_busy") && !strings.Contains(err.Error(), "agent_start_input_failed") {
			return err
		}
		poll(500 * time.Millisecond)
		if terminal != "" {
			now, err := paneTerminal(pane)
			if err != nil {
				return err
			}
			if now != terminal {
				return errors.New("Worker pane terminal changed")
			}
		}
	}
}
func envArgs(env bindings) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	args := []string{"--env", "DISABLE_AUTO_UPDATE=true"}
	for _, k := range keys {
		args = append(args, "--env", k+"="+env[k])
	}
	return append(args, "--no-focus")
}
func createTab(workspace, label, cwd string, env bindings) (object, error) {
	args := []string{"tab", "create", "--workspace", workspace, "--cwd", cwd, "--label", label}
	return herdr(append(args, envArgs(env)...)...)
}
