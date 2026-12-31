package install

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var componentPattern = regexp.MustCompile("^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)((?:/[A-Za-z0-9._-]+)*)(?:@([A-Za-z0-9._/][A-Za-z0-9._/-]*))?$")
var skillName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]*$")

func validParts(s string) bool {
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func external(spec, stage string, m marks) *component {
	c := newComponent(filepath.Join(stage, "skills"), "external", spec)
	parts := componentPattern.FindStringSubmatch(spec)
	if parts == nil || !validParts(parts[2]+parts[3]) || strings.Contains(parts[4], "..") {
		c.skip("invalid_spec", "Expected owner/repo[/path][@ref]")
		return c
	}
	repo := filepath.Join(stage, "repo")
	commit, err := fetch(repo, "https://github.com/"+parts[1]+"/"+parts[2]+".git", cmp.Or(parts[4], "HEAD"))
	if err != nil {
		c.skip("fetch_failed", "Fetch failed: "+err.Error())
		return c
	}
	c.report["commit"] = commit
	if err := c.read(repo, commit, strings.TrimPrefix(parts[3], "/"), m); err != nil {
		c.skip("fetch_failed", "Cannot read fetched commit: "+err.Error())
	}
	return c
}
func fetch(repo, url, ref string) (string, error) {
	if err := os.MkdirAll(repo, 0777); err != nil {
		return "", err
	}
	if _, err := git(repo, nil, "init", "--quiet", "--bare", "--template="); err != nil {
		return "", err
	}
	if _, err := git(repo, nil, "fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", url, ref); err != nil {
		return "", err
	}
	commit, err := git(repo, nil, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	return strings.TrimSpace(string(commit)), err
}
func git(repo string, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	argv := []string{"-C", repo, "--git-dir=."}
	token := os.Getenv("GH_TOKEN")
	if token != "" {
		// Git expands the variable inside the helper, so its value never enters argv.
		const credentials = "credential.https://github.com.helper="
		const helper = "!f() { test \"$1\" = get || exit 0; printf 'username=x-access-token\\npassword=%s\\n' \"$GH_TOKEN\"; }; f"
		argv = append(argv, "-c", credentials, "-c", credentials+helper)
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(input)
	clean := core.EnvWithout(os.Environ(), "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR", "GIT_CURL_VERBOSE")
	for _, entry := range clean {
		if !strings.HasPrefix(entry, "GIT_TRACE") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TRACE2=0", "GIT_TRACE2_EVENT=0", "GIT_TRACE2_PERF=0", "GIT_TERMINAL_PROMPT=0")
	b, err := cmd.Output()
	if err == nil {
		return b, nil
	}
	reason := fmt.Sprintf("git %s failed (%s)", args[0], err)
	if failure, ok := err.(*exec.ExitError); ok {
		reason = cmp.Or(strings.TrimSpace(string(failure.Stderr)), strings.TrimSpace(string(b)), reason)
	}
	if token != "" {
		reason = strings.ReplaceAll(reason, token, "***")
	}
	return nil, errors.New(reason)
}

type treeEntry struct {
	path, mode, oid string
	size            uint64
}

func (e treeEntry) validate() error {
	switch e.mode {
	case "100644", "100755":
	case "120000":
		return fmt.Errorf("%s is a symlink", e.path)
	case "160000":
		return fmt.Errorf("%s is a submodule", e.path)
	default:
		return fmt.Errorf("%s is not a regular file (mode %s)", e.path, e.mode)
	}
	if !validParts(e.path) {
		return fmt.Errorf("Invalid path for %s", e.path)
	}
	return nil
}
func (c *component) choose(listing []byte, root string) ([]treeEntry, error) {
	var chosen []treeEntry
	groups := map[string][]treeEntry{}
	complete := map[string]bool{}
	for _, line := range strings.Split(string(listing), "\x00") {
		if line == "" {
			continue
		}
		head, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(head)
		if !ok || len(fields) != 4 {
			return nil, errors.New("Unexpected git ls-tree output")
		}
		if root != "" {
			if path == root {
				c.skip("invalid_component", root+" is not a directory")
				return nil, nil
			}
			path, ok = strings.CutPrefix(path, root+"/")
			if !ok {
				continue
			}
		}
		n, _ := strconv.ParseUint(fields[3], 10, 64)
		entry := treeEntry{path, fields[0], fields[2], n}
		if path == "AGENTS.md" {
			chosen = append(chosen, entry)
			continue
		}
		rest, ok := strings.CutPrefix(path, "skills/")
		if !ok {
			continue
		}
		skill, inside, ok := strings.Cut(rest, "/")
		if !ok {
			continue
		}
		groups[skill] = append(groups[skill], entry)
		if inside == "SKILL.md" {
			complete[skill] = true
		}
	}
	c.names = core.SortedKeys(complete)
	for _, name := range c.names {
		if !skillName.MatchString(name) {
			c.skip("invalid_component", "Invalid skill name: "+name)
			return nil, nil
		}
		chosen = append(chosen, groups[name]...)
	}
	if len(chosen) == 0 {
		c.skip("empty", "No AGENTS.md or skills/<name>/SKILL.md found")
		return nil, nil
	}
	var total uint64
	for _, entry := range chosen {
		if err := entry.validate(); err != nil {
			c.skip("invalid_component", err.Error())
			return nil, nil
		}
		total += entry.size
	}
	if len(chosen) > 2000 || total > 20*1024*1024 {
		c.skip("invalid_component", fmt.Sprintf("Component exceeds 20 MiB or 2000 files (%d bytes, %d files)", total, len(chosen)))
		return nil, nil
	}
	return chosen, nil
}

// Read only selected blobs. Avoid checkout filters, symlinks and submodules.
func (c *component) read(repo, commit, root string, m marks) error {
	args := []string{"ls-tree", "-r", "-z", "-l", commit}
	if root != "" {
		args = append(args, "--", root)
	}
	listing, err := git(repo, nil, args...)
	if err != nil {
		return err
	}
	entries, err := c.choose(listing, root)
	if err != nil || len(entries) == 0 {
		return err
	}
	var ids strings.Builder
	for _, e := range entries {
		ids.WriteString(e.oid + "\n")
	}
	output, err := git(repo, []byte(ids.String()), "cat-file", "--batch")
	if err != nil {
		return err
	}
	for _, e := range entries {
		header, rest, ok := bytes.Cut(output, []byte{'\n'})
		if !ok || e.size >= uint64(len(rest)) {
			return errors.New("Truncated git cat-file output")
		}
		if string(header) != fmt.Sprintf("%s blob %d", e.oid, e.size) || rest[e.size] != '\n' {
			return fmt.Errorf("Cannot read %s: %s", e.oid, header)
		}
		data := rest[:e.size]
		output = rest[e.size+1:]
		if e.path == "AGENTS.md" {
			if !utf8.Valid(data) {
				c.skip("invalid_component", "AGENTS.md must be UTF-8")
				return nil
			}
			text := string(data)
			starts, ends := m.positions(text)
			if len(starts)+len(ends) > 0 {
				c.skip("invalid_component", "Remove managed block markers from AGENTS.md")
				return nil
			}
			c.text = &text
			continue
		}
		path := filepath.Join(c.stage, strings.TrimPrefix(e.path, "skills/"))
		if err := stageFile(path, data, e.mode == "100755"); err != nil {
			c.skip("place_failed", fmt.Sprintf("Cannot stage %s: %v", path, err))
			return nil
		}
	}
	return nil
}
