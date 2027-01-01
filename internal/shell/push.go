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

var gitValued = strings.Fields("-C -c --git-dir --work-tree --namespace --exec-path --attr-source --super-prefix --config-env")

// GitCommand consumes global options in order and returns the subcommand
// and its arguments. Pass the words after git. The caller decides how
// options such as -C and --work-tree affect its view of the directory.
func GitCommand(words []string, visit func(flag, value string)) []string {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		flag, value, joined := strings.Cut(words[0], "=")
		words = words[1:]
		if !joined && slices.Contains(gitValued, flag) && len(words) > 0 {
			value, words = words[0], words[1:]
		}
		visit(flag, value)
	}
	return words
}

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
	var found *Push
	dir := ""
	for _, c := range Parse(command) {
		words := c.argv()
		if len(words) == 2 && words[0] == "cd" {
			dir = into(dir, words[1])
			continue
		}
		if len(words) == 0 || filepath.Base(words[0]) != "git" {
			continue
		}
		tree := dir
		args := GitCommand(words[1:], func(flag, value string) {
			if flag == "-C" {
				tree = into(tree, value)
			}
		})
		if len(args) == 0 || args[0] != "push" {
			continue
		}
		if found != nil || strings.ContainsAny(tree, "$`*?") {
			return nil
		}
		if strings.HasPrefix(tree, "~") && tree != "~" && !strings.HasPrefix(tree, "~/") {
			return nil
		}
		push := PushOf(args[1:])
		push.Chdir = tree
		found = &push
	}
	return found
}

var longOptions = strings.Fields("verbose quiet repo all branches mirror delete tags dry-run porcelain force force-with-lease force-if-includes recurse-submodules thin receive-pack exec set-upstream progress prune no-verify follow-tags signed atomic push-option ipv4 ipv6")

// A shortened long option must identify a single option. An exact match
// takes priority over prefixes such as force in force-with-lease.
func pushOption(word string) (string, bool) {
	name, _, _ := strings.Cut(word, "=")
	// Prefixes of "no-" can negate multiple options.
	switch name {
	case "", "n", "no", "no-":
		return "", false
	}
	positive, neg := strings.CutPrefix(name, "no-")
	candidate, enabled, count := "", false, 0
	for _, long := range longOptions {
		on := true
		if long == "no-verify" && !neg {
			long = "verify"
			on = false
		}
		switch {
		case long == name:
			return long, on
		case neg && positive == long:
			return long, !on
		case strings.HasPrefix(long, name):
			candidate, enabled = long, on
		case neg && strings.HasPrefix(long, positive):
			candidate, enabled = long, !on
		default:
			continue
		}
		count++
	}
	if count != 1 {
		return "", false
	}
	return candidate, enabled
}

// PushOf reads the words after git push. ReadPush also tracks changes of directory.
func PushOf(words []string) Push {
	var p Push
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
			name, on := pushOption(long)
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
			consume = p.shortOptions(w)
		} else {
			p.Operands = append(p.Operands, w)
		}
		if consume && len(words) > 0 {
			words = words[1:]
		}
	}
	p.Bulk = p.Bulk || mirror
	// The first operand is the remote. Only later operands are refspecs.
	for i, ref := range p.Operands {
		if i == 0 {
			continue
		}
		p.Force = p.Force || strings.HasPrefix(ref, "+")
		p.Bulk = p.Bulk || ref == ":" || ref == "+:"
	}
	return p
}

// -o takes the rest of the group as its value, or consumes the next word.
func (p *Push) shortOptions(word string) (consumeNext bool) {
	for i, c := range word {
		switch c {
		case 'o':
			return i+1 == len(word)
		case 'f':
			p.Force = true
		case 'd':
			p.Delete = true
		case 'n':
			p.DryRun = true
		}
	}
	return false
}
