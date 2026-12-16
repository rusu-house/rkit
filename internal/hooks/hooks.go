// Package hooks implements the command-line entry points called by the hosts.
package hooks

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"slices"
	"strings"
)

func Run(name string, args []string) int {
	for _, cmd := range nativeCommands {
		if name == cmd.name {
			return cmd.run(args)
		}
	}
	switch name {
	case "herdr-mark-pane":
		if err := markPane(args); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	case "herdr-label-workspace":
		all := slices.Contains(args, "--all")
		if err := labelWorkspace(all, !all || slices.Contains(args, "--apply")); err != nil && all {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	case "signals-reclassify":
		code, err := reclassifyFile(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		return code
	case "memory-failure", "post-edit-format", "pre-bash-guard", "stop-verify", "capture-correction", "capture-failure":
		data, _ := io.ReadAll(os.Stdin)
		raw, _ := core.DecodeJSON(data)
		event := obj(raw)
		switch name {
		case "capture-correction", "capture-failure":
			if err := capture(name, event); err != nil {
				fmt.Fprintln(os.Stderr, "Cannot record signal:", osReason(err))
			}
		case "memory-failure":
			emitMemory("PostToolUseFailure", failureMemory(event))
		case "post-edit-format":
			path := str(obj(event["tool_input"])["file_path"])
			format(path)
			if path != "" {
				emitMemory("PostToolUse", memoryContext(event, path, ""))
			}
		case "pre-bash-guard":
			return guard(event, args)
		case "stop-verify":
			return verify(event)
		}
	default:
		return 2
	}
	return 0
}
func regular(path string) bool { st, err := os.Stat(path); return err == nil && st.Mode().IsRegular() }
func format(path string) {
	if !regular(path) {
		return
	}
	var argv []string
	switch filepath.Ext(path) {
	case ".ts", ".tsx", ".js", ".jsx", ".json", ".css", ".md":
		argv = []string{"prettier", "--write"}
	case ".py":
		argv = []string{"black", "-q"}
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if regular(filepath.Join(dir, "ruff")) {
				argv = []string{"ruff", "format"}
				break
			}
		}
	case ".go":
		argv = []string{"gofmt", "-w"}
	case ".rs":
		argv = []string{"rustfmt"}
	case ".sh":
		argv = []string{"shfmt", "-w"}
	default:
		return
	}
	_ = exec.Command(argv[0], append(argv[1:], path)...).Run()
}
func verify(event object) int {
	if event["stop_hook_active"] == true {
		return 0
	}
	program, advice := "./verify.sh", "Check the shebang and interpreter path."
	cmd := exec.Command(program)
	if s := os.Getenv("RKIT_VERIFY_CMD"); s != "" {
		program, advice = "sh for RKIT_VERIFY_CMD", "Check that sh is on PATH."
		cmd = exec.Command("sh", "-c", s)
	} else if info, err := os.Stat(program); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return 0
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err == nil {
		return 0
	} else if cmd.ProcessState == nil {
		fmt.Fprintf(os.Stderr, "Cannot start verification (%s): %v. %s\n", program, err, advice)
		return 2
	}
	fmt.Fprintln(os.Stderr, "Verification failed. Fix before finishing:")
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(out.String()+stderr.String(), "\r\n", "\n"), "\n"), "\n")
	fmt.Fprintln(os.Stderr, strings.Join(lines[max(0, len(lines)-30):], "\n"))
	return 2
}
func responseText(event object) string {
	var parts []string
	add := func(v any) {
		if s, ok := v.(string); ok {
			parts = append(parts, s)
		}
	}
	r := event["tool_response"]
	add(r)
	for _, key := range []string{"stdout", "stderr", "output", "error"} {
		add(obj(r)[key])
	}
	add(event["error"])
	return strings.Join(parts, "\n")
}
