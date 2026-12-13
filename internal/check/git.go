package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

func git(root string, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		if msg := strings.TrimSpace(string(exit.Stderr)); msg != "" {
			return nil, errors.New(msg)
		}
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, fmt.Errorf("git %s failed (%v)", strings.Join(args, " "), err)
	}
	return out, err
}

func gitText(root string, args ...string) (string, error) {
	out, err := git(root, nil, args...)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(out) {
		return "", fmt.Errorf("git %s output is not UTF-8", strings.Join(args, " "))
	}
	return string(out), nil
}

func records(root, command string, args ...string) ([]string, error) {
	out, err := git(root, nil, append([]string{command, "-z"}, args...)...)
	if err != nil {
		return nil, err
	}
	var names, bad []string
	for _, name := range strings.Split(string(out), "\x00") {
		if !utf8.ValidString(name) {
			bad = append(bad, strconv.Quote(string([]rune(name))))
		} else if name != "" {
			names = append(names, name)
		}
	}
	if len(bad) != 0 {
		return nil, fmt.Errorf("git %s output is not UTF-8: %s", command, strings.Join(bad, ", "))
	}
	return names, nil
}

func tracked(root string) ([]string, error) {
	names, err := records(root, "ls-files", "--", ".")
	slices.Sort(names)
	return names, err
}

func readText(path string) (string, string) {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", "FileNotFoundError"
	case errors.Is(err, os.ErrPermission):
		return "", "PermissionError"
	case errors.Is(err, syscall.EISDIR):
		return "", "IsADirectoryError"
	case errors.Is(err, syscall.ENOTDIR):
		return "", "NotADirectoryError"
	case err != nil:
		return "", "OSError"
	case !utf8.Valid(b):
		return "", "UnicodeDecodeError"
	}
	return string(b), ""
}

func binary(path string) bool {
	ext := filepath.Ext(path)
	if filepath.Base(path) == ext {
		return false
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".ico", ".pdf", ".zip":
		return true
	}
	return false
}

func (s *scanner) tree(root string) error {
	files, err := tracked(root)
	if err != nil {
		return err
	}
	for _, file := range files {
		if binary(file) {
			continue
		}
		text, reason := readText(filepath.Join(root, file))
		if reason != "" {
			s.findings = append(s.findings, fmt.Sprintf("%s: cannot check unreadable file (%s)", file, reason))
		} else {
			s.scan(text, file)
		}
	}
	return nil
}

func (s *scanner) history(root string, commits []string) error {
	var ids []string
	location := map[string]string{}
	for _, commit := range commits {
		files, err := records(root, "ls-tree", "-r", commit)
		if err != nil {
			return err
		}
		for _, file := range files {
			meta, path, _ := strings.Cut(file, "\t")
			info := strings.Fields(meta)
			if len(info) < 3 || info[1] != "blob" || binary(path) {
				continue
			}
			id := info[2]
			if _, seen := location[id]; !seen {
				ids = append(ids, id)
				location[id] = fmt.Sprintf("commit %.9s, file %s", commit, path)
			}
		}
	}
	if len(ids) > 0 {
		data, err := git(root, []byte(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch")
		if err != nil {
			return err
		}
		for _, id := range ids {
			header, body, ok := bytes.Cut(data, []byte{'\n'})
			fields := strings.Fields(string(header))
			if !ok || len(fields) != 3 || fields[0] != id || fields[1] != "blob" {
				return fmt.Errorf("Truncated git cat-file --batch output: %s", id)
			}
			size, err := strconv.Atoi(fields[2])
			if err != nil || size < 0 || size >= len(body) || body[size] != '\n' {
				return fmt.Errorf("Truncated git cat-file --batch output: %s", id)
			}
			if utf8.Valid(body[:size]) {
				s.scan(string(body[:size]), location[id])
			}
			data = body[size+1:]
		}
	}
	for _, commit := range commits {
		body, err := gitText(root, "log", "-1", "--format=%B", commit)
		if err != nil {
			return err
		}
		s.scan(body, fmt.Sprintf("commit %.9s message", commit))
	}
	return nil
}
