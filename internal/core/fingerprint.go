package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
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
	t := treeHash{Hash: sha256.New(), root: root, raw: raw, gitlinks: map[string]bool{}, parents: map[string]bool{root: true}}
	if err := t.addIndex(); err != nil {
		return "", err
	}
	list := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if raw {
		list = append(list, "--cached")
	}
	names, err := GitOutput(root, list...)
	if err != nil {
		return "", err
	}
	for _, name := range bytes.Split(names, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		if err := t.addPath(name); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", t.Sum(nil)), nil
}

type treeHash struct {
	hash.Hash
	root              string
	raw               bool
	gitlinks, parents map[string]bool
}

func (t treeHash) add(data []byte) { fmt.Fprintf(t, "%x", sha256.Sum256(data)) }

func (t treeHash) addIndex() error {
	keys := [][]string{
		{"rev-parse", "--verify", "HEAD"},
		{"ls-files", "--stage", "-z"},
	}
	if !t.raw {
		keys = append(keys, []string{"diff", "--binary", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--"})
	}
	for _, args := range keys {
		data, err := GitOutput(t.root, args...)
		if err != nil {
			return err
		}
		t.add(data)
		if t.raw && args[0] == "ls-files" {
			for _, entry := range bytes.Split(data, []byte{0}) {
				if bytes.HasPrefix(entry, []byte("160000 ")) {
					_, name, _ := bytes.Cut(entry, []byte{'\t'})
					t.gitlinks[string(name)] = true
				}
			}
		}
	}
	return nil
}

func (t treeHash) addPath(name []byte) error {
	path := filepath.Join(t.root, string(name))
	// Never read a tracked path through a replaced parent directory.
	if parent := filepath.Dir(path); t.raw && !t.parents[parent] {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil && resolved != parent {
			return fmt.Errorf("Cannot verify files under a symlink: %s", parent)
		}
		t.parents[parent] = true
	}
	info, err := os.Lstat(path)
	if t.raw && (os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)) {
		t.add(name)
		io.WriteString(t, "missing")
		return nil
	}
	if err != nil {
		return err
	}
	t.add(name)
	t.add(binary.BigEndian.AppendUint32(nil, uint32(info.Sys().(*syscall.Stat_t).Mode)))
	switch {
	case t.raw && info.IsDir():
		return t.addDir(name, path)
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		io.WriteString(t, "L")
		t.add([]byte(target))
	case info.Mode().IsRegular():
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		content := sha256.New()
		if _, err = io.Copy(content, file); err != nil {
			return err
		}
		fmt.Fprintf(t, "F%x", content.Sum(nil))
	default:
		return errors.New("Inspect untracked special files or nested repositories separately")
	}
	return nil
}

func (t treeHash) addDir(name []byte, path string) error {
	// If an indexed file became a directory, ls-files --others
	// lists its new files separately. A gitlink needs its own scan.
	_, err := os.Lstat(filepath.Join(path, ".git"))
	if os.IsNotExist(err) && !t.gitlinks[string(name)] && !bytes.HasSuffix(name, []byte("/")) {
		io.WriteString(t, "directory")
		return nil
	}
	if err != nil {
		if entries, e := os.ReadDir(path); e == nil && len(entries) == 0 {
			io.WriteString(t, "empty")
			return nil
		}
		return fmt.Errorf("Cannot verify nested directory %s", path)
	}
	nested, err := fingerprint(path, true, true)
	if err != nil {
		return err
	}
	io.WriteString(t, "D"+nested)
	return nil
}
