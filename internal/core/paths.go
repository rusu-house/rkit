package core

import (
	"debug/buildinfo"
	"os"
	"path/filepath"
	"runtime/debug"
)

// A Homebrew upgrade changes the Cellar version but preserves the opt link.
// Derive the stable path from our own executable, never from a PATH lookup.
func BrewBin() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return ""
	}
	rack := filepath.Dir(filepath.Dir(filepath.Dir(real)))
	if filepath.Base(rack) != "rkit" || filepath.Base(filepath.Dir(rack)) != "Cellar" {
		return ""
	}
	opt := filepath.Join(filepath.Dir(filepath.Dir(rack)), "opt", "rkit", "bin", "rkit")
	if target, err := filepath.EvalSymlinks(opt); err == nil && target == real {
		return opt
	}
	return ""
}

// InstalledBin is shared by the installer and the host integration checks.
func InstalledBin(home string) string {
	if filepath.IsAbs(home) {
		if path := BrewBin(); path != "" {
			return path
		}
	}
	return filepath.Join(home, ".local/bin/rkit")
}

// IsRkit identifies builds of this CLI without running them. File names alone
// are ambiguous because unrelated tools also install a command named rkit.
func IsRkit(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	current, ok := debug.ReadBuildInfo()
	installed, err := buildinfo.ReadFile(path)
	return ok && err == nil && installed.Path == current.Path && installed.Main.Path == current.Main.Path && current.Path != ""
}
