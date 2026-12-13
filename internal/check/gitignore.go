package check

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const skillPrefix = "!shared/skills/"

// Exercise both the empty and nonempty directory matches of each **/.
func variants(pattern string) []string {
	out := []string{""}
	for i, part := range strings.Split(pattern, "**/") {
		if i > 0 {
			var next []string
			for _, v := range out {
				next = append(next, v+"x/", v)
			}
			out = next
		}
		for j := range out {
			out[j] += part
		}
	}
	wildcards := strings.NewReplacer("**", "x", "*", "x", "?", "x")
	for i, s := range out {
		out[i] = wildcards.Replace(s)
	}
	return out
}

func uniqueNames(names []string) []string {
	slices.Sort(names)
	return slices.Compact(names)
}

type ignoreProbes struct {
	excluded, placed, unpaired []string
}

func probes(rules string) ignoreProbes {
	var files, dirs, hidden, skills []string
	for _, raw := range strings.Split(rules, "\n") {
		line := strings.TrimRightFunc(raw, unicode.IsSpace)
		if strings.HasPrefix(line, "**/") && strings.HasSuffix(line, "/") {
			name := strings.TrimSuffix(strings.TrimPrefix(line, "**/"), "/")
			if name != "" && !strings.ContainsAny(name, "/*?[\\") {
				hidden = append(hidden, name)
			}
		}
		if rest, ok := strings.CutPrefix(line, skillPrefix); ok && rest != "" {
			skills = append(skills, rest)
		}
		if !strings.HasPrefix(line, "!") {
			continue
		}
		pattern := strings.TrimLeft(line[1:], "/")
		if pattern == "" || strings.ContainsAny(pattern, "[\\") {
			continue
		}
		if strings.HasSuffix(pattern, "/") {
			dirs = append(dirs, variants(pattern)...)
		} else {
			files = append(files, variants(pattern)...)
		}
	}
	var p ignoreProbes
	var names []string
	for _, file := range files {
		dir, name := filepath.Split(file)
		names = append(names, name)
		for _, hiddenDir := range hidden {
			p.excluded = append(p.excluded, dir+hiddenDir+"/"+name)
		}
	}
	p.excluded = uniqueNames(p.excluded)
	names = uniqueNames(names)
	for _, dir := range uniqueNames(dirs) {
		for _, name := range names {
			p.placed = append(p.placed, dir+name)
		}
	}
	for _, rest := range skills {
		name, _, _ := strings.Cut(rest, "/")
		if strings.ContainsAny(name, "*?[") || !slices.Contains(skills, name+"/") || !slices.Contains(skills, name+"/**") {
			p.unpaired = append(p.unpaired, skillPrefix+rest)
		}
	}
	return p
}

// check-ignore returns 1 when no path is ignored. Verbose records consist
// of four NUL-separated fields and include the last negated match.
func checkIgnore(root string, paths []string, verbose bool) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "check-ignore", "--no-index", "--stdin", "-z")
	if verbose {
		cmd.Args = append(cmd.Args, "--verbose")
	}
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 {
			if stderr.Len() > 0 {
				return nil, fmt.Errorf("git check-ignore failed: %s", strings.TrimSpace(stderr.String()))
			}
			return nil, fmt.Errorf("git check-ignore failed: %w", err)
		}
	}
	if len(data) == 0 {
		return nil, nil
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("git check-ignore output is not UTF-8")
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), nil
}
func (p ignoreProbes) exposed(root string) ([]string, error) {
	ignored, err := checkIgnore(root, p.excluded, false)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, item := range ignored {
		set[item] = true
	}
	var exposed []string
	for _, item := range p.excluded {
		if !set[item] {
			exposed = append(exposed, item)
		}
	}
	return exposed, nil
}

func (p ignoreProbes) strays(root string) ([]string, error) {
	fields, err := checkIgnore(root, p.placed, true)
	if err != nil {
		return nil, err
	}
	if len(fields)%4 != 0 {
		return nil, fmt.Errorf("Truncated git check-ignore output")
	}
	var found []string
	for len(fields) > 0 {
		source, line, pattern, path := fields[0], fields[1], fields[2], fields[3]
		fields = fields[4:]
		rule, ok := strings.CutPrefix(pattern, "!")
		if ok && (!strings.Contains(strings.TrimRight(rule, "/"), "/") || strings.HasPrefix(strings.TrimLeft(rule, "/"), "**/")) {
			found = append(found, fmt.Sprintf("%s (%s:%s, %s)", path, source, line, pattern))
		}
	}
	return found, nil
}

func (r *runner) gitignore() (outcome, error) {
	tracked, err := records(r.root, "ls-files", "--cached", "--ignored", "--exclude-standard")
	if err != nil {
		return fail, err
	}
	rules, why := readText(filepath.Join(r.root, ".gitignore"))
	if why != "" {
		return fail, fmt.Errorf("Cannot read .gitignore: %s", why)
	}
	p := probes(rules)
	kept, err := p.exposed(r.root)
	if err != nil {
		return fail, err
	}
	strays, err := p.strays(r.root)
	if err != nil {
		return fail, err
	}
	result := pass
	report := func(msg string, items []string) {
		if len(items) == 0 {
			return
		}
		result = fail
		r.print(r.out, "%s", msg)
		for _, item := range items {
			r.print(r.out, "  %s", item)
		}
	}
	report("Tracked files matched by ignore rules:", tracked)
	report("History or cache directories exposed. Move exclusions after the allowlist:", kept)
	report("Rules match nested files. Anchor root paths with a leading /:", strays)
	report("Allow each skill with both !shared/skills/<name>/ and !shared/skills/<name>/**:", p.unpaired)
	if result == pass {
		r.print(r.out, "Verified %d ignore rules and path cases.", len(p.excluded)+len(p.placed))
	}
	return result, nil
}
