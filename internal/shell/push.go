// Package shell reads commands that an agent is about to run and quotes words
// for commands shown to one.
package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var redirect = regexp.MustCompile(`^(?:&>>?|[0-9]?(?:>>|>\||>&|<&|<>|>|<))`)
var descriptor = regexp.MustCompile(`^(?:[0-9]+|-)`)

const safe = `a-zA-Z0-9._/:@+=,%~\x{80}-\x{10ffff}-`

var literalWord = regexp.MustCompile(`^(?:[` + safe + `]|'[ \t` + safe + `]*'|"[ \t` + safe + `]*")+`)
var unquote = strings.NewReplacer("'", "", "\"", "")

// SimpleLine accepts literal words only, with optional trailing redirections.
// It never expands command substitutions or environment variables.
func SimpleLine(command string) ([]string, bool) {
	rest := strings.Trim(command, " \t\n")
	var words []string
	redirected := false
	for rest != "" {
		if op := redirect.FindString(rest); op != "" {
			redirected = true
			rest = rest[len(op):]
			if strings.HasSuffix(op, "&") {
				target := descriptor.FindString(rest)
				if target == "" {
					return nil, false
				}
				rest = rest[len(target):]
				if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
					return nil, false
				}
				rest = strings.TrimLeft(rest, " \t")
				continue
			}
			rest = strings.TrimLeft(rest, " \t")
		} else if redirected {
			return nil, false
		}
		raw := literalWord.FindString(rest)
		if raw == "" || len(rest) > len(raw) && rest[len(raw)] != ' ' && rest[len(raw)] != '\t' {
			return nil, false
		}
		if !redirected {
			words = append(words, unquote.Replace(raw))
		}
		rest = strings.TrimLeft(rest[len(raw):], " \t")
	}
	return words, true
}

type Push struct {
	Chdir                                    string
	Skip                                     string
	Operands                                 []string
	Force, Bulk, DryRun, Delete, Prune, Tags bool
}

func (p Push) Tree(cwd string) string {
	dir := p.Chdir
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(dir, "~"))
	}
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(cwd, dir)
}

var pushName = regexp.MustCompile("(?is)git\\b(?:(?:[^\\s.\\-/:@=+;\\[?]|\\s+(?:[^a-z \\t\\n]|[a-z][a-z0-9-]*[^a-z0-9\\- \\t\\n])).*?)?[\\s'\"{,}\\\\)`\\]]+push(?:[^\\w.\\-/:@+=%~]|$)")

const UnreadablePush = "Run git push alone on one line with literal arguments. Use -F or --body-file for text that mentions push."

// ReadPush distinguishes an absent push (nil,true) from an ambiguous one (nil,false).
func ReadPush(command string) (*Push, bool) {
	var p Push
	words, ok := SimpleLine(command)
	if ok && len(words) > 0 && strings.HasPrefix(strings.TrimLeft(command, " \t\n"), "RKIT_REVIEW_SKIP=") {
		p.Skip = strings.TrimPrefix(words[0], "RKIT_REVIEW_SKIP=")
		words = words[1:]
	}
	if len(words) >= 2 && words[0] == "git" {
		words = words[1:]
		if len(words) > 2 && words[0] == "-C" {
			p.Chdir = words[1]
			words = words[2:]
			if strings.HasPrefix(p.Chdir, "~") && p.Chdir != "~" && !strings.HasPrefix(p.Chdir, "~/") {
				ok = false
			}
		}
		if ok && words[0] == "push" {
			p.parse(words[1:])
			return &p, true
		}
	}
	return nil, !pushName.MatchString(strings.ReplaceAll(WithoutWrittenText(command), "\\\n", ""))
}

var longOptions = strings.Fields("verbose quiet repo all branches mirror delete tags dry-run porcelain force force-with-lease force-if-includes recurse-submodules thin receive-pack exec set-upstream progress prune no-verify follow-tags signed atomic push-option ipv4 ipv6")

func option(word string) (string, bool) {
	name, _, _ := strings.Cut(word, "=")
	positive, neg := strings.CutPrefix(name, "no-")
	candidate, enabled, count := "", false, 0
	for _, long := range longOptions {
		on := true
		if long == "no-verify" && !neg {
			long = "verify"
			on = false
		}
		if long == name {
			return long, on
		}
		if neg && positive == long {
			return long, !on
		}
		if strings.HasPrefix(long, name) {
			candidate, enabled = long, on
		} else if strings.HasPrefix("no-", name) || neg && strings.HasPrefix(long, positive) {
			candidate, enabled = long, !on
		} else {
			continue
		}
		count++
	}
	if count != 1 {
		return "", false
	}
	return candidate, enabled
}

func (p *Push) parse(words []string) {
	mirror := false
	for len(words) > 0 {
		w := words[0]
		words = words[1:]
		if w == "--" || w == "--end-of-options" {
			p.Operands = append(p.Operands, words...)
			break
		}
		consume := false
		if long, ok := strings.CutPrefix(w, "--"); ok {
			name, on := option(long)
			switch name {
			case "all", "branches":
				p.Bulk = on
			case "mirror":
				mirror = on
			case "force":
				p.Force = on
			case "delete":
				p.Delete = on
			case "dry-run":
				p.DryRun = on
			case "prune":
				p.Prune = on
			case "tags":
				p.Tags = on
			case "repo", "push-option", "exec", "receive-pack", "recurse-submodules":
				consume = on && !strings.Contains(w, "=")
			}
		} else if strings.HasPrefix(w, "-") && len(w) > 1 {
			for i, c := range w {
				if c == 'o' {
					consume = i+1 == len(w)
					break
				}
				switch c {
				case 'f':
					p.Force = true
				case 'd':
					p.Delete = true
				case 'n':
					p.DryRun = true
				}
			}
		} else {
			p.Operands = append(p.Operands, w)
		}
		if consume && len(words) > 0 {
			words = words[1:]
		}
	}
	p.Bulk = p.Bulk || mirror
	for i, s := range p.Operands {
		if i > 0 {
			p.Force = p.Force || strings.HasPrefix(s, "+")
			p.Bulk = p.Bulk || s == ":" || s == "+:"
		}
	}
}
