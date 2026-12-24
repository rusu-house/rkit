package check

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const skillDir = "shared/skills/"
const exampleSkills = "examples/skills/"

func skillPath(file string) (string, string, string) {
	dir := skillDir
	if strings.HasPrefix(file, exampleSkills) {
		dir = exampleSkills
	}
	folder, rest, _ := strings.Cut(strings.TrimPrefix(file, dir), "/")
	return dir, folder, rest
}

func (r *runner) skillLinks() (outcome, error) {
	files, err := records(r.root, "ls-files", "--", skillDir+"*.md", exampleSkills+"*.md")
	if err != nil {
		return fail, err
	}
	bad := false
	for _, file := range files {
		text, err := r.document(file)
		if err != nil {
			return fail, err
		}
		dir, folder, _ := skillPath(file)
		root := dir + folder
		for _, line := range markdown(text) {
			if line.fenced {
				continue
			}
			for _, target := range links(line.text) {
				if dest, local := resolveLink(file, target); local && dest != root && !strings.HasPrefix(dest, root+"/") {
					r.print(r.out, "%s:%d: %s", file, line.number, target)
					bad = true
				}
			}
		}
	}
	if bad {
		r.print(r.out, "Keep links within the skill directory. Use [[name]] for another skill.")
		return fail, nil
	}
	r.print(r.out, "Verified skill links in %d files.", len(files))
	return pass, nil
}

var (
	skillNameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	importRE    = regexp.MustCompile(`(?:^|\s)@[\pL\pN_./-]+\.md\b`)
	wikiRE      = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
)

func (r *runner) skillShape() (outcome, error) {
	files, err := records(r.root, "ls-files", "--", skillDir, exampleSkills)
	if err != nil {
		return fail, err
	}
	names := map[string]bool{}
	var skills, others []string
	for _, file := range files {
		if !strings.HasSuffix(file, ".md") {
			continue
		}
		dir, folder, rest := skillPath(file)
		if rest == "SKILL.md" {
			skills = append(skills, file)
			// Bundled instructions must not depend on optional examples.
			if dir == skillDir {
				names[folder] = true
			}
		} else {
			others = append(others, file)
		}
	}
	bad := false
	for i, file := range append(skills, others...) {
		text, err := r.document(file)
		if err != nil {
			return fail, err
		}
		report := func(format string, args ...any) {
			bad = true
			r.print(r.out, "%s:"+format, append([]any{file}, args...)...)
		}
		rows := markdown(text)
		raw := textLines(text)
		if i < len(skills) {
			folder := path.Base(path.Dir(file))
			heading := "none"
			for _, row := range rows {
				if !row.fenced && strings.HasPrefix(row.text, "# ") {
					heading = row.text
					break
				}
			}
			checkSkill(folder, fields(text), heading, len(raw), report)
		}
		for _, line := range rows {
			if line.fenced {
				continue
			}
			prose := line.text
			for _, span := range codeSpans(line.text) {
				prose = strings.Replace(prose, span, "", 1)
			}
			if importRE.MatchString(prose) {
				report("%d: replace @path with [[name]] or a relative link", line.number)
			}
			for _, match := range wikiRE.FindAllStringSubmatch(prose, -1) {
				if !names[match[1]] {
					report("%d: unknown skill [[%s]]", line.number, match[1])
				}
			}
		}
		if i >= len(skills) && len(raw) > 300 && !strings.Contains(strings.Join(raw[:40], "\n"), "](#") {
			report(" %d lines. Add a table of contents with anchor links in the first 40 lines.", len(raw))
		}
	}
	if bad {
		r.print(r.out, "See shared/skills/skill-edit/SKILL.md for the required skill format.")
		return fail, nil
	}
	r.print(r.out, "Verified %d skills and %d references.", len(skills), len(others))
	return pass, nil
}

func checkSkill(folder string, front map[string]string, heading string, count int, report func(string, ...any)) {
	if name, ok := front["name"]; !ok {
		report(" Missing name in frontmatter")
	} else if name != folder || !skillNameRE.MatchString(name) {
		report(" Name '%s' must match the folder. Use lowercase letters, digits, and single hyphens.", name)
	}
	desc, ok := front["description"]
	switch {
	case !ok:
		report(" Missing description in frontmatter")
	case strings.HasPrefix(desc, ">") || strings.HasPrefix(desc, "|"):
		report(" Use a single-line description without YAML block markers")
	case utf8.RuneCountInString(desc) > 1024:
		report(" Description has %d characters. Limit: 1024.", utf8.RuneCountInString(desc))
	}
	if count >= 500 {
		report(" %d lines. Move details to references/ to stay below 500 lines.", count)
	}
	if folder != "herdr" && !strings.HasPrefix(heading, "# "+folder+"（") && !strings.HasPrefix(heading, "# "+folder+" (") {
		report(" Expected H1 '# %s (short description)', got %s", folder, heading)
	}
}
