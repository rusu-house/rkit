// Package origin binds a conversation to a verified Herdr terminal.
// Pane IDs may be reused, so every authorization rechecks the terminal ID.
package origin

import (
	"ai-harness/internal/core"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type object = map[string]any

func obj(v any) object      { m, _ := v.(object); return m }
func str(v any) string      { s, _ := v.(string); return s }
func CallerSession() string { return core.CallerSession() }

func IsCoordinator() bool {
	for _, key := range []string{"AI_HARNESS_ROLE", "AI_HARNESS_RUN_DIR", "AI_HARNESS_ADVISOR"} {
		if _, set := os.LookupEnv(key); set {
			return false
		}
	}
	return true
}

var errHerdrAccess = errors.New("Herdr access denied. Request approval for this command.")

func output(timeout time.Duration, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s timed out", program)
	}
	if err == nil {
		return out, nil
	}
	coordinator := IsCoordinator() && CallerSession() != ""
	if coordinator && errors.Is(err, syscall.EPERM) {
		return nil, errHerdrAccess
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		for _, data := range [][]byte{exit.Stderr, out} {
			if s := strings.TrimSpace(string(data)); s != "" {
				if coordinator && program == "herdr" && strings.HasPrefix(s, "Error: Os {") && strings.Contains(s, "kind: PermissionDenied,") {
					return nil, errHerdrAccess
				}
				return nil, errors.New(s)
			}
		}
		return nil, fmt.Errorf("%s failed (exit status: %d)", strings.Join(cmd.Args, " "), exit.ExitCode())
	}
	return out, err
}
func herdr(timeout time.Duration, args ...string) (object, error) {
	data, err := output(timeout, "herdr", args...)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return object{}, nil
	}
	v, err := core.DecodeJSON(data)
	if err != nil {
		return nil, fmt.Errorf("herdr %s returned unparsable output: %w", strings.Fields(strings.Join(append(args, "-"), " "))[0], err)
	}
	return obj(v), nil
}
func Herdr(args ...string) (object, error) { return herdr(15*time.Second, args...) }

func CoordinatorIdentity(pane string) (object, error) {
	v, err := Herdr("pane", "get", pane)
	if err != nil {
		return nil, err
	}
	found := obj(obj(v["result"])["pane"])
	id := object{}
	for _, k := range []string{"pane_id", "tab_id", "workspace_id", "terminal_id"} {
		id[k] = str(found[k])
	}
	if id["pane_id"] != pane || pane == "" || id["tab_id"] == "" || id["workspace_id"] == "" {
		return nil, fmt.Errorf("Cannot verify Herdr pane %s", pane)
	}
	return id, nil
}
func SameTerminal(left, right object) bool {
	return str(left["terminal_id"]) != "" && left["terminal_id"] == right["terminal_id"]
}
func livePanes() ([]any, error) {
	v, err := Herdr("pane", "list")
	if err != nil {
		return nil, err
	}
	panes, ok := obj(v["result"])["panes"].([]any)
	if !ok {
		return nil, errors.New("Cannot list Herdr terminals")
	}
	return panes, nil
}

func LaunchTerminal() (object, error) {
	data, err := output(5*time.Second, "ps", "-A", "-o", "pid=,ppid=")
	if err != nil {
		return nil, err
	}
	parents := map[int]int{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		if e1 == nil && e2 == nil {
			parents[pid] = parent
		}
	}
	ancestor := map[int]bool{}
	for pid := os.Getpid(); pid > 1 && !ancestor[pid]; pid = parents[pid] {
		ancestor[pid] = true
	}
	known := func(v any) bool {
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		pid, err := strconv.Atoi(n.String())
		return err == nil && ancestor[pid]
	}
	owns := func(pane string) bool {
		v, err := herdr(2*time.Second, "pane", "process-info", "--pane", pane)
		if err != nil {
			return false
		}
		info := obj(obj(v["result"])["process_info"])
		if known(info["shell_pid"]) {
			return true
		}
		processes, _ := info["foreground_processes"].([]any)
		for _, p := range processes {
			if known(obj(p)["pid"]) {
				return true
			}
		}
		return false
	}
	verify := func(pane string) (object, error) {
		id, err := CoordinatorIdentity(pane)
		if err != nil {
			return nil, err
		}
		if id["terminal_id"] == "" || !owns(pane) {
			return nil, errors.New("Cannot verify Herdr terminal identity")
		}
		return id, nil
	}
	hint := os.Getenv("HERDR_PANE_ID")
	if hint != "" && owns(hint) {
		if id, err := verify(hint); err == nil {
			return id, nil
		}
	}
	panes, err := livePanes()
	if err != nil {
		return nil, err
	}
	var matches []string
	for _, p := range panes {
		if pane := str(obj(p)["pane_id"]); pane != "" && pane != hint && owns(pane) {
			matches = append(matches, pane)
		}
	}
	if len(matches) != 1 {
		return nil, errors.New("Cannot identify the calling Herdr terminal")
	}
	return verify(matches[0])
}

func key(session string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(session))) }
func receipt(session string) string {
	return filepath.Join(core.StateRoot(), "herdr-sessions", key(session)+".json")
}
func registered(session string) (object, error) {
	data, err := core.ReadJSON(receipt(session))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if obj(data)["explicit"] != true {
		return nil, nil
	}
	return obj(data), nil
}
func SessionIsRegistered(session string) bool {
	v, err := registered(session)
	return err == nil && v != nil
}
func HasSessionBinding() bool { s := CallerSession(); return s != "" && SessionIsRegistered(s) }

