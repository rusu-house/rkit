package install

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"rkit/internal/core"
)

type fileStamp struct {
	mode fs.FileMode
	sum  string
}

func inspect(t *testing.T, path string) fileStamp {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := fileStamp{mode: info.Mode()}
	if info.Mode().IsRegular() {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			t.Fatal(err)
		}
		stamp.sum = fmt.Sprintf("%x", h.Sum(nil))
	}
	return stamp
}

func files(t *testing.T, root string) map[string]fileStamp {
	t.Helper()
	before := map[string]fileStamp{}
	if err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			before[path] = inspect(t, path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return before
}

func unchanged(t *testing.T, before map[string]fileStamp) {
	t.Helper()
	for path, want := range before {
		if got := inspect(t, path); got != want {
			t.Errorf("changed %s: got %+v, want %+v", path, got, want)
		}
	}
}

func buildCLI(t *testing.T, flags ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "rkit")
	args := append([]string{"build", "-o", bin}, flags...)
	cmd := exec.Command("go", append(args, "./cmd/rkit")...)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func TestRollbackFromBackup(t *testing.T) {
	// Make the two builds distinct without editing the source or publishing.
	previous := buildCLI(t, "-ldflags=-X rkit.ReleaseRepo=example/previous")
	bin := buildCLI(t)
	home := isolatedHome(t)
	config := filepath.Join(home, "agent settings.json")
	dir := filepath.Join(home, ".local/state/rkit/runs/repo/id")
	if err := core.AtomicJSON(config, object{"orchestrator": "codex"}); err != nil {
		t.Fatal(err)
	}
	call := func(exe string, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(exe, args...)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=" + home, "RKIT_ROOT=" + os.Getenv("RKIT_ROOT")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", exe, args, err, out)
		}
		return out
	}
	installed := core.InstalledBin(home)
	transition := func(state, revision string, opts ...string) {
		t.Helper()
		args := []string{"session", "update", dir, "--actor", "coordinator", "--state", state, "--summary", state, "--expected-revision", revision}
		call(installed, append(args, opts...)...)
	}
	notify := func() string {
		t.Helper()
		out := call(installed, "inbox", dir, "send", "--kind", "note", "--key", "handoff", "--body", "resume after upgrade")
		record, err := core.DecodeJSON(out)
		if err != nil || core.Str(core.Obj(record)["id"]) == "" {
			t.Fatalf("missing message ID: %s (%v)", out, err)
		}
		return core.Str(core.Obj(record)["id"])
	}

	call(previous, "install", "--agent=all", "--config", config)
	before := files(t, home)
	call(installed, "session", "init", dir, "--run-id", "id", "--kind", "test", "--objective", "verify", "--cwd", home)
	transition("waiting", "0", "--increment-attempt", "--worker-json", `{"name":"w","assignment_id":"a"}`)
	message := notify()
	suspended := files(t, dir)
	call(bin, "install", "--agent=all")
	unchanged(t, suspended)
	backups, err := filepath.Glob(installed + ".bak-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected one backup: %v %v", backups, err)
	}
	recovery := backups[0]
	if inspect(t, installed).sum != inspect(t, bin).sum || inspect(t, recovery).sum != before[installed].sum {
		t.Fatal("the update did not preserve the previous executable")
	}
	transition("running", "1")
	if notify() != message {
		t.Fatal("upgrade duplicated a message")
	}
	transition("waiting", "2")
	suspended = files(t, dir)

	// Exercise recovery of bundled data even when both builds embed the same release.
	asset := filepath.Join(os.Getenv("RKIT_ROOT"), ".claude-plugin/plugin.json")
	if err := os.WriteFile(asset, []byte(`{"version":"2.0.0"}`), 0600); err != nil {
		t.Fatal(err)
	}
	call(recovery, "install", "--agent=all", "--config", config)
	unchanged(t, before)
	unchanged(t, suspended)
	transition("running", "3")
	if notify() != message {
		t.Fatal("rollback duplicated a message")
	}
	transition("completed", "4")
	status, err := core.Object(filepath.Join(dir, "status.json"))
	if err != nil || status["state"] != "completed" || fmt.Sprint(status["revision"]) != "5" || len(core.Array(status["inbox_messages"])) != 1 {
		t.Fatalf("resumed run: %v (%v)", status, err)
	}
	finished := files(t, dir)
	call(installed, "uninstall", "--agent=all")
	unchanged(t, finished)
}

func TestShellEntryPoints(t *testing.T) {
	bin := buildCLI(t)
	home := isolatedHome(t)
	checkout := filepath.Join(home, "checkout with spaces")
	if err := os.Mkdir(checkout, 0700); err != nil {
		t.Fatal(err)
	}
	dirname, err := exec.LookPath("dirname")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirname, filepath.Join(checkout, "dirname")); err != nil {
		t.Fatal(err)
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(goTool, filepath.Join(checkout, "go")); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(checkout, "rkit.local.json")
	if err := core.AtomicJSON(cfg, object{"orchestrator": object{"agent": "claude", "model": "test-model"}}); err != nil {
		t.Fatal(err)
	}
	shell := func(name string, args ...string) string {
		t.Helper()
		source := filepath.Join("..", "..", name)
		script, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(source)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(checkout, name)
		if err := os.WriteFile(path, script, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(path, args...)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=" + checkout}
		if name == "install.sh" {
			cmd.Env = append(cmd.Env, "RKIT_BIN="+bin)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		return string(out)
	}
	shell("install.sh", "--agent=all")
	if inspect(t, core.InstalledBin(home)).sum != inspect(t, bin).sum {
		t.Fatal("install.sh did not install the selected executable")
	}
	profile := filepath.Join(home, ".local/share/rkit/install-profile.json")
	record, err := core.Object(profile)
	if err != nil || record["config"] != cfg {
		t.Fatalf("checkout config missing from install profile: %v (%v)", record, err)
	}
	if got := shell("rkit.sh", "--dry-run"); got != "claude --model test-model\n" {
		t.Fatalf("launch: %q", got)
	}
	shell("uninstall.sh", "--agent=all")
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("install profile remained after uninstall: %v", err)
	}
}
