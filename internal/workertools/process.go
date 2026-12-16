package workertools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func environment(exe string, extra ...string) []string {
	env := []string{"PATH=" + filepath.Dir(exe) + ":/usr/bin:/bin"}
	for _, name := range append([]string{"HOME", "USER", "LOGNAME", "TMPDIR", "XDG_RUNTIME_DIR"}, extra...) {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

type output struct {
	stdout, stderr string
	code           int
}

func invoke(exe string, env []string, in io.Reader, seconds int, args ...string) (output, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = "/"
	cmd.Env = env
	cmd.Stdin = in
	cmd.WaitDelay = time.Second
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return output{}, fmt.Errorf("%s timed out", exe)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return output{}, err
	}
	return output{strings.ToValidUTF8(out.String(), "�"), strings.ToValidUTF8(stderr.String(), "�"), cmd.ProcessState.ExitCode()}, nil
}
func (out output) check(label string) (string, error) {
	if out.code == 0 {
		return out.stdout, nil
	}
	for _, text := range []string{out.stderr, out.stdout} {
		if reason := strings.TrimSpace(text); reason != "" {
			return "", errors.New(reason)
		}
	}
	return "", fmt.Errorf("%s failed (exit status: %d)", label, out.code)
}
