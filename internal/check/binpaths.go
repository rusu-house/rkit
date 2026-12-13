package check

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"ai-harness/internal/core"
)

type spelling struct{ path, text string }

func binSpellings() []spelling {
	path := core.InstalledBin("")
	shell := "${AI_HARNESS_BIN:-" + core.InstalledBin("$HOME") + "}"
	return []spelling{
		{"internal/core/paths.go", fmt.Sprintf("filepath.Join(home, %q)", path)},
		{"harness", shell}, {"scripts/native-smoke.sh", shellBin()},
	}
}

func binFolder() *regexp.Regexp {
	parts := strings.Split(filepath.Dir(core.InstalledBin("")), "/")
	for i, name := range parts {
		parts[i] = regexp.QuoteMeta(name)
	}
	const joint = `(?:['"]?[ \t]*/[ \t]*['"]?|['"][ \t]*,[ \t]*['"])`
	return regexp.MustCompile(`(?:^|[^\pL\pM\pN_.])` + strings.Join(parts, joint))
}

func (r *runner) binPaths() (outcome, error) {
	files, err := sourcePaths(r.root)
	if err != nil {
		return fail, err
	}
	known := map[string]bool{manifestPath: true, "claude/settings.json": true}
	folder := binFolder()
	name := filepath.Base(core.InstalledBin(""))
	table := binSpellings()
	var script, goCode bool
	for _, entry := range table {
		known[entry.path] = true
		text, err := os.ReadFile(filepath.Join(r.root, entry.path))
		switch {
		case err != nil:
			r.print(r.out, "%s: unreadable", entry.path)
		case !strings.Contains(string(text), entry.text):
			r.print(r.out, "%s: missing installed binary path %s", entry.path, entry.text)
		case folder.MatchString(strings.ReplaceAll(string(text), entry.text, "")):
			r.print(r.out, "%s: inconsistent binary path. Use %s.", entry.path, entry.text)
		default:
			continue
		}
		script = true
	}
	for _, path := range files {
		if known[path] || strings.HasSuffix(path, ".md") || strings.HasSuffix(path, ".snap") || strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.root, path))
		if err != nil {
			continue
		}
		rows := strings.Split(string(data), "\n")
		for _, line := range rows {
			if !strings.Contains(line, name) || !folder.MatchString(line) {
				continue
			}
			switch {
			case goSource(path):
				goCode = true
				r.print(r.out, "%s: replace hardcoded binary path with core.InstalledBin", path)
			default:
				script = true
				r.print(r.out, "%s: unregistered binary path reference", path)
			}
			break
		}
	}
	if script {
		r.print(r.out, "Match core.InstalledBin and register the file in internal/check/binpaths.go.")
	}
	if goCode {
		r.print(r.out, "Build Go paths with core.InstalledBin.")
	}
	if script || goCode {
		return fail, nil
	}
	r.print(r.out, "Verified installed binary paths in %d registered files.", len(table))
	return pass, nil
}
