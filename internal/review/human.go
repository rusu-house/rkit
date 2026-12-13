package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const policyFile = ".rkit/review.json"

type policy map[string][]string

// Policy comes exclusively from the destination tree, before applying the change.
// Decode keys explicitly so duplicate, misspelled and null rules are rejected.
func readPolicy(cwd, base string) (policy, error) {
	bad := errors.New("Cannot read .rkit/review.json on the target branch")
	path := policyFile
	entry, err := git(cwd, "ls-tree", "-z", base, "--", path)
	if err == nil && len(entry) == 0 {
		path = ".ai-harness/review.json"
		entry, err = git(cwd, "ls-tree", "-z", base, "--", path)
	}
	if err != nil {
		return nil, bad
	}
	if len(entry) == 0 {
		return nil, nil
	}
	if !bytes.HasPrefix(entry, []byte("100644 blob ")) {
		return nil, bad
	}
	data, err := git(cwd, "cat-file", "blob", base+":"+path)
	if err != nil || !bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{")) {
		return nil, bad
	}
	return parsePolicy(data)
}

func parsePolicy(data []byte) (policy, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	invalid := func() error {
		line := bytes.Count(data[:dec.InputOffset()], []byte("\n")) + 1
		return fmt.Errorf("Invalid .rkit/review.json at line %d", line)
	}
	if t, e := dec.Token(); e != nil || t != json.Delim('{') || !utf8.Valid(data) {
		return nil, invalid()
	}
	p := policy{}
	for dec.More() {
		k, e := dec.Token()
		key, _ := k.(string)
		if e != nil || (key != "protected" && key != "routine") || p[key] != nil {
			return nil, invalid()
		}
		if t, e := dec.Token(); e != nil || t != json.Delim('[') {
			return nil, invalid()
		}
		p[key] = []string{}
		for dec.More() {
			t, e := dec.Token()
			path, ok := t.(string)
			if e != nil || !ok {
				return nil, invalid()
			}
			p[key] = append(p[key], path)
		}
		if _, e := dec.Token(); e != nil {
			return nil, invalid()
		}
	}
	if _, e := dec.Token(); e != nil {
		return nil, invalid()
	}
	if _, e := dec.Token(); e != io.EOF {
		return nil, invalid()
	}
	for _, paths := range p {
		for _, path := range paths {
			for _, part := range strings.Split(strings.TrimSuffix(path, "/"), "/") {
				if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "*?[]\\") || strings.IndexFunc(part, unicode.IsControl) >= 0 {
					return nil, errors.New("Use relative paths in review.json. End directories with /.")
				}
			}
		}
	}
	return p, nil
}

func (p policy) matches(key, path string) bool {
	for _, s := range p[key] {
		if path == s || strings.HasSuffix(s, "/") && strings.HasPrefix(path, s) {
			return true
		}
	}
	return false
}

var sensitiveWord = regexp.MustCompile(`(?i)(^|[^a-z0-9])(auth|authn|authz|authentication|authorization|login|oauth|billing|payments?|permissions|credentials?|secrets?|security|migrations?|codeowners)([^a-z0-9]|$)`)

func sensitive(path string) bool {
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") || instruction(part) {
			return true
		}
	}
	return sensitiveWord.MatchString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0
}

func escapedPath(path string) string {
	var b strings.Builder
	for _, r := range path {
		switch r {
		case 0:
			b.WriteString("\\0")
		case '\'':
			b.WriteString("\\'")
		case '"':
			b.WriteString(`\"`)
		case '\n', '\r', '\t', '\\':
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		default:
			if unicode.IsPrint(r) {
				b.WriteRune(r)
			} else {
				fmt.Fprintf(&b, "\\u{%x}", r)
			}
		}
	}
	return b.String()
}

// Assess decides whether a human needs to review this change. A protected
// path takes priority over an earlier unclassified path in the same diff.
func Assess(cwd, base, head string) (object, error) {
	p, err := readPolicy(cwd, base)
	if err != nil {
		return nil, err
	}
	reason := ""
	var file any
	clean := textDiff(cwd, base, head, func(path string, removed bool) bool {
		if sensitive(path) || p.matches("protected", path) {
			if reason != "protected" {
				reason, file = "protected", escapedPath(path)
			}
			return false
		}
		if removed || !document(path) && !p.matches("routine", path) {
			if reason == "" {
				reason, file = "unclassified", path
				if removed {
					reason = "deletion"
				}
			}
			return false
		}
		return true
	})
	if reason == "" {
		reason = "unverified"
		if clean {
			reason = "routine"
		}
	}
	return object{"required": !clean, "enforced": p != nil, "reason": reason, "path": file}, nil
}
