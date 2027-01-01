package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	assets "rkit"
	"rkit/internal/core"
	"rkit/internal/testkit"
)

func TestPluginUpgradeToSharedAssets(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	stub := `#!/bin/sh
set -eu
case "$*" in
  "plugin marketplace list --json")
    printf '[{"name":"rkit","source":"directory","path":"%s"}]\n' "$RKIT_ROOT" ;;
  "plugin list --json")
    printf '[{"id":"rkit@rkit","scope":"user","version":"%s"}]\n' "$INSTALLED_VERSION" ;;
  "plugin update rkit@rkit --scope user")
    echo update >> "$HOME/actions" ;;
  *) exit 1 ;;
esac
`
	testkit.Command(t, filepath.Join(home, "claude"), stub)
	for _, version := range []string{"1.0.0", assets.Version} {
		t.Setenv("INSTALLED_VERSION", version)
		if err := (options{agent: "claude", plugin: true}).install(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(home, "actions"))
	if err != nil || string(got) != "update\n" {
		t.Fatalf("expected one plugin update from 1.0.0, got %q (%v)", got, err)
	}
}

func TestUpdateVerifiesRelease(t *testing.T) {
	bin := testkit.BuildCLI(t, t.TempDir())
	home, tmp := isolatedHome(t), t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	testkit.Command(t, filepath.Join(home, "gh"), `#!/bin/sh
set -eu
test "$GH_PROMPT_DISABLED" = 1
case "$1 $2" in
  "release view")
    printf '{"tagName":"v%s","isPrerelease":false,"isDraft":false}\n' "$VERSION" ;;
  "release download")
    for stage do :; done
    /bin/cp "$RELEASE" "$stage/$ASSET"
    /bin/cp "$HOME/checksum" "$stage/$ASSET.sha256" ;;
  *) exit 1 ;;
esac
`)
	call := func(code int, args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=" + home, "TMPDIR=" + tmp,
			"RKIT_RELEASE_REPO=example/rkit", "RELEASE=" + bin,
			"VERSION=" + assets.Version, "ASSET=" + releaseAsset()}
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
			t.Fatalf("temporary files after %v: %v (%v)", args, files, err)
		}
		return string(out)
	}
	config := filepath.Join(home, "agent settings.json")
	write(config, `{"orchestrator":"codex"}`)
	call(0, "install", "--agent=codex", "--config", config)
	installed := core.InstalledBin(home)
	profile := filepath.Join(home, ".local/share/rkit/install-profile.json")
	// Use an actual older CLI, not an executable that only claims to be rkit.
	overlay := filepath.Join(home, "overlay.json")
	src, err := filepath.Abs("../../assets.go")
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, "old.go")
	write(old, strings.Replace(string(source), "var Version = version()", `var Version = "0.0.1"`, 1))
	if err := core.AtomicJSON(overlay, object{"Replace": object{src: old}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(testkit.BuildCLI(t, t.TempDir(), "-overlay="+overlay), installed); err != nil {
		t.Fatal(err)
	}
	before := map[string]fileStamp{installed: inspect(t, installed), profile: inspect(t, profile)}
	call(0, "update", "--check")
	unchanged(t, before)

	saved, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	for body, want := range map[string]string{
		`{"agents":["codex","codex"]}`: "Invalid update targets",
		"not json":                     "No update targets registered",
	} {
		write(profile, body)
		if out := call(2, "update", "--check"); !strings.Contains(out, want) {
			t.Fatalf("%s: %s", body, out)
		}
	}
	if err := os.WriteFile(profile, saved, 0600); err != nil {
		t.Fatal(err)
	}
	before[profile] = inspect(t, profile)

	checksum := filepath.Join(home, "checksum")
	write(checksum, strings.Repeat("0", 64))
	if out := call(2, "update"); !strings.Contains(out, "checksum mismatch") {
		t.Fatalf("missing checksum error: %s", out)
	}
	unchanged(t, before)

	want := inspect(t, bin).sum
	write(checksum, want+"\n")
	call(0, "update")
	if inspect(t, installed).sum != want || inspect(t, profile) != before[profile] {
		t.Fatal("update did not install the verified release with the original profile")
	}
	write(checksum, "invalid")
	call(0, "update")
}
