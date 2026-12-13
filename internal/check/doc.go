package check

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const commandPosition = `(?:^|&&|\|\||[;|])\s*(?:\$\s+)?(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*`

var (
	docWordRE = regexp.MustCompile(`[^\s"'\x60()\[\],;=|&]+`)
	docPathRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.#-]*)+`)
	docCLI    = regexp.MustCompile(commandPosition + `"?(?:[^\s"]*/)?rkit"?\s+([a-z][a-z0-9-]*)`)
	docXtask  = regexp.MustCompile(commandPosition + `cargo\s+xtask\s+([a-z][a-z0-9-]*)`)
	docCheck  = regexp.MustCompile(commandPosition + `go\s+run\s+\./cmd/check\s+([a-z][a-z0-9-]*)`)
	docMake   = regexp.MustCompile(commandPosition + `make\s+([a-z][a-z0-9-]*)`)
	commentRE = regexp.MustCompile(`(?:^|\s)#.*`)
	targetRE  = regexp.MustCompile(`(?m)^([a-z][a-z0-9-]*):`)
)

type docIndex struct {
	paths, dirs       map[string]bool
	headings          map[string]map[string]bool
	cli, checks, make []string
}

func (r *runner) docRefs() (outcome, error) {
	files, err := tracked(r.root)
	if err != nil {
		return fail, err
	}
	makefile, err := r.document("Makefile")
	if err != nil {
		return fail, fmt.Errorf("Cannot read Makefile: %w", err)
	}
	cli, err := r.commands()
	if err != nil {
		return fail, err
	}
	index := docIndex{paths: map[string]bool{"": true}, dirs: map[string]bool{}, headings: map[string]map[string]bool{}, cli: cli, checks: r.checkNames()}
	for _, match := range targetRE.FindAllStringSubmatch(makefile, -1) {
		index.make = append(index.make, match[1])
	}
	docs := map[string]string{}
	for _, file := range files {
		index.paths[file] = true
		for i, c := range file {
			if c == '/' {
				index.paths[file[:i]] = true
				index.dirs[file[:i]] = true
			}
		}
		if !strings.HasSuffix(file, ".md") {
			continue
		}
		text, err := r.document(file)
		if err != nil {
			return fail, err
		}
		index.headings[file] = anchors(text)
		if file == "README.md" || file == "AGENTS.md" || file == "CLAUDE.md" || strings.HasSuffix(file, "/README.md") {
			docs[file] = text
		}
	}
	bad := false
	for _, file := range sortedKeys(docs) {
		for _, line := range markdown(docs[file]) {
			index.scan(file, line, func(reason, target string) {
				bad = true
				r.print(r.out, "%s:%d: %s: %s", file, line.number, reason, target)
			})
		}
	}
	if bad {
		r.print(r.out, "Update or remove the invalid references above.")
		return fail, nil
	}
	r.print(r.out, "Verified references in %d files.", len(docs))
	return pass, nil
}

func (d docIndex) scan(file string, line mdLine, report func(string, string)) {
	code := []string{line.text}
	if !line.fenced {
		for _, target := range links(line.text) {
			dest, local := resolveLink(file, target)
			if local && !d.paths[dest] {
				report("Broken link", target)
				continue
			}
			path, anchor, ok := strings.Cut(target, "#")
			if !ok {
				continue
			}
			if path == "" {
				dest = file
			} else if !local {
				continue
			}
			if heads := d.headings[dest]; heads != nil && !heads[anchor] {
				report("Missing heading", target)
			}
		}
		code = codeSpans(line.text)
	}
	shell := slices.Contains([]string{"", "bash", "sh", "shell", "console", "zsh"}, strings.ToLower(line.language))
	for _, text := range code {
		for _, word := range docWordRE.FindAllString(text, -1) {
			candidate := docPathRE.FindString(word)
			if candidate == "" || strings.IndexAny(word[len(candidate):], "<{*$?[…") == 0 {
				continue
			}
			path, _, _ := strings.Cut(candidate, "#")
			path = strings.TrimRight(path, "./")
			if i := strings.LastIndexByte(path, '/'); i >= 0 && (d.dirs[path[:i]] || strings.HasPrefix(path, "docs/")) && !d.paths[path] {
				report("Path not found", path)
			}
		}
		if !shell {
			continue
		}
		text = commentRE.ReplaceAllString(text, "")
		for _, registry := range []struct {
			re     *regexp.Regexp
			names  []string
			reason string
		}{
			{docCLI, d.cli, "Unknown rkit command"},
			{docXtask, nil, "Obsolete cargo xtask command"},
			{docCheck, d.checks, "Unknown cmd/check command"},
			{docMake, d.make, "Unknown Makefile target"},
		} {
			for _, match := range registry.re.FindAllStringSubmatch(text, -1) {
				if !slices.Contains(registry.names, match[1]) {
					report(registry.reason, match[1])
				}
			}
		}
	}
}
