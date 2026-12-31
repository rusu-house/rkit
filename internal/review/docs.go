package review

import (
	"bytes"
	"rkit/internal/core"
	"strings"
	"unicode/utf8"
)

func instruction(part string) bool {
	switch strings.ToLower(part) {
	case "agents.md", "agents.override.md", "claude.md", "claude.local.md", "gemini.md", "skill.md":
		return true
	}
	return false
}

func document(path string) bool {
	if path == "README.md" {
		return true
	}
	if !strings.HasPrefix(path, "docs/") || !strings.HasSuffix(path, ".md") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
		if instruction(part) {
			return false
		}
	}
	return true
}

func DocumentsOnly(cwd, base, head string) bool {
	return textDiff(cwd, base, head, func(path string, deleted bool) bool { return document(path) })
}

func textDiff(cwd, base, head string, allow func(string, bool) bool) bool {
	span := base + "..." + head
	raw, e := core.GitOutput(cwd, "diff", "--raw", "--no-abbrev", "-z", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", span, "--")
	if e != nil || len(raw) == 0 || raw[len(raw)-1] != 0 {
		return false
	}
	records := bytes.Split(raw[:len(raw)-1], []byte{0})
	if len(records)%2 != 0 {
		return false
	}
	accepted := true
	blobs := map[string]bool{}
	for len(records) > 0 {
		fields := strings.Fields(strings.TrimPrefix(string(records[0]), ":"))
		path := string(records[1])
		if len(fields) < 5 {
			return false
		}
		// Keep going so that a later protected path is never missed.
		if !allow(path, fields[1] == "000000") || !utf8.ValidString(path) {
			accepted = false
		}
		for i, mode := range fields[:2] {
			if mode == "000000" {
				continue
			}
			if mode != "100644" {
				accepted = false
			}
			blobs[fields[i+2]] = true
		}
		records = records[2:]
	}
	if !accepted {
		return false
	}
	for sha := range blobs {
		data, e := core.GitOutput(cwd, "cat-file", "blob", sha)
		if e != nil || !utf8.Valid(data) {
			return false
		}
		for _, c := range data {
			if c == 127 || c < 32 && c != '\n' && c != '\r' && c != '\t' {
				return false
			}
		}
	}
	_, e = core.GitOutput(cwd, "diff", "--no-ext-diff", "--check", span, "--")
	return e == nil
}

func hasBinary(cwd, base, head string) bool {
	stats, err := core.GitOutput(cwd, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", base+"..."+head, "--")
	return err != nil || bytes.HasPrefix(stats, []byte("-\t")) || bytes.Contains(stats, []byte("\x00-\t"))
}
