package check

import (
	goscan "go/scanner"
	"go/token"
	"regexp"
	"strings"
)

var issueAnchor = regexp.MustCompile(`\]\(#[^)]*\)`)
var issueNumber = regexp.MustCompile(`(?:^|[^` + wordSet + `&#/])#\p{Nd}+(?:$|[^` + wordSet + `])|github\.com/[` + wordSet + `.-]+/[` + wordSet + `.-]+/(?:issues|pull)/\p{Nd}+`)

func hasIssue(line string) bool {
	return issueNumber.MatchString(issueAnchor.ReplaceAllString(line, "]()"))
}

func (r *runner) issueRefs() (outcome, error) {
	files, err := tracked(r.root)
	if err != nil {
		return fail, err
	}
	count := 0
	bad := false
	for _, file := range files {
		doc := strings.HasSuffix(file, ".md")

		goFile := goSource(file) && !testSource(file)
		if !doc && !goFile {
			continue
		}
		text, err := r.document(file)
		if err != nil {
			return fail, err
		}
		count++
		rows := textLines(text)
		if goFile {
			rows = goComments(text)
		}

		for i, row := range rows {
			if hasIssue(row) {
				bad = true
				r.print(r.out, "%s:%d: %s", file, i+1, strings.TrimSpace(row))
			}
		}
	}
	if bad {
		r.print(r.out, "Replace issue and PR numbers or URLs with a brief description. Numbers differ across repositories.")
		return fail, nil
	}
	r.print(r.out, "Checked issue and PR references in %d files.", count)
	return pass, nil
}

func goComments(text string) []string {
	rows := make([]string, strings.Count(text, "\n")+1)
	file := token.NewFileSet().AddFile("", -1, len(text))
	var s goscan.Scanner
	s.Init(file, []byte(text), func(token.Position, string) {}, goscan.ScanComments)
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.COMMENT {
			continue
		}
		at := file.PositionFor(pos, false).Line - 1
		for i, line := range textLines(lit) {
			rows[at+i] += line
		}
	}
	return rows
}
