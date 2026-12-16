package check

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const binaryPath = "target/check/rkit"

func (r *runner) commands() ([]string, error) {
	path := filepath.Join(r.root, binaryPath)
	cmd := exec.Command(path, "--list-commands")
	cmd.Dir = r.root
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("Cannot start %s (%w). Build it with go run ./cmd/check tests.", path, err)
	}
	return lines(string(data)), nil
}

func (r *runner) program(args ...string) (outcome, error) { return r.command(nil, args...) }

func (r *runner) command(env []string, args ...string) (outcome, error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = r.root, env, r.out, r.stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fail, fmt.Errorf("%s not found. Install it and retry.", args[0])
		}
		if _, ok := err.(*exec.ExitError); ok {
			return fail, nil
		}
		return fail, fmt.Errorf("Cannot start %s: %w", args[0], err)
	}
	return pass, nil
}

func (r *runner) workflows() (outcome, error) {
	const folder = "claude/workflows"
	files, err := os.ReadDir(filepath.Join(r.root, folder))
	if err != nil {
		return fail, err
	}
	args := []string{"node", "scripts/check-workflows.js"}
	for _, entry := range files {
		name := entry.Name()
		if strings.HasSuffix(name, ".js") && !strings.HasPrefix(name, ".") {
			args = append(args, filepath.Join(folder, name))
		}
	}
	return r.program(args...)
}

func (r *runner) format() (outcome, error) {
	args := []string{"-l", "assets.go", "cmd", "internal"}
	if _, err := os.Stat(filepath.Join(r.root, "assets_test.go")); err == nil {
		args = append(args, "assets_test.go")
	}
	cmd := exec.Command("gofmt", args...)
	cmd.Dir, cmd.Stderr = r.root, r.stderr
	files, err := cmd.Output()
	if err != nil {
		return fail, err
	}
	if len(files) != 0 {
		r.print(r.out, "%s", strings.TrimSuffix(string(files), "\n"))
		return fail, nil
	}
	return pass, nil
}

func (r *runner) tests() (outcome, error) {
	if result, err := r.program("go", "build", "-o", binaryPath, "./cmd/rkit"); result != pass {
		return result, err
	}
	env := os.Environ()
	if out, err := exec.Command("git", "--exec-path").Output(); err == nil {
		env = append(env, "PATH="+strings.TrimSpace(string(out))+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if result, err := r.command(env, "go", "test", "-count=1", "./..."); result != pass {
		return result, err
	}
	return r.command(env, "go", "test", "-count=1", "-tags", "rkit_test", "-run", "Adapter", "./internal/...")
}

func (r *runner) pythonTests() (outcome, error) {
	for _, dir := range []string{"evals/model-impact", "evals/decisions", "scripts"} {
		if result, err := r.program("python3", "-B", "-m", "unittest", "discover", "-s", dir); result != pass {
			return result, err
		}
	}
	return pass, nil
}
