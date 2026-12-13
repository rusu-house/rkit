package memory

import (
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
func (p project) changed(want map[string]bool) (map[string]bool, error) {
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
	index, err := localGit(p.root, "ls-files", "--stage", "-z")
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
		if !ok || !want[digest(path)] {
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
		if !want[key] {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			return nil, invalid
		}
		entry := gitEntry{fields[0], fields[1]}
		if fields[2] != "0" || base[path] != entry || !entry.matches(p.root, path) {
			changed[key] = true
		}
		delete(base, path)
	}
	for path := range base {
		changed[digest(path)] = true
	}
	for _, path := range strings.Split(others, "\x00") {
		if key := digest(path); path != "" && want[key] {
			changed[key] = true
		}
	}
	return changed, nil
}

func (entry gitEntry) matches(root, path string) bool {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path {
		return false
	}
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
		if !st.Mode().IsRegular() || (st.Mode()&0100 != 0) != (entry.mode == "100755") {
			return false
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
	default:
		// Submodule contents are outside the scope of this repository.
		return true
	}
	return fmt.Sprintf("%x", h.Sum(nil)) == entry.oid
}
