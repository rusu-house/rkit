package memory

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
)

// Notify is best-effort and local only. Never write advice into an agent's
// hook response, transcript, or instructions.
func Notify(cwd, path, failure string) {
	if os.Getenv("RKIT_RUN_DIR") != "" || os.Getenv("RKIT_ADVISOR") != "" {
		return
	}
	if _, err := os.Stat(filepath.Join(core.StateRoot(), "memory")); err != nil {
		return
	}
	terminal, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer terminal.Close()
	notify(terminal, cwd, path, failure)
}

func notify(out io.Writer, cwd, path, failure string) {
	if cwd == "" && filepath.IsAbs(path) {
		cwd = filepath.Dir(path)
	}
	if !filepath.IsAbs(cwd) {
		return
	}
	p, err := locate(cwd)
	if err != nil {
		return
	}
	var file string
	if path != "" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return
		}
		file, err = filepath.Rel(p.root, abs)
		if err != nil || !filepath.IsLocal(file) || strings.Contains(file, "\x00") {
			return
		}
	} else if failure == "" {
		return
	}
	hints, err := p.match(failure, file)
	if err != nil {
		return
	}
	for _, hint := range hints {
		fmt.Fprintln(out, "rkit ·", hint)
	}
}
