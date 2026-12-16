package core

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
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

func Executable() string {
	path, err := os.Executable()
	if err != nil {
		return "rkit"
	}
	return path
}

func IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
func IsDir(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() }

func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// RealPath resolves links in the existing part of a path and keeps the rest.
func RealPath(path string) string {
	// Abs drops "link/.." as text, so follow the links of an existing path first.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	missing := ""
	for dir := abs; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, missing)
		}
		if dir == filepath.Dir(dir) {
			return path
		}
		missing = filepath.Join(filepath.Base(dir), missing)
	}
}

// Absolute resolves links before processing "..", even if a later component is
// missing. A dangling link is not a safe path for a future checkout.
func Absolute(path string) (string, error) {
	raw := path
	if home, ok := os.LookupEnv("HOME"); ok && (raw == "~" || strings.HasPrefix(raw, "~/")) {
		raw = home + raw[1:]
	}
	if !filepath.IsAbs(raw) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		raw = cwd + "/" + raw
	}
	resolved := "/"
	for _, name := range strings.Split(raw, "/") {
		if name == "" || name == "." {
			continue
		}
		resolved = filepath.Join(resolved, name)
		if name == ".." {
			continue
		}
		info, err := os.Lstat(resolved)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			resolved, err = filepath.EvalSymlinks(resolved)
		}
		if err != nil {
			var pathError *os.PathError
			if errors.As(err, &pathError) {
				err = pathError.Err
			}
			return "", fmt.Errorf("%s: %w", path, err)
		}
	}
	return resolved, nil
}
