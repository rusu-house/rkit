package hooks

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const reinstall = "Check /hooks or run rkit setup --agent codex."
const DoctorSummary = "Test Codex hooks with a live model request"

func Doctor(_ string, args []string) int {
	model := ""
	switch {
	case len(args) == 0:
		local, err := config.Load()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if selected := config.Orchestrator(local); selected["agent"] == "codex" {
			model = str(selected["model"])
		}
	case len(args) == 2 && args[0] == "--model" && args[1] != "" && !strings.HasPrefix(args[1], "-"):
		model = args[1]
	default:
		fmt.Fprintln(os.Stderr, "Usage: rkit doctor [--model MODEL]")
		return 2
	}
	if code := checkHooks(true, model); code != 0 {
		return code
	}
	fmt.Println("Codex hook check passed:", strings.Join(required, ", "))
	return 0
}

func ready(args []string) int {
	const usage = "codex-ready [--local | --model MODEL]"
	switch {
	case len(args) == 0:
		return checkHooks(true, "")
	case len(args) == 1 && args[0] == "--local":
		return checkHooks(false, "")
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		fmt.Println(usage)
		return 0
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		return checkHooks(true, args[0])
	case len(args) == 2 && args[0] == "--model":
		return checkHooks(true, args[1])
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
}

func checkHooks(live bool, model string) int {
	fail := func(err error, advice string) int {
		fmt.Fprintf(os.Stderr, "Codex hook check failed: %v. %s\n", err, advice)
		return 2
	}
	home, err := codexHome()
	if err != nil {
		return fail(err, reinstall)
	}
	hooks, err := core.Object(filepath.Join(home, "hooks.json"))
	if err != nil {
		return fail(err, reinstall)
	}
	binary, err := os.Executable()
	if err != nil {
		return fail(err, reinstall)
	}
	if root := os.Getenv("HOME"); filepath.IsAbs(root) {
		installed := core.InstalledBin(root)
		if core.IsRkit(installed) {
			binary = realPath(installed)
		}
	}
	if _, err := exec.LookPath(binary); err != nil {
		return fail(err, reinstall)
	}
	path, err := config.Path()
	if err != nil {
		return fail(err, reinstall)
	}
	err = config.CheckHookTrust(home, hooks, required, func(handler object) bool {
		words, ok := agents.Words(str(handler["command"]))
		if !ok || len(words) < 2 || words[1] != "codex-hook" || !samePath(words[0], binary) {
			return false
		}
		// The approved third argument is only a fallback. The launcher's
		// explicit configuration takes precedence in the hook subprocess.
		return len(words) == 2 || len(words) == 3 && filepath.IsAbs(words[2]) &&
			(os.Getenv("AI_HARNESS_CONFIG") != "" || samePath(words[2], path))
	})
	if err != nil {
		return fail(err, reinstall)
	}
	if _, err := exec.LookPath("codex"); err != nil {
		return fail(err, "Install codex and add it to PATH.")
	}
	if live {
		if err := probe(binary, model); err != nil {
			return fail(err, "Check Codex access and /hooks.")
		}
	}
	return 0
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

func probe(binary, model string) error {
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
	_, err = verifyReceipts(receipts, binary, err == nil)
	return err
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
		return nil, fmt.Errorf("missing: %s", strings.Join(absent, ", "))
	}
	if len(sessions) != 1 || sessions[""] {
		return nil, errors.New("Hook events do not share a session ID")
	}
	slices.Sort(events)
	return events, nil
}
