package delivery

import (
	"debug/buildinfo"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"rkit/internal/core"
)

// Another project also ships a binary called rkit. Never probe an unknown
// executable by running it, even with --version.
func checkBinary(home string) error {
	target := core.InstalledBin(home)
	ours, _ := os.Stat(target)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		path := filepath.Join(dir, "rkit")
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			continue
		}
		if ours != nil && os.SameFile(info, ours) {
			continue
		}
		if exe, err := os.Executable(); err == nil {
			if self, err := os.Stat(exe); err == nil && os.SameFile(info, self) {
				continue
			}
		}
		return fmt.Errorf("Another rkit is on PATH at %s. Remove that directory from PATH or rename the other command first", path)
	}
	if core.BrewBin() != "" {
		return nil
	}
	file, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if core.IsRkit(target) {
		return nil
	}
	// Accept the former module only as an upgrade target. Keep runtime
	// executable discovery strict and never invoke this older binary.
	if file.Mode().IsRegular() {
		if previous, e := buildinfo.ReadFile(target); e == nil && previous.Main.Path == "ai-harness" && previous.Path == "ai-harness/cmd/rkit" {
			return nil
		}
	}
	return fmt.Errorf("Cannot verify the rkit at %s. Move it aside and retry", target)
}

func installHerdr() error {
	if _, err := exec.LookPath("herdr"); err == nil {
		return execute(exec.Command("herdr", "--version"), "Cannot run herdr --version. Check the Herdr installation.")
	}
	if _, err := exec.LookPath("brew"); err != nil {
		return fmt.Errorf("Install Herdr from https://herdr.dev/tui/docs/install/ or omit --with-herdr for standalone use")
	}
	return execute(exec.Command("brew", "install", "herdr"), "Cannot install Herdr. Retry or omit --with-herdr for standalone use.")
}
