package review

import (
	"ai-harness/internal/args"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func git(dir string, argv ...string) ([]byte, error) {
	b, err := exec.Command("git", append([]string{"-C", dir}, argv...)...).Output()
	if e, ok := err.(*exec.ExitError); ok {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(e.Stderr)))
	}
	return b, err
}
func fingerprint(argv []string) int {
	topic, _ := ReviewCLI.Child("fingerprint")
	a, err := topic.Parse(argv, args.Argparse)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(a.Pos) > 0 {
		fmt.Fprintln(os.Stderr, "Unexpected positional arguments")
		return 1
	}
	root, err := git(a.Default("--cwd", "."), "rev-parse", "--show-toplevel")
	var sum string
	if err == nil {
		sum, err = Fingerprint(strings.TrimSpace(string(root)))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Review failed:", err)
		return 1
	}
	if a.Has("--expect") && a.Get("--expect") != sum {
		fmt.Fprintln(os.Stderr, "Review target changed. Review the new diff.")
		return 1
	}
	fmt.Println(sum)
	return 0
}

// The on-disk format hashes the concatenated hexadecimal digests in Git
// order. Unix mode includes the file type. Never follow an untracked link.
func Fingerprint(root string) (string, error) {
	hash := sha256.New()
	add := func(data []byte) { fmt.Fprintf(hash, "%x", sha256.Sum256(data)) }
	for _, args := range [][]string{
		{"rev-parse", "--verify", "HEAD"},
		{"ls-files", "--stage", "-z"},
		{"diff", "--binary", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--"},
	} {
		data, err := git(root, args...)
		if err != nil {
			return "", err
		}
		add(data)
	}
	names, err := git(root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	for _, name := range bytes.Split(names, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		path := filepath.Join(root, string(name))
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		add(name)
		add(binary.BigEndian.AppendUint32(nil, uint32(info.Sys().(*syscall.Stat_t).Mode)))
		switch {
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
