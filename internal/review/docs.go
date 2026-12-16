package review

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func instruction(part string) bool {
	switch strings.ToLower(part) {
	case "agents.md", "agents.override.md", "claude.md", "claude.local.md", "gemini.md", "skill.md":
		return true
	}
	return false
}

func document(path string) bool {
	if path == "README.md" {
		return true
	}
	if !strings.HasPrefix(path, "docs/") || !strings.HasSuffix(path, ".md") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
		if instruction(part) {
			return false
		}
	}
	return true
}

func DocumentsOnly(cwd, base, head string) bool {
	return textDiff(cwd, base, head, func(path string, deleted bool) bool { return document(path) })
}

func textDiff(cwd, base, head string, allow func(string, bool) bool) bool {
	span := base + "..." + head
	raw, e := git(cwd, "diff", "--raw", "--no-abbrev", "-z", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", span, "--")
	if e != nil || len(raw) == 0 || raw[len(raw)-1] != 0 {
		return false
	}
	records := bytes.Split(raw[:len(raw)-1], []byte{0})
	if len(records)%2 != 0 {
		return false
	}
	accepted := true
	blobs := map[string]bool{}
	for len(records) > 0 {
		fields := strings.Fields(strings.TrimPrefix(string(records[0]), ":"))
		path := string(records[1])
		if len(fields) < 5 {
			return false
		}
		// Keep going so that a later protected path is never missed.
		if !allow(path, fields[1] == "000000") || !utf8.ValidString(path) {
			accepted = false
		}
		for i, mode := range fields[:2] {
			if mode == "000000" {
				continue
			}
			if mode != "100644" {
				accepted = false
			}
			blobs[fields[i+2]] = true
		}
		records = records[2:]
	}
	if !accepted {
		return false
	}
	for sha := range blobs {
		data, e := git(cwd, "cat-file", "blob", sha)
		if e != nil || !utf8.Valid(data) {
			return false
		}
		for _, c := range data {
			if c == 127 || c < 32 && c != '\n' && c != '\r' && c != '\t' {
				return false
			}
		}
	}
	_, e = git(cwd, "diff", "--no-ext-diff", "--check", span, "--")
	return e == nil
}

func hasBinary(cwd, base, head string) bool {
	stats, err := git(cwd, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", base+"..."+head, "--")
	return err != nil || bytes.HasPrefix(stats, []byte("-\t")) || bytes.Contains(stats, []byte("\x00-\t"))
}

func docsTarget(cmd string) (base, head string, ok bool) {
	if strings.ContainsAny(cmd, ";&|$\x60()<>\\\n") {
		return
	}
	words, valid := shell.Words(strings.TrimSpace(cmd))
	if !valid || len(words) < 2 {
		return
	}
	if words[0] == "git" && words[1] == "push" {
		rest := slices.DeleteFunc(words[2:], func(v string) bool { return v == "-u" || v == "--set-upstream" })
		return "", "", len(rest) == 0 || rest[0] == "origin" && (len(rest) == 1 || len(rest) == 2 && !strings.HasPrefix(rest[1], "-") && !strings.Contains(rest[1], ":"))
	}
	if len(words) < 3 || strings.Join(words[:3], " ") != "gh pr create" {
		return
	}
	for w := words[3:]; len(w) > 0; {
		switch w[0] {
		case "--draft", "-d", "--fill", "--fill-first", "--fill-verbose":
			w = w[1:]
			continue
		}
		if len(w) < 2 {
			return
		}
		switch w[0] {
		case "--base", "-B":
			base = w[1]
		case "--head", "-H":
			if strings.Contains(w[1], ":") {
				return
			}
			head = w[1]
		case "--title", "-t", "--body", "-b", "--body-file", "-F":
			if strings.HasPrefix(w[1], "-") {
				return
			}
		default:
			return
		}
		w = w[2:]
	}
	return base, head, true
}

const refsQuery = "query($owner:String!, $repo:String!, $base:String!, $head:String!) {\n repository(owner:$owner,name:$repo) { nameWithOwner isFork\n   defaultBranchRef { target { oid } }\n   base: ref(qualifiedName:$base) { target { oid } }\n   head: ref(qualifiedName:$head) { target { oid } }\n }}"

func (s site) docsCheck(command, repo, head, defaultBase string) bool {
	base, actual, ok := docsTarget(command)
	if !ok {
		return false
	}
	if base == "" {
		base = value(s.cwd, "config", "--get", "branch."+s.branch+".gh-merge-base")
	}
	ref := defaultBase
	if base != "" {
		ref = "refs/remotes/origin/" + base
	}
	if ref == "" {
		return false
	}
	from := value(s.cwd, "rev-parse", "--verify", ref+"^{commit}")
	if from == "" || !DocumentsOnly(s.cwd, from, head) {
		return false
	}
	return s.plainDestination(repo, actual) && s.remoteMatches(repo, base, from, head)
}

// plainDestination reports whether the command sends only this branch, and
// only to the repository under review.
func (s site) plainDestination(repo, actual string) bool {
	get := func(args ...string) string { return value(s.cwd, args...) }
	if s.verb == "git push" && s.source == "HEAD" {
		switch get("config", "--get", "push.default") {
		case "", "simple", "current", "upstream":
		default:
			return false
		}
		for _, field := range []string{"push", "mirror"} {
			if get("config", "--get-regexp", "^remote\\..*\\."+field+"$") != "" {
				return false
			}
		}
	}
	if get("remote") != "origin" || len(strings.Fields(get("remote", "get-url", "--push", "--all", "origin"))) != 1 || os.Getenv("GH_REPO") != "" || os.Getenv("GH_HOST") != "" {
		return false
	}
	if s.verb != "gh pr create" {
		return true
	}
	if actual == "" {
		actual = get("branch", "--show-current")
	}
	resolved := get("config", "--get", "remote.origin.gh-resolved")
	return actual == s.branch && (resolved == "" || resolved == "base" || strings.EqualFold(resolved, repo))
}

func (s site) remoteMatches(repo, base, from, head string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "api", "graphql", "-f", "query="+refsQuery, "-F", "owner={owner}", "-F", "repo={repo}", "-f", "base=refs/heads/"+base, "-f", "head=refs/heads/"+s.branch)
	cmd.Dir = s.cwd
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	raw, err := core.DecodeJSON(out)
	if err != nil {
		return false
	}
	remote := core.Obj(core.Obj(core.Obj(raw)["data"])["repository"])
	oid := func(key string) string { return core.Str(core.Obj(core.Obj(remote[key])["target"])["oid"]) }
	key := "base"
	if base == "" {
		key = "defaultBranchRef"
	}
	return core.Obj(raw)["errors"] == nil && remote["isFork"] == false && strings.EqualFold(core.Str(remote["nameWithOwner"]), repo) && oid(key) == from && (s.verb != "gh pr create" || oid("head") == head)
}
