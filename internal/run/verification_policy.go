package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"rkit/internal/core"
	"rkit/internal/shell"
)

const verificationFile = ".rkit/verification.json"

type verificationPolicy struct {
	mode           string
	checks, inputs []string
}

func decodeVerification(data []byte) (verificationPolicy, error) {
	var p verificationPolicy
	bad := fmt.Errorf("Invalid %s on the target branch", verificationFile)
	d := json.NewDecoder(bytes.NewReader(data))
	if t, e := d.Token(); e != nil || t != json.Delim('{') || !utf8.Valid(data) {
		return p, bad
	}
	seen := map[string]bool{}
	for d.More() {
		t, e := d.Token()
		k, _ := t.(string)
		if e != nil || seen[k] {
			return p, bad
		}
		seen[k] = true
		switch k {
		case "mode":
			if d.Decode(&p.mode) != nil {
				return p, bad
			}
		case "checks", "inputs":
			var items []string
			if d.Decode(&items) != nil || items == nil {
				return p, bad
			}
			if k == "checks" {
				p.checks = items
			} else {
				p.inputs = items
			}
		default:
			return p, bad
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return p, bad
	}
	if _, e := d.Token(); e != io.EOF {
		return p, bad
	}
	if p.mode != "off" && ((p.mode != "observe" && p.mode != "enforce") || len(p.checks) == 0) {
		return p, bad
	}
	for _, path := range p.inputs {
		if !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\n\r") {
			return p, bad
		}
	}
	if _, err := validateCommands(p.checks); err != nil {
		return p, bad
	}
	return p, nil
}

// Only remote-tracking refs are eligible. Never fall back to the task branch.
func projectPolicy(cwd string) (object, verificationPolicy, error) {
	var p verificationPolicy
	root, err := core.GitOutput(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		for d := core.RealPath(cwd); ; d = filepath.Dir(d) {
			if _, e := os.Lstat(filepath.Join(d, ".git")); !os.IsNotExist(e) {
				return nil, p, err
			}
			if filepath.Dir(d) == d {
				break
			}
		}
		return nil, p, nil
	}
	top := core.RealPath(strings.TrimSuffix(string(root), "\n"))
	ref := "refs/remotes/origin/main"
	symbolic, e := core.GitOutput(top, "symbolic-ref", "-q", "refs/remotes/origin/HEAD")
	if e == nil {
		ref = strings.TrimSuffix(string(symbolic), "\n")
		if !strings.HasPrefix(ref, "refs/remotes/origin/") {
			return nil, p, errors.New("Invalid origin/HEAD")
		}
	}
	refs, err := core.GitOutput(top, "for-each-ref", "--format=%(refname) %(objectname)", ref, "refs/remotes/origin/HEAD")
	if err != nil {
		return nil, p, err
	}
	base := ""
	for _, line := range strings.Split(string(refs), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if f[0] == "refs/remotes/origin/HEAD" && e != nil {
			return nil, p, errors.New("Invalid origin/HEAD")
		}
		if f[0] == ref {
			base = f[1]
		}
	}
	if base == "" {
		if e == nil {
			return nil, p, errors.New("Fetch the target branch before starting a session")
		}
		return nil, p, nil
	}
	entry, err := core.GitOutput(top, "--no-replace-objects", "ls-tree", "-z", base, "--", verificationFile)
	if err != nil || len(entry) == 0 {
		return nil, p, err
	}
	if !bytes.HasPrefix(entry, []byte("100644 blob ")) {
		return nil, p, errors.New("Expected a regular verification policy file")
	}
	data, err := core.GitOutput(top, "--no-replace-objects", "cat-file", "blob", base+":"+verificationFile)
	if err != nil {
		return nil, p, err
	}
	p, err = decodeVerification(data)
	if err != nil || p.mode == "off" {
		return nil, p, err
	}
	inputs := object{}
	for _, path := range p.inputs {
		b, e := core.GitOutput(top, "--no-replace-objects", "--literal-pathspecs", "ls-tree", "-z", base, "--", path)
		regular := bytes.HasPrefix(b, []byte("100644 blob ")) || bytes.HasPrefix(b, []byte("100755 blob "))
		if e != nil || !regular {
			if p.mode == "observe" {
				inputs[path] = "missing"
				continue
			}
			return nil, p, fmt.Errorf("Missing regular verification input on target: %s", path)
		}
		fields := strings.Fields(string(b))
		inputs[path] = fields[0] + ":" + fields[2]
	}
	return object{"ref": ref, "root": top, "mode": p.mode, "blob": strings.Fields(string(entry))[2], "inputs": inputs}, p, nil
}

