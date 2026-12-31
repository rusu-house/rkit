// Package testkit holds helpers shared by tests.
package testkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Resolved before a test can change the working directory.
var command = find("internal/testkit/command.sh")

func find(name string) string {
	dir, err := os.Getwd()
	for err == nil {
		path := filepath.Join(dir, name)
		if _, e := os.Stat(path); e == nil {
			return path
		}
		if dir == filepath.Dir(dir) {
			break
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// Command places a fake command at path, replacing any previous one. macOS
// inspects each new executable for up to a second on its first run, so every
// fake links to one executable and keeps its own shell script beside it.
// rkit rejects any link in place of itself, so a fake rkit must be a real file.
func Command(t testing.TB, path, script string) {
	t.Helper()
	if filepath.Base(path) == "rkit" {
		t.Fatalf("%s must be a regular file", path)
	}
	if !strings.HasPrefix(script, "#!/bin/sh\n") {
		t.Fatalf("%s must be a /bin/sh script", path)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".body", []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(command, path); err != nil {
		t.Fatal(err)
	}
}

// GitDir holds the git executable, set by Isolate. /usr/bin/git on macOS looks
// it up on every call.
var GitDir string

// Isolate keeps the caller's Git configuration, rkit state, Herdr terminal and
// project directory away from every test in the package. Call it from TestMain.
func Isolate() {
	// Tests replace HOME, where Go keeps its build cache.
	if out, err := exec.Command("go", "env", "GOCACHE").Output(); err == nil {
		os.Setenv("GOCACHE", strings.TrimSpace(string(out)))
	}
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "RKIT_") || strings.HasPrefix(key, "HERDR_") || strings.HasSuffix(key, "_PROJECT_DIR") || key == "XDG_CONFIG_HOME" || key == "XDG_STATE_HOME" {
			os.Unsetenv(key)
		}
	}
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	if out, err := exec.Command("git", "--exec-path").Output(); err == nil {
		GitDir = strings.TrimSpace(string(out))
	}
	os.Setenv("PATH", GitDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

var children sync.Map

// Setenv sets a variable for the commands this test starts with Environ. The
// test process keeps its own environment, so the test can run in parallel.
func Setenv(t testing.TB, key, value string) {
	t.Helper()
	env, loaded := children.LoadOrStore(t.Name(), map[string]string{})
	if !loaded {
		t.Cleanup(func() { children.Delete(t.Name()) })
	}
	env.(map[string]string)[key] = value
}

// Environ returns the environment for a command started by this test. A
// subtest inherits from its parent.
func Environ(t testing.TB) []string {
	env := os.Environ()
	name := t.Name()
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '/' {
			continue
		}
		if own, ok := children.Load(name[:i]); ok {
			for key, value := range own.(map[string]string) {
				env = append(env, key+"="+value)
			}
		}
	}
	return env
}

// SignCommits makes Git sign commits in root with a fake program and print the
// signature in every log.
func SignCommits(t testing.TB, root string) {
	t.Helper()
	gpg := filepath.Join(t.TempDir(), "gpg")
	Command(t, gpg, `#!/bin/sh
# Git may still be writing the payload when this stub starts.
cat >/dev/null || exit 1
echo "[GNUPG:] SIG_CREATED " >&2
case "$*" in *--verify*) echo "signature details" >&2 ;; *) echo "-----BEGIN PGP SIGNATURE-----" ;; esac
`)
	for _, pair := range [][2]string{{"gpg.program", gpg}, {"commit.gpgSign", "true"}, {"log.showSignature", "true"}} {
		if out, err := exec.Command("git", "-C", root, "config", pair[0], pair[1]).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
}
