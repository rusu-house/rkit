package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func GitOutput(dir string, argv ...string) ([]byte, error) {
	b, err := exec.Command("git", append([]string{"-C", dir}, argv...)...).Output()
	if e, ok := err.(*exec.ExitError); ok {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(e.Stderr)))
	}
	return b, err
}

// WorktreeFingerprint includes HEAD, the index, local edits and untracked files.
func WorktreeFingerprint(cwd string) (string, error) {
	return fingerprint(cwd, false, false)
}

// VerificationFingerprint compares the bytes a check reads, including files
// Git normalizes or represents only as a dirty submodule. Keep review hashes compatible.
func VerificationFingerprint(cwd string) (string, error) {
	return fingerprint(cwd, true, false)
}

func fingerprint(cwd string, raw, nestedRepo bool) (string, error) {
	out, err := GitOutput(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimSuffix(string(out), "\n")
	if raw {
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
	}
	if nestedRepo && root != cwd {
		return "", fmt.Errorf("Not a separate Git worktree: %s", cwd)
	}
	gitlinks := map[string]bool{}
	hash := sha256.New()
	add := func(data []byte) { fmt.Fprintf(hash, "%x", sha256.Sum256(data)) }
	keys := [][]string{
		{"rev-parse", "--verify", "HEAD"},
		{"ls-files", "--stage", "-z"},
	}
	list := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if raw {
		list = append(list, "--cached")
	} else {
		keys = append(keys, []string{"diff", "--binary", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--"})
	}
	for _, args := range keys {
		data, err := GitOutput(root, args...)
		if err != nil {
			return "", err
		}
		add(data)
		if raw && args[0] == "ls-files" {
			for _, entry := range bytes.Split(data, []byte{0}) {
				if bytes.HasPrefix(entry, []byte("160000 ")) {
					_, name, _ := bytes.Cut(entry, []byte{'\t'})
					gitlinks[string(name)] = true
				}
			}
		}
	}
	names, err := GitOutput(root, list...)
	if err != nil {
		return "", err
	}
	parents := map[string]bool{root: true}
	for _, name := range bytes.Split(names, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		path := filepath.Join(root, string(name))
		if raw {
			// Never read a tracked path through a replaced parent directory.
			parent := filepath.Dir(path)
			if !parents[parent] {
				if resolved, err := filepath.EvalSymlinks(parent); err == nil && resolved != parent {
					return "", fmt.Errorf("Cannot verify files under a symlink: %s", parent)
				}
				parents[parent] = true
			}
		}
		info, err := os.Lstat(path)
		if raw && (os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)) {
			add(name)
			io.WriteString(hash, "missing")
			continue
		}
		if err != nil {
			return "", err
		}
		add(name)
		add(binary.BigEndian.AppendUint32(nil, uint32(info.Sys().(*syscall.Stat_t).Mode)))
		switch {
		case raw && info.IsDir():
			// If an indexed file became a directory, ls-files --others
			// lists its new files separately. A gitlink needs its own scan.
			_, markerErr := os.Lstat(filepath.Join(path, ".git"))
			if os.IsNotExist(markerErr) && !gitlinks[string(name)] && !bytes.HasSuffix(name, []byte("/")) {
				io.WriteString(hash, "directory")
				continue
			}
			if markerErr != nil {
				if entries, e := os.ReadDir(path); e == nil && len(entries) == 0 {
					io.WriteString(hash, "empty")
					continue
				}
				return "", fmt.Errorf("Cannot verify nested directory %s", path)
			}
			nested, err := fingerprint(path, true, true)
			if err != nil {
				return "", err
			}
			io.WriteString(hash, "D"+nested)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return "", err
			}
			io.WriteString(hash, "L")
			add([]byte(target))
		case info.Mode().IsRegular():
			file, err := os.Open(path)
			if err != nil {
				return "", err
			}
			content := sha256.New()
			_, err = io.Copy(content, file)
			file.Close()
			if err != nil {
				return "", err
			}
			fmt.Fprintf(hash, "F%x", content.Sum(nil))
		default:
			return "", fmt.Errorf("Inspect untracked special files or nested repositories separately")
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