func RegisterLaunch(session, launch string) error {
	if strings.TrimSpace(session) == "" {
		return errors.New("Missing session ID")
	}
	data, err := core.DecodeJSON([]byte(launch))
	if err != nil {
		return err
	}
	_, err = register(session, obj(data))
	return err
}
func Bind(session string) (object, error) {
	if os.Getenv("HERDR_ENV") != "1" || strings.TrimSpace(session) == "" {
		return nil, errors.New("Run session bind <session-id> in the Herdr pane shell")
	}
	id, err := LaunchTerminal()
	if err != nil {
		return nil, err
	}
	return register(session, id)
}

// One snapshot must show both the old terminal's absence and the replacement.
func verifyReplacement(old, current object) error {
	if str(old["terminal_id"]) == "" {
		return errors.New("Missing registered Herdr terminal ID")
	}
	if prior, err := CoordinatorIdentity(str(old["pane_id"])); err == nil && SameTerminal(old, prior) {
		return errAlreadyBound
	}
	panes, err := livePanes()
	if err != nil {
		return err
	}
	found := false
	for _, p := range panes {
		row := obj(p)
		if str(row["terminal_id"]) == "" || str(row["pane_id"]) == "" {
			return errors.New("Incomplete Herdr pane list. Retry resume.")
		}
		if SameTerminal(old, row) {
			return errAlreadyBound
		}
		samePane := current["pane_id"] == row["pane_id"]
		if samePane != SameTerminal(current, row) || (samePane && found) {
			return errors.New("Herdr terminal changed. Retry resume.")
		}
		found = found || samePane
	}
	if !found {
		return errors.New("Cannot verify the new Herdr terminal. Retry resume.")
	}
	return nil
}

var errAlreadyBound = errors.New("Session already bound to another Herdr terminal. Resume there.")

func register(session string, id object) (object, error) {
	task := "session-" + key(session)
	dir := filepath.Join(core.StateRoot(), "layouts")
	if err := os.MkdirAll(dir, 0777); err != nil {
		return nil, err
	}
	busy := fmt.Errorf("Task ledger %s is busy. Retry later.", task)
	lock, err := os.OpenFile(filepath.Join(dir, task+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, busy
	}
	defer lock.Close()
	deadline := time.Now().Add(10 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			return nil, busy
		}
		time.Sleep(100 * time.Millisecond)
	}
	current, err := CoordinatorIdentity(str(id["pane_id"]))
	if err != nil {
		return nil, err
	}
	if !SameTerminal(id, current) {
		return nil, errors.New("Herdr terminal changed")
	}
	old, err := registered(session)
	if err != nil {
		return nil, err
	}
	if old != nil && !SameTerminal(id, old) {
		if err := verifyReplacement(old, current); err != nil {
			return nil, err
		}
	}
	current["explicit"] = true
	if err := core.AtomicJSON(receipt(session), current); err != nil {
		return nil, err
	}
	return current, nil
}

var errTerminalGone = errors.New("Herdr terminal unavailable. Run rkit resume <conversation-id> in a Herdr pane.")

func RegisteredOrigin(session string) (object, error) {
	old, err := registered(session)
	if err != nil || old == nil {
		return nil, err
	}
	if now, err := CoordinatorIdentity(str(old["pane_id"])); err == nil && SameTerminal(old, now) {
		return now, nil
	}
	panes, err := livePanes()
	if err != nil {
		return nil, err
	}
	var matches []object
	for _, p := range panes {
		if SameTerminal(old, obj(p)) {
			matches = append(matches, obj(p))
		}
	}
	if len(matches) == 0 {
		return nil, errTerminalGone
	}
	if len(matches) == 1 {
		current, err := CoordinatorIdentity(str(matches[0]["pane_id"]))
		if err != nil {
			return nil, err
		}
		if SameTerminal(old, current) {
			return current, nil
		}
	}
	return nil, errors.New("Cannot verify the registered Herdr terminal. Resume in the intended pane.")
}

func SessionOrigin() (object, error) {
	session := CallerSession()
	if session == "" {
		return nil, nil
	}
	id, err := RegisteredOrigin(session)
	if errors.Is(err, errTerminalGone) && os.Getenv("AI_HARNESS_LAZY_TERMINAL") == "1" && IsCoordinator() {
		// Native resume inside an existing launcher has no new launch record.
		// Bind verifies process ancestry and checks the old terminal again under lock.
		return Bind(session)
	}
	if err != nil {
		return nil, err
	}
	if id != nil {
		var launch any
		raw, present := os.LookupEnv("AI_HARNESS_LAUNCH_TERMINAL")
		if os.Getenv("AI_HARNESS_LAZY_TERMINAL") == "1" {
			launch, err = LaunchTerminal()
			present = true
		} else if present {
			launch, err = core.DecodeJSON([]byte(raw))
		}
		if err != nil {
			return nil, err
		}
		if present && !SameTerminal(id, obj(launch)) {
			return nil, errAlreadyBound
		}
		return id, nil
	}
	if os.Getenv("HERDR_ENV") != "1" {
		return nil, nil
	}
	id, err = Bind(session)
	if errors.Is(err, errHerdrAccess) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("Unknown session origin. Run rkit resume <conversation-id> in a Herdr pane.")
	}
	return id, nil
}
func SessionPane() (string, error) { id, err := SessionOrigin(); return str(id["pane_id"]), err }
func CoordinatorPane() (string, error) {
	pane, err := SessionPane()
	if err == nil && pane == "" && os.Getenv("HERDR_ENV") == "1" {
		pane = os.Getenv("HERDR_PANE_ID")
	}
	return pane, err
}
