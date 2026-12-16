package hooks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strings"
	"time"
)

const reinstall = "Check /hooks or run rkit setup --agent codex."

var Doctor = args.Topic{
	Name: "doctor", Summary: "Test Codex hooks with a live model request", Values: "--model",
	Notes:   "Runs a live check in a temporary directory. This uses model tokens. Normal launch checks local settings only.",
	Example: "rkit doctor",
}

func RunDoctor(_ string, argv []string) int {
	a, err := Doctor.Parse(argv)
	model := a.Get("--model")
	if err == nil && (len(a.Pos) > 0 || a.Has("--model") && model == "" || strings.HasPrefix(model, "-")) {
		err = errors.New("Usage: rkit doctor [--model MODEL]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if model == "" {
		local, err := config.Load()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if selected := config.Orchestrator(local); selected["agent"] == "codex" {
			model = core.Str(selected["model"])
		}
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
	home, err := agent.CodexHome()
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
			binary = core.RealPath(installed)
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
		words, ok := shell.Words(core.Str(handler["command"]))
		if !ok || len(words) < 2 || words[1] != "codex-hook" || !samePath(words[0], binary) {
			return false
		}
		// The approved third argument is only a fallback. The launcher's
		// explicit configuration takes precedence in the hook subprocess.
		return len(words) == 2 || len(words) == 3 && filepath.IsAbs(words[2]) &&
			(os.Getenv("RKIT_CONFIG") != "" || samePath(words[2], path))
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
	dir, err := os.MkdirTemp("", "rkit-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	root := core.RealPath(dir)
	receipts := filepath.Join(root, "receipts")
	if err := os.Mkdir(receipts, 0700); err != nil {
		return err
	}
	args := []string{"--enable", "hooks", "-a", "never", "-s", "read-only", "-c", `model_reasoning_effort="low"`, "exec", "--ephemeral", "--json", "--skip-git-repo-check"}
	if model != "" {
		args = append(args, "-m", model)
	}
	args = append(args, "[HERDR-WORKER] ハーネスのフックの動作確認。委譲、ファイルの確認、ほかのツールの呼び出しはしない。シェルのコマンド `printf RKIT_PROBE` をそのとおりに 1 回だけ実行し、出力を待ってから READY と返す。")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", args...)
	cmd.Dir = root
	cmd.Env = append(slices.DeleteFunc(cmd.Environ(), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		return slices.Contains([]string{"RKIT_RUN_DIR", "RKIT_ROLE", "RKIT_ASSIGNMENT_ID", "RKIT_WORKER_ID"}, key)
	}), "RKIT_PROBE_DIR="+receipts, "HERDR_ENV=0")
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
		sessions[core.Str(v["session_id"])] = true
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
