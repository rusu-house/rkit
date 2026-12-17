// Package shell reads commands that an agent is about to run and quotes words
// for commands shown to one.
package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Push struct {
	Chdir                                    string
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

func PushOf(args []string) Push {
	var p Push
	p.parse(args)
	return p
}

var gitValued = strings.Fields("-C -c --git-dir --work-tree --namespace --exec-path --attr-source --super-prefix --config-env")

func into(dir, to string) string {
	if filepath.IsAbs(to) || strings.HasPrefix(to, "~") {
		return to
	}
	return filepath.Join(dir, to)
}

// ReadPush returns the one push that a command runs at its top level, after
// any cd. It returns nil when there is none, more than one, or its tree cannot
// be told.
func ReadPush(command string) *Push {
	var found []Push
	dir := ""
	for _, c := range Parse(command) {
		words := c.Words
		for len(words) > 0 && Assignment(words[0]) {
			words = words[1:]
		}
		if len(words) == 2 && words[0] == "cd" {
			dir = into(dir, words[1])
			continue
		}
		if len(words) == 0 || filepath.Base(words[0]) != "git" {
			continue
		}
		p := Push{Chdir: dir}
		words = words[1:]
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			flag, value, joined := strings.Cut(words[0], "=")
			words = words[1:]
			if !joined && slices.Contains(gitValued, flag) && len(words) > 0 {
				value, words = words[0], words[1:]
			}
			if flag == "-C" {
				p.Chdir = into(p.Chdir, value)
			}
		}
		if len(words) == 0 || words[0] != "push" {
			continue
		}
		p.parse(words[1:])
		found = append(found, p)
	}
	if len(found) != 1 {
		return nil
	}
	tree := found[0].Chdir
	if strings.ContainsAny(tree, "$`*?") || strings.HasPrefix(tree, "~") && tree != "~" && !strings.HasPrefix(tree, "~/") {
		return nil
	}
	return &found[0]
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
