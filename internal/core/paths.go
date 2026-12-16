package core

import (
	"cmp"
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
	resolved, _ := followLinks(path)
	return resolved
}

// Absolute also expands "~" and rejects a dangling link, which is not a safe
// path for a future checkout.
func Absolute(path string) (string, error) {
	raw := path
	if home, ok := os.LookupEnv("HOME"); ok && (raw == "~" || strings.HasPrefix(raw, "~/")) {
		raw = home + raw[1:]
	}
	resolved, err := followLinks(raw)
	if err != nil {
		var pathError *os.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return resolved, nil
}

// followLinks resolves links before processing "..", even if a later component
// is missing. It keeps a component that it cannot resolve and returns the first
// error.
func followLinks(path string) (string, error) {
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return path, err
		}
		path = cwd + "/" + path
	}
	resolved := "/"
	var failed error
	for _, name := range strings.Split(path, "/") {
		resolved = filepath.Join(resolved, name)
		info, err := os.Lstat(resolved)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			var target string
			if target, err = filepath.EvalSymlinks(resolved); err == nil {
				resolved = target
			}
		} else if os.IsNotExist(err) {
			err = nil
		}
		failed = cmp.Or(failed, err)
	}
	return resolved, failed
}
