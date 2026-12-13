package memory

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type gitEntry struct{ mode, oid string }

// Compare raw bytes only for approved paths. Git diff, even with no external
// diff driver, may pass working files through a configured clean filter.
func (p project) changed(want map[string][]string) (map[string]bool, error) {
	changed := map[string]bool{}
	if len(want) == 0 {
		return changed, nil
	}
	head, err := localGit(p.root, "ls-tree", "-rz", "HEAD")
	if err != nil {
		// A new repository may have an index but no first commit.
		if _, e := localGit(p.root, "symbolic-ref", "-q", "HEAD"); e != nil {
			return nil, err
		}
		if _, e := localGit(p.root, "rev-parse", "--verify", "HEAD"); e == nil {
			return nil, err
		}
		head = ""
	}
	index, err := localGit(p.root, "ls-files", "--stage", "-t", "-z")
	if err != nil {
		return nil, err
	}
	others, err := localGit(p.root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}

	base := map[string]gitEntry{}
	for _, row := range strings.Split(head, "\x00") {
		meta, path, ok := strings.Cut(row, "\t")
		if !ok || want[digest(path)] == nil {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			return nil, invalid
		}
		base[path] = gitEntry{fields[0], fields[2]}
	}
	for _, row := range strings.Split(index, "\x00") {
		meta, path, ok := strings.Cut(row, "\t")
		if !ok {
			continue
		}
		key := digest(path)
		if want[key] == nil {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 4 {
			return nil, invalid
		}
		// Sparse entries need not exist on disk. Always compare the index.
		entry := gitEntry{fields[1], fields[2]}
		if fields[3] != "0" || base[path] != entry || (fields[0] != "S" && !entry.matches(p.root, path)) {
			changed[key] = true
		}
		delete(base, path)
	}
	for path := range base {
		changed[digest(path)] = true
	}
	for _, path := range strings.Split(others, "\x00") {
		if key := digest(path); path != "" && want[key] != nil {
			changed[key] = true
		}
	}
	return changed, nil
}

func (entry gitEntry) matches(root, path string) bool {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path {
		return false
	}
	repo := root
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		root = filepath.Join(root, part)
		st, err := os.Lstat(root)
		if err != nil || !st.IsDir() {
			return false
		}
	}
	file := filepath.Join(root, parts[len(parts)-1])
	st, err := os.Lstat(file)
	if err != nil {
		return false
	}
	var h hash.Hash = sha1.New() // Git's default object format.
	if len(entry.oid) == sha256.Size*2 {
		h = sha256.New()
	}
	switch entry.mode {
	case "120000":
		link, err := os.Readlink(file)
		if err != nil {
			return false
		}
		fmt.Fprintf(h, "blob %d%c%s", len(link), 0, link)
	case "100644", "100755":
		if !st.Mode().IsRegular() {
			return false
		}
		if (st.Mode()&0100 != 0) != (entry.mode == "100755") {
			if mode, _ := localGit(repo, "config", "--bool", "core.filemode"); mode != "false" {
				return false
			}
		}
		f := sourceFile(file)
		if f == nil {
			return false
		}
		defer f.Close()
		fmt.Fprintf(h, "blob %d%c", st.Size(), 0)
		if n, err := io.Copy(h, f); err != nil || n != st.Size() {
			return false
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != entry.oid {
			return entry.matchesText(repo, path, f, h, st.Size())
		}
	default:
		// Submodule contents are outside the scope of this repository.
		return true
	}
	return fmt.Sprintf("%x", h.Sum(nil)) == entry.oid
}

// Reproduce Git's built-in CRLF conversion without invoking repository filters.
// The normalized length must precede the contents in the Git blob hash.
func (entry gitEntry) matchesText(repo, path string, f *os.File, h hash.Hash, size int64) bool {
	attrs, err := localGit(repo, "check-attr", "-z", "text", "eol", "crlf", "--", path)
	parts := strings.Split(attrs, "\x00")
	if err != nil || len(parts) != 10 {
		return false
	}
	text, eol := parts[2], parts[5]
	if text == "unspecified" {
		switch parts[8] {
		case "unset":
			return false
		case "input", "set":
			text = "set"
		}
	}
	if text == "unset" {
		return false
	}
	auto := text == "auto" || text == "unspecified" && eol != "crlf" && eol != "lf"
	if auto {
		if text != "auto" {
			setting, _ := localGit(repo, "config", "--bool", "core.autocrlf")
			if setting != "true" {
				raw, _ := localGit(repo, "config", "core.autocrlf")
				if !strings.EqualFold(raw, "input") {
					return false
				}
			}
		}
		// Ask Git for its binary classification, without applying filters.
		stats, err := localGit(repo, "ls-files", "--eol", "-z", "--", ":(literal)"+path)
		fields := strings.Fields(stats)
		if err != nil || len(fields) < 2 || fields[1] == "w/-text" || fields[0] == "i/crlf" || fields[0] == "i/mixed" {
			return false
		}
	}
	n, err := normalizedLength(f, io.Discard, auto)
	if err != nil || n >= size {
		return false
	}
	h.Reset()
	fmt.Fprintf(h, "blob %d%c", n, 0)
	written, err := normalizedLength(f, h, auto)
	return err == nil && written == n && fmt.Sprintf("%x", h.Sum(nil)) == entry.oid
}

func normalizedLength(f *os.File, out io.Writer, auto bool) (int64, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return 0, err
	}
	r := bufio.NewReader(f)
	var total int64
	for {
		line, err := r.ReadSlice('\n')
		if bytes.HasSuffix(line, []byte("\r\n")) {
			line = line[:len(line)-1]
			line[len(line)-1] = '\n'
		} else if err == bufio.ErrBufferFull && line[len(line)-1] == '\r' {
			// Keep a possible CRLF pair together across the buffer boundary.
			if e := r.UnreadByte(); e != nil {
				return 0, e
			}
			line = line[:len(line)-1]
		}
		if auto && bytes.IndexAny(line, "\r\x00") >= 0 {
			return 0, invalid
		}
		n, e := out.Write(line)
		if e != nil {
			return 0, e
		}
		total += int64(n)
		switch err {
		case nil, bufio.ErrBufferFull:
			continue
		case io.EOF:
			return total, nil
		default:
			return 0, err
		}
	}
}
