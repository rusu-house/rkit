package pr

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/agent"
	"rkit/internal/core"
	"strings"

	"rkit/internal/run"
)

type project struct {
	root, common, key string
	cache             map[string]string
}

func commonDir(path string) string {
	if stat, err := os.Stat(path); err == nil && stat.IsDir() {
		if dir := core.Git(path, "rev-parse", "--path-format=absolute", "--git-common-dir"); dir != "" {
			return core.RealPath(dir)
		}
	}
	return ""
}

var githubRemote = regexp.MustCompile(`^(?:https?://|ssh://)?(?:git@)?github\.com[:/]([^/]+)/([^/]+?)(?:\.git)?/?$`)

func currentProject() project {
	cwd, _ := os.Getwd()
	path := core.RealPath(cmp.Or(agent.ProjectDir(), cwd))
	top := core.Git(path, "rev-parse", "--show-toplevel")
	remote := core.Git(path, "remote", "get-url", "origin")
	p := project{root: path}
	if match := githubRemote.FindStringSubmatch(remote); match != nil {
		p.key = run.RepoKey(match[1], match[2])
	}
	if top != "" {
		p.root = core.RealPath(top)
		p.common = commonDir(path)
	}
	p.cache = map[string]string{path: p.common}
	return p
}

func (p project) origin(dir string) bool {
	return p.key != "" && filepath.Base(filepath.Dir(dir)) == p.key
}

// Worktrees share a Git directory. A deleted worktree may still have a run
// stored under the repository's origin key.
func (p project) sameRepo(dir, cwd string) bool {
	if cwd != "" && p.common != "" {
		path := core.RealPath(cwd)
		if _, ok := p.cache[path]; !ok {
			p.cache[path] = commonDir(path)
		}
		if p.cache[path] == p.common {
			return true
		}
	}
	return p.origin(dir)
}

func (p project) owns(dir, cwd string) bool {
	if cwd != "" {
		rel, err := filepath.Rel(p.root, core.RealPath(cwd))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return p.sameRepo(dir, cwd)
}
