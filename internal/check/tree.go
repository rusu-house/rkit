package check

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const lineLimit = 1000

func sourceFile(name string) bool {
	return strings.HasSuffix(name, ".go") || strings.HasSuffix(name, ".rs")
}

func testScript(root, path, mode string) bool {
	dir, name := filepath.Split(path)
	if !slices.Contains(strings.Split(dir, "/"), "tests") {
		return false
	}
	if mode == "100755" {
		return true
	}
	switch filepath.Ext(name) {
	case ".py", ".sh", ".bash", ".js", ".ts", ".rb", ".bats":
		return true
	}
	if sourceFile(name) || mode == "120000" {
		return false
	}
	f, err := os.Open(filepath.Join(root, path))
	if err != nil {
		return false
	}
	defer f.Close()
	var prefix [2]byte
	_, err = f.Read(prefix[:])
	return err == nil && string(prefix[:]) == "#!"
}

// Keep enforcing the line limit on reference sources during migration.
func (r *runner) treeShape() (outcome, error) {
	staged, err := records(r.root, "ls-files", "-s")
	if err != nil {
		return fail, err
	}
	var long, links, scripts []string
	for _, row := range staged {
		meta, path, ok := strings.Cut(row, "\t")
		if !ok {
			continue
		}
		mode, _, _ := strings.Cut(meta, " ")
		if mode == "120000" {
			links = append(links, path)
		} else if sourceFile(path) {
			text, why := readText(filepath.Join(r.root, path))
			if why != "" {
				return fail, fmt.Errorf("%s: %s", path, why)
			}
			lines := strings.Count(text, "\n")
			if text != "" && !strings.HasSuffix(text, "\n") {
				lines++
			}
			if lines > lineLimit {
				long = append(long, fmt.Sprintf("%s: %d lines", path, lines))
			}
		}
		if testScript(r.root, path, mode) {
			scripts = append(scripts, path)
		}
	}
	for _, line := range long {
		r.print(r.out, "%s", line)
	}
	if len(long) > 0 {
		r.print(r.out, "Split source files longer than %d lines by responsibility.", lineLimit)
	}
	for _, name := range links {
		r.print(r.out, "%s: symlink", name)
	}
	if len(links) > 0 {
		r.print(r.out, "Replace tracked symlinks with regular files.")
	}
	for _, name := range scripts {
		r.print(r.out, "%s: test script", name)
	}
	if len(scripts) > 0 {
		r.print(r.out, "Write tests in Go instead of scripts.")
	}
	if len(long)+len(links)+len(scripts) > 0 {
		return fail, nil
	}
	r.print(r.out, "Verified the %d-line limit, symlinks, and test layout in %d files.", lineLimit, len(staged))
	return pass, nil
}
