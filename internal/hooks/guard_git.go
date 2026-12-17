package hooks

import (
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strings"
)

// indirect matches scripts that leave cwd or compute their paths.
var indirect = regexp.MustCompile(`(?:^|[\s;&|('"])(?:xargs|cd|pushd|parallel)\s|-exec\b|\bGIT_(?:DIR|WORK_TREE|COMMON_DIR|INDEX_FILE)\b|\$\(|` + "`" + `|<\(`)

var shells = strings.Fields("sh bash zsh dash ksh")
var valuedGlobals = strings.Fields("-C -c --git-dir --work-tree --namespace --exec-path --attr-source --super-prefix --config-env")

// gitCall is one git command. Paths are the operands after a "--".
type gitCall struct {
	name, first            string
	flags, operands, paths []string
	moved, dashes          bool
}

func gitCalls(script string) []gitCall {
	var calls []gitCall
	for _, words := range shell.Commands(script) {
		for len(words) > 0 && (slices.Contains(keywords, words[0]) || shell.Assignment(words[0])) {
			words = words[1:]
		}
		for i, word := range words {
			outer := filepath.Base(words[0])
			if i > 0 && words[i-1] != "-exec" && outer != "xargs" && !slices.Contains(wrappers, outer) {
				continue
			}
			name, args := strings.ToLower(filepath.Base(word)), words[i+1:]
			if name == "git" {
				calls = append(calls, readGit(args))
				break
			}
			if name == "eval" {
				calls = append(calls, gitCalls(strings.Join(args, " "))...)
			}
			if slices.Contains(shells, name) {
				for n, flag := range args[:max(len(args)-1, 0)] {
					if strings.HasPrefix(flag, "-") && strings.HasSuffix(flag, "c") {
						calls = append(calls, gitCalls(args[n+1])...)
						break
					}
				}
			}
		}
	}
	return calls
}

func readGit(words []string) gitCall {
	var g gitCall
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		flag, value, joined := strings.Cut(words[0], "=")
		words = words[1:]
		if !joined && slices.Contains(valuedGlobals, flag) && len(words) > 0 {
			value, words = words[0], words[1:]
		}
		switch flag {
		case "-C", "--git-dir", "--work-tree":
			g.moved = true
		case "-c":
			g.moved = g.moved || strings.HasPrefix(strings.ToLower(value), "core.worktree")
		}
	}
	if len(words) == 0 {
		return g
	}
	g.name, words = strings.ToLower(words[0]), words[1:]
	if len(words) > 0 {
		g.first = words[0]
	}
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case w == "":
		case g.dashes:
			g.paths = append(g.paths, w)
		case w == "--":
			g.dashes = true
		case strings.HasPrefix(w, "-"):
			g.flags = append(g.flags, w)
			if w == "-s" || w == "--source" {
				i++
			}
		default:
			g.operands = append(g.operands, w)
		}
	}
	return g
}

// has looks for any of the letters, also in a group such as -qf, or a long flag.
func (g gitCall) has(letters string, long ...string) bool {
	for _, f := range g.flags {
		if strings.HasPrefix(f, "--") {
			name, _, _ := strings.Cut(f, "=")
			if slices.Contains(long, name) {
				return true
			}
			continue
		}
		for _, c := range f[1:] {
			if strings.ContainsRune(letters, c) {
				return true
			}
			// The rest of the word is the value of this flag.
			if strings.ContainsRune("bBcCesu", c) {
				break
			}
		}
	}
	return false
}

// checkoutPaths returns the operands that name files. Git reads the first one as
// a revision if it can.
func (g gitCall) checkoutPaths(cwd string) []string {
	if g.has("bB", "--orphan") {
		return nil
	}
	var paths []string
	for i, p := range g.operands {
		path := strings.IndexAny(p, "./~") == 0 || strings.ContainsAny(p, "*?[:")
		if !path && cwd != "" {
			_, err := os.Lstat(filepath.Join(cwd, p))
			path = err == nil && (i > 0 || core.Git(cwd, "rev-parse", "--verify", "--quiet", p+"^{commit}") == "")
		}
		if path {
			paths = append(paths, p)
		}
	}
	return paths
}

// discards reports whether the command drops uncommitted changes, a stash or a
// branch. Restoring files that are named one by one is allowed.
func (g gitCall) discards(cwd string) bool {
	listed := g.has("", "--pathspec-from-file")
	if g.moved || listed {
		cwd = ""
	}
	switch g.name {
	case "clean":
		return !g.has("n", "--dry-run")
	case "reset":
		return g.has("", "--hard")
	case "checkout":
		if g.has("f", "--force") || listed || g.dashes && cwd == "" {
			return true
		}
		paths := g.paths
		if !g.dashes {
			paths = g.checkoutPaths(cwd)
		}
		return len(paths) > 0 && !namedFiles(paths, cwd)
	case "switch":
		return g.has("f", "--force", "--discard-changes")
	case "restore":
		return (!g.has("S", "--staged") || g.has("W", "--worktree")) && !namedFiles(append(g.operands, g.paths...), cwd)
	case "stash":
		return g.first == "drop" || g.first == "clear"
	case "branch":
		return g.has("D") || g.has("d", "--delete") && g.has("f", "--force")
	case "worktree":
		return g.first == "remove" && g.has("f", "--force")
	}
	return false
}

func namedFiles(paths []string, cwd string) bool {
	if len(paths) == 0 || cwd == "" {
		return false
	}
	for _, p := range paths {
		if strings.ContainsAny(p, "*?[:\\$`~") || strings.HasPrefix(p, "-") {
			return false
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func discards(script, cwd string) bool {
	if indirect.MatchString(script) {
		cwd = ""
	}
	return slices.ContainsFunc(gitCalls(script), func(g gitCall) bool { return g.discards(cwd) })
}
