package testkit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// CLI is the shared binary for packages using RunWithCLI.
var CLI string

// RunWithCLI builds and starts the CLI before any timed test runs.
func RunWithCLI(m *testing.M) int {
	Isolate()
	home, err := os.MkdirTemp("", "rkit-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(home)
	CLI, err = buildCLI(home)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.Setenv("HOME", home); err != nil {
		panic(err)
	}
	if out, err := exec.Command(CLI, "--version").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "start CLI: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

// BuildCLI builds a separate binary for tests that install, replace or move it.
func BuildCLI(t testing.TB, dir string, flags ...string) string {
	t.Helper()
	bin, err := buildCLI(dir, flags...)
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func buildCLI(dir string, flags ...string) (string, error) {
	bin := filepath.Join(dir, "rkit")
	args := append([]string{"build", "-o", bin}, flags...)
	cmd := exec.Command("go", append(args, "rkit/cmd/rkit")...)
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build CLI: %w\n%s", err, out)
	}
	return bin, nil
}