func commandKey(command string) string {
	words, _ := shell.Words(command)
	return strings.Join(words, "\x00")
}

func checkGitEnvironment() error {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" || os.Getenv("GIT_INDEX_FILE") != "" {
		return errors.New("Use the project's default Git worktree and index")
	}
	return nil
}

func sessionInit(dir string, o options) (bool, error) {
	if o.text("--kind") != "task" {
		return Init(dir, o)
	}
	if o.text("--cwd") == "" {
		return false, errors.New("A task requires a non-empty project directory")
	}
	if err := checkGitEnvironment(); err != nil {
		return false, err
	}
	cwd, err := filepath.Abs(o.text("--cwd"))
	if err != nil {
		return false, err
	}
	cwd = core.RealPath(cwd)
	o["--cwd"] = []string{cwd}
	meta, p, err := projectPolicy(cwd)
	if err != nil {
		return false, err
	}
	if meta == nil {
		return Init(dir, o)
	}
	manual, err := validateCommands(o.all("--check"))
	if err != nil {
		return false, err
	}
	var observe []string
	for _, c := range p.checks {
		if manual[commandKey(c)] {
			if cwd != meta["root"] {
				return false, errors.New("A project and a local check use the same command in different directories. Start the session at the project root")
			}
			continue
		}
		o["--check"] = append(o["--check"], c)
		if p.mode == "observe" {
			observe = append(observe, c)
		}
	}
	meta["observe"] = observe
	meta["commands"] = p.checks
	return initRecord(dir, o, meta)
}

func policyIssue(r object) error {
	m := core.Obj(r["policy"])
	if m == nil {
		return nil
	}
	top := core.Str(m["root"])
	current, _, err := projectPolicy(core.Str(r["cwd"]))
	if err != nil {
		return err
	}
	for _, k := range []string{"ref", "blob", "root"} {
		if current[k] != m[k] {
			return errors.New("Target verification policy changed. Start a new session")
		}
	}
	for path, oid := range core.Obj(m["inputs"]) {
		file := filepath.Join(top, path)
		info, e := os.Lstat(file)
		if e != nil || !info.Mode().IsRegular() || core.RealPath(file) != file || core.Obj(current["inputs"])[path] != oid {
			return fmt.Errorf("Verification input changed: %s. Restore it or start a new session after the target is updated", path)
		}
		// A check may read from HEAD or the index instead of opening the file.
		modeText, blob, _ := strings.Cut(core.Str(oid), ":")
		index, e := core.GitOutput(top, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", path)
		if e != nil || string(index) != modeText+" "+blob+" 0\t"+path+"\x00" {
			return fmt.Errorf("Verification input differs in the index: %s", path)
		}
		head, e := core.GitOutput(top, "--no-replace-objects", "--literal-pathspecs", "ls-tree", "-z", "HEAD", "--", path)
		if e != nil || string(head) != modeText+" blob "+blob+"\t"+path+"\x00" {
			return fmt.Errorf("Verification input differs at HEAD: %s", path)
		}
		hash, e := core.GitOutput(top, "hash-object", "--no-filters", "--", path)
		mode := "100644"
		if info.Mode()&0100 != 0 {
			mode = "100755"
		}
		if e != nil || mode+":"+strings.TrimSpace(string(hash)) != oid {
			return fmt.Errorf("Restore verification input from the target: %s", path)
		}
	}
	return nil
}

func projectCommand(r object, key string) bool {
	commands := core.Array(core.Obj(r["policy"])["commands"])
	if len(commands) == 0 {
		return false
	}
	target := commandKey(key)
	for _, v := range commands {
		if commandKey(core.Str(v)) == target {
			return true
		}
	}
	return false
}
