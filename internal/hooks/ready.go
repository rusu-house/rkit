package hooks

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const reinstall = "Run ./install.sh --agent codex and check ai-harness-managed in /hooks."
const approve = "Approve ai-harness-managed in /hooks. If missing, run ./install.sh --agent codex."
const locate = "Check the rkit binary and config paths."
const installCodex = "Install codex and add it to PATH."

func ready(args []string) int {
	const usage = "codex-ready [--model MODEL]"
	var model string
	switch {
	case len(args) == 0:
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		fmt.Println(usage)
		return 0
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		model = args[0]
	case len(args) == 2 && args[0] == "--model":
		model = args[1]
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	fail := func(err error, advice string) int {
		if advice != "" {
			advice = ". " + advice
		}
		fmt.Fprintf(os.Stderr, "Codex startup blocked: %v%s\n", err, advice)
		return 2
	}
	home, err := codexHome()
	if err != nil {
		return fail(err, "")
	}
	path := filepath.Join(home, "hooks.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fail(fmt.Errorf("%s: %s", path, osReason(err)), reinstall)
	}
	raw, err := core.DecodeJSON(data)
	if err != nil {
		return fail(fmt.Errorf("%s: %w", path, err), reinstall)
	}
	hooks := obj(raw)
	for _, event := range required {
		if managedCount(obj(hooks["hooks"])[event]) != 1 {
			return fail(fmt.Errorf("%s: expected one managed hook for %s", path, event), reinstall)
		}
	}
	binary, err := os.Executable()
	if err != nil {
		return fail(err, locate)
	}
	advice := refresh(home, binary, hooks)
	version, err := codexVersion()
	if errors.Is(err, exec.ErrNotFound) {
		return fail(errors.New("codex not found on PATH"), installCodex)
	}
	if err != nil {
		return fail(err, advice)
	}
	if root := os.Getenv("HOME"); filepath.IsAbs(root) {
		installed := core.InstalledBin(root)
		if core.IsRkit(installed) {
			binary = realPath(installed)
		}
	}
	if err := probe(home, binary, model, data, version); err != nil {
		return fail(err, advice)
	}
	return 0
}

func managedCount(v any) int {
	groups, _ := v.([]any)
	n := 0
	for _, group := range groups {
		handlers, _ := obj(group)["hooks"].([]any)
		for _, handler := range handlers {
			if obj(handler)["statusMessage"] == config.Marker {
				n++
			}
		}
	}
	return n
}
func samePath(word, path string) bool {
	if !filepath.IsAbs(word) || path == "" {
		return false
	}
	a, err := filepath.EvalSymlinks(word)
	if err != nil {
		return false
	}
	b, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	b, err = filepath.Abs(b)
	return err == nil && a == b
}
func refresh(home, binary string, hooks object) string {
	path, err := config.Path()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot update hook trust. Check the CLI and config paths:", err)
		return locate
	}
	accepted, err := config.RefreshTrust(home, hooks, func(handler object) bool {
		words, ok := agents.Words(str(handler["command"]))
		return ok && (len(words) == 2 || len(words) == 3 && samePath(words[2], path)) && words[1] == "codex-hook" && samePath(words[0], binary)
	})
	if err != nil {
		reason := err.Error()
		var file *os.PathError
		if errors.As(err, &file) {
			reason = file.Path + ": " + osReason(file)
		}
		fmt.Fprintln(os.Stderr, "Cannot save hook trust. Approve via /hooks:", reason)
	}
	if accepted && err == nil {
		return reinstall
	}
	return approve
}
func codexVersion() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return nil, errors.New("codex timed out")
	}
	if errors.Is(err, exec.ErrNotFound) {
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if regular(filepath.Join(dir, "codex")) {
				return nil, errors.New(osReason(syscall.EACCES))
			}
		}
		return nil, exec.ErrNotFound
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		for _, b := range [][]byte{exit.Stderr, out} {
			if msg := strings.TrimSpace(string(b)); msg != "" {
				return nil, errors.New(msg)
			}
		}
		return nil, fmt.Errorf("codex --version failed (exit status: %d)", exit.ExitCode())
	}
	return nil, errors.New(osReason(err))
}
func probe(home, binary, model string, definitions, version []byte) error {
	digest := sha256.New()
	digest.Write(definitions)
	digest.Write(version)
	io.WriteString(digest, binary)
	exe, err := os.Open(binary)
	if err != nil {
		return fmt.Errorf("%s: %s", binary, osReason(err))
	}
	_, err = io.Copy(digest, exe)
	exe.Close()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ai-harness-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	root := realPath(dir)
	receipts := filepath.Join(root, "receipts")
	if err := os.Mkdir(receipts, 0700); err != nil {
		return err
	}
	args := []string{"--enable", "hooks", "-a", "never", "-s", "read-only", "-c", `model_reasoning_effort="low"`, "exec", "--ephemeral", "--json", "--skip-git-repo-check"}
	if model != "" {
		args = append(args, "-m", model)
	}
	args = append(args, "[HERDR-WORKER] Harness hook readiness probe. Do not delegate, inspect files or call other tools. Execute exactly the shell command `printf AI_HARNESS_PROBE` once, wait for its output, then reply READY.")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", args...)
	cmd.Dir = root
	cmd.Env = append(slices.DeleteFunc(cmd.Environ(), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		return slices.Contains([]string{"AI_HARNESS_RUN_DIR", "AI_HARNESS_ROLE", "AI_HARNESS_ASSIGNMENT_ID", "AI_HARNESS_WORKER_ID"}, key)
	}), "AI_HARNESS_PROBE_DIR="+receipts, "HERDR_ENV=0")
	err = cmd.Run()
	if ctx.Err() != nil {
		return errors.New("codex timed out")
	}
	if cmd.ProcessState == nil {
		return err
	}
	events, err := verifyReceipts(receipts, binary, err == nil)
	if err != nil {
		return err
	}
	return core.AtomicJSON(filepath.Join(home, "ai-harness/hooks-verified.json"), object{"events": events, "fingerprint": fmt.Sprintf("%x", digest.Sum(nil))})
}
func verifyReceipts(dir, binary string, success bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	sessions := map[string]bool{}
	var events []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		v, err := core.Object(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if v["executable"] != binary {
			return nil, errors.New("Hook ran from an unexpected binary")
		}
		sessions[str(v["session_id"])] = true
		events = append(events, strings.TrimSuffix(entry.Name(), ".json"))
	}
	var absent []string
	for _, name := range required {
		if !slices.Contains(events, name) {
			absent = append(absent, name)
		}
	}
	if len(absent) == 0 && !success {
		absent = append(absent, "CLI exit")
	}
	if len(absent) > 0 {
		return nil, fmt.Errorf("Codex hook check failed: %s", strings.Join(absent, ", "))
	}
	if len(sessions) != 1 || sessions[""] {
		return nil, errors.New("Hook events do not share a session ID")
	}
	slices.Sort(events)
	return events, nil
}
