package check

import (
	"ai-harness/internal/adapter"
	"regexp"
	"strings"
)

type agentException struct{ path, text, why string }

func agentSource(path string) bool {
	if !goSource(path) || strings.HasPrefix(path, "internal/check/") {
		return false
	}
	// The Go adapters are individual files. Shared files in these packages
	// remain in scope, including new files added beside the adapters.
	for _, id := range adapter.Native() {
		for _, dir := range []string{"adapter", "agents", "dispatch", "delivery", "hooks", "provider"} {
			if path == "internal/"+dir+"/"+id+".go" {
				return false
			}
		}
	}
	switch path {
	case "internal/hooks/adapters.go", "internal/agents/channel.go", "internal/hooks/codex_event.go", "internal/hooks/ready.go":
		return false
	}
	return true
}

var products = regexp.MustCompile("(?i)" + strings.Join(adapter.Native(), "|") + "|anthropic|openai|opus|sonnet|haiku|fable|gpt")

func hits(line string) [][]int {
	lower := func(c byte) bool { return 'a' <= c && c <= 'z' }
	upper := func(c byte) bool { return 'A' <= c && c <= 'Z' }
	var found [][]int
	for _, match := range products.FindAllStringIndex(line, -1) {
		start, end := match[0], match[1]
		if end < len(line) && lower(line[end]) {
			continue
		}
		if start > 0 && (upper(line[start-1]) || lower(line[start-1]) && !upper(line[start])) {
			continue
		}
		found = append(found, match)
	}
	return found
}

func covers(line, text string, start, end int) bool {
	for offset := 0; offset <= start && text != ""; {
		i := strings.Index(line[offset:], text)
		if i < 0 || offset+i > start {
			return false
		}
		offset += i + len(text)
		if offset >= end {
			return true
		}
	}
	return false
}

func (r *runner) checkAgents(files []source, allowed []agentException) bool {
	used := make([]bool, len(allowed))
	found, stale := false, false
	for _, file := range files {
		for i, line := range file.lines {
			bare := false
			for _, hit := range hits(line) {
				covered := false
				for j, entry := range allowed {
					if file.path == entry.path && covers(line, entry.text, hit[0], hit[1]) {
						used[j], covered = true, true
					}
				}
				bare = bare || !covered
			}
			if bare {
				found = true
				r.print(r.out, "%s:%d: %s", file.path, i+1, strings.TrimSpace(line))
			}
		}
	}
	for i, entry := range allowed {
		if !used[i] {
			stale = true
			r.print(r.out, "Stale exception: %s, '%s' (%s)", entry.path, entry.text, entry.why)
		}
	}
	if found {
		r.print(r.out, "Product name outside an adapter. Move it into the adapter or document an exception.")
	}
	if stale {
		r.print(r.out, "Remove stale exceptions from the allowlist.")
	}
	if found || stale {
		return false
	}
	r.print(r.out, "Checked product names in %d files (%d exceptions).", len(files), len(allowed))
	return true
}

func (r *runner) agentNames() (outcome, error) {
	paths, err := sourcePaths(r.root)
	if err != nil {
		return fail, err
	}
	files, err := readSources(r.root, paths, agentSource)
	if err != nil {
		return fail, err
	}
	if !r.checkAgents(files, agentExceptions()) {
		return fail, nil
	}
	return pass, nil
}
