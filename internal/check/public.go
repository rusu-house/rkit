package check

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

//go:embed public.json
var publicRules []byte

func publicPatterns() ([]labeledPattern, error) {
	var rules [][]string
	if err := json.Unmarshal(publicRules, &rules); err != nil {
		return nil, err
	}
	if len(rules) != 3 {
		return nil, errors.New("Missing publication checks")
	}
	var patterns []labeledPattern
	for i, entry := range rules {
		if len(entry) != 2 || entry[0] == "" || entry[1] == "" {
			return nil, fmt.Errorf("Invalid check rule %d", i+1)
		}
		re, err := regexp.Compile(entry[0])
		if err != nil {
			return nil, fmt.Errorf("Cannot parse check rule %d: %w", i+1, err)
		}
		patterns = append(patterns, labeledPattern{re, entry[1]})
	}
	return patterns, nil
}

func testSource(file string) bool {
	parts := strings.Split(file, "/")
	return slices.Contains(parts, "tests") || slices.Contains(parts, "tests.rs")
}

func publicFile(file string) bool {
	name := filepath.Base(file)
	return file != "internal/check/public.json" && !strings.HasPrefix(file, "evals/write-doc/cases/") && !testSource(file) && !(strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py")) && !strings.HasSuffix(file, ".snap")
}

func (r *runner) checkPublic() (outcome, error) {
	rules, err := publicPatterns()
	if err != nil {
		return fail, err
	}
	files, err := tracked(r.root)
	if err != nil {
		return fail, err
	}
	count, scanned := 0, 0
	for _, file := range files {
		if !publicFile(file) {
			continue
		}
		path := filepath.Join(r.root, file)
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fail, fmt.Errorf("%s: cannot check link target", file)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fail, fmt.Errorf("%s: %w", file, err)
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue
		}
		if !utf8.Valid(data) {
			return fail, fmt.Errorf("%s: invalid UTF-8", file)
		}
		scanned++
		rows := textLines(string(data))
		for i, line := range rows {
			for _, rule := range rules {
				if !rule.MatchString(line) {
					continue
				}
				count++
				if count <= 10 {
					r.print(r.out, "%s:%d: %s", file, i+1, rule.label)
				}
			}
		}
	}
	if count > 0 {
		r.print(r.out, "Review %d matches before publishing (showing up to 10).", count)
		return fail, nil
	}
	r.print(r.out, "Checked public text, paths, and links in %d files.", scanned)
	return pass, nil
}
