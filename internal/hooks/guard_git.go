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

var otherTree = regexp.MustCompile(`\bGIT_(?:DIR|WORK_TREE|COMMON_DIR|INDEX_FILE)=`)
var shells = strings.Fields("sh bash zsh dash ksh")
var valuedGlobals = strings.Fields("-C -c --git-dir --work-tree --namespace --exec-path --attr-source --super-prefix --config-env")

// gitCall is one git command. Paths are the operands after a "--". An empty
// dir means that its files cannot be checked.
type gitCall struct {
	dir, name, first             string
	args, flags, operands, paths []string
	dashes                       bool
}

func gitCalls(script []shell.Command, dir string) []gitCall {
	var calls []gitCall
	for _, command := range script {
		for _, inner := range slices.Concat(command.Inner, command.Bodies) {
			calls = append(calls, gitCalls(inner, dir)...)
		}
		words := command.Words
		for len(words) > 0 && (slices.Contains(keywords, words[0]) || shell.Assignment(words[0])) {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		outer := filepath.Base(words[0])
		if outer == "cd" || outer == "pushd" || outer == "popd" {
			dir = enter(dir, words[1:]...)
			continue
		}
		wrapped := outer == "xargs" || slices.Contains(wrappers, outer)
		for i, word := range words {
			found := i > 0 && strings.HasPrefix(words[i-1], "-exec")
			if i > 0 && !found && !wrapped {
				continue
			}
			at := dir
			if found || outer == "xargs" {
				at = ""
			}
			name, args := strings.ToLower(filepath.Base(word)), words[i+1:]
			if name == "git" {
				calls = append(calls, readGit(args, at))
				break
			}
			if name == "gh" {
				if options, ok := shell.PRCreateArgs(args); ok {
					calls = append(calls, gitCall{dir: at, name: prCreate, args: options})
				}
				break
			}
			if name == "eval" {
				calls = append(calls, gitCalls(shell.Parse(strings.Join(args, " ")), at)...)
			}
			if slices.Contains(shells, name) {
				for n, flag := range args[:max(len(args)-1, 0)] {
					if strings.HasPrefix(flag, "-") && !strings.HasPrefix(flag, "--") && strings.Contains(flag, "c") {
						calls = append(calls, gitCalls(shell.Parse(args[n+1]), at)...)
						break
					}
				}
			}
		}
	}
	return calls
}

// enter returns the directory after a cd, or nothing if it cannot be told.
func enter(dir string, args ...string) string {
	if len(args) != 1 {
		return ""
	}
	to := args[0]
	if home := os.Getenv("HOME"); home != "" && (to == "~" || strings.HasPrefix(to, "~/")) {
		to = home + to[1:]
	}
	if strings.ContainsAny(to, "$`~*?[") || dir == "" && !filepath.IsAbs(to) {
		return ""
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(dir, to)
	}
	if info, err := os.Stat(to); err != nil || !info.IsDir() {
		return ""
	}
	return to
}

func readGit(words []string, dir string) gitCall {
	g := gitCall{dir: dir}
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		flag, value, joined := strings.Cut(words[0], "=")
		words = words[1:]
		if !joined && slices.Contains(valuedGlobals, flag) && len(words) > 0 {
			value, words = words[0], words[1:]
		}
		switch flag {
		case "-C":
			g.dir = enter(g.dir, value)
		case "--git-dir", "--work-tree":
			g.dir = ""
		case "-c":
			if strings.HasPrefix(strings.ToLower(value), "core.worktree") {
				g.dir = ""
			}
		}
	}
	if len(words) == 0 {
		return g
	}
	g.name, words = strings.ToLower(words[0]), words[1:]
	g.args = words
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
			if w == "-s" || w == "--source" || w == "--conflict" {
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

// checkoutPaths returns the operands that name files. Only the first one can be a
// revision, and Git reads it as one if it can.
func (g gitCall) checkoutPaths() []string {
	if g.has("bB", "--orphan") {
		return nil
	}
	var paths []string
	for i, p := range g.operands {
		path := i > 0 || strings.IndexAny(p, "./~") == 0 || strings.HasSuffix(p, "/") || strings.ContainsAny(p, "*?[:")
		if !path && g.dir != "" {
			path = core.Git(g.dir, "rev-parse", "--verify", "--quiet", p+"^{commit}") == "" && core.Git(g.dir, "ls-files", "--", p) != ""
		}
		if path {
			paths = append(paths, p)
		}
	}
	return paths
}

// movesTo returns the branch that a switch or checkout moves to. It is empty if
// the command does not move or the branch cannot be told.
func (g gitCall) movesTo() string {
	if g.name != "switch" && g.name != "checkout" || g.dashes || len(g.operands) == 0 || g.has("d", "--detach") {
		return ""
	}
	if g.name == "checkout" && !g.has("bB", "--orphan") && (len(g.operands) > 1 || len(g.checkoutPaths()) > 0) {
		return ""
	}
	return g.operands[0]
}

// discards reports whether the command drops uncommitted changes, a stash or a
// branch. Restoring files that are named one by one is allowed.
func (g gitCall) discards() bool {
	listed := g.has("", "--pathspec-from-file")
	switch g.name {
	case "clean":
		return !g.has("n", "--dry-run")
	case "reset":
		return g.has("", "--hard")
	case "checkout":
		if g.has("f", "--force") || listed || g.dashes && g.dir == "" {
			return true
		}
		paths := g.paths
		if !g.dashes {
			paths = g.checkoutPaths()
		}
		return len(paths) > 0 && !namedFiles(paths, g.dir)
	case "switch":
		return g.has("f", "--force", "--discard-changes")
	case "restore":
		return (!g.has("S", "--staged") || g.has("W", "--worktree")) && (listed || !namedFiles(append(g.operands, g.paths...), g.dir))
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

func gitScript(script, cwd string) []gitCall {
	calls := gitCalls(shell.Parse(script), cwd)
	if otherTree.MatchString(script) {
		for i := range calls {
			calls[i].dir = ""
		}
	}
	return calls
}
