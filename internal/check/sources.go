package check

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type source struct {
	path  string
	lines []string
}

func goSource(path string) bool {
	return strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
}

// Check new Go files before staging as well as files in the index.
func sourcePaths(root string) ([]string, error) {
	files, err := tracked(root)
	if err != nil {
		return nil, err
	}
	added, err := records(root, "ls-files", "--others", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, err
	}
	files = append(files, added...)
	slices.Sort(files)
	return files, nil
}

func readSources(root string, paths []string, include func(string) bool) ([]source, error) {
	var files []source
	for _, path := range paths {
		if !include(path) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) {
			return nil, fmt.Errorf("%s: stream did not contain valid UTF-8", path)
		}
		rows := strings.Split(string(data), "\n")
		files = append(files, source{path, rows})
	}
	return files, nil
}
