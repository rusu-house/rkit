package check

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTreeShape(t *testing.T) {
	root := fixture(t)
	var out bytes.Buffer
	r := runner{root: root, out: &out, stderr: &out}
	stage := func() {
		if _, err := git(root, nil, "add", "-f", "--", "."); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"src/a.go", "tests/fixture.json", "a/tests/ordinary_test.go"} {
		write(t, filepath.Join(root, file), strings.Repeat("x\n", 1000))
	}
	stage()
	if result, err := r.treeShape(); err != nil || result != pass {
		t.Fatalf("%v, %v: %s", result, err, &out)
	}
	out.Reset()
	write(t, filepath.Join(root, "src/long.go"), strings.Repeat("x\n", 1000)+"x")
	write(t, filepath.Join(root, "a/tests/script"), "#!/bin/sh\n")
	write(t, filepath.Join(root, "tests/run.py"), "")
	write(t, filepath.Join(root, "tests/run"), "")
	if err := os.Symlink("missing", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	stage()
	if _, err := git(root, nil, "update-index", "--chmod=+x", "tests/run"); err != nil {
		t.Fatal(err)
	}
	if result, err := r.treeShape(); err != nil || result != fail {
		t.Fatalf("%v, %v: %s", result, err, &out)
	}
	for _, want := range []string{"src/long.go: 1001 lines", "link: symlink", "a/tests/script:", "tests/run.py:", "tests/run:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q: %s", want, &out)
		}
	}
}

func TestIgnoreProbes(t *testing.T) {
	p := probes("*\n!crates/*/tests/**/*.rs\n!crates/*/tests/\n!README.md\n**/sessions/\n**/.cache/\nevals/results/\n")
	if !slices.Equal(p.excluded, []string{".cache/README.md", "crates/x/tests/.cache/x.rs", "crates/x/tests/sessions/x.rs", "crates/x/tests/x/.cache/x.rs", "crates/x/tests/x/sessions/x.rs", "sessions/README.md"}) {
		t.Error(p.excluded)
	}
	if !slices.Equal(p.placed, []string{"crates/x/tests/README.md", "crates/x/tests/x.rs"}) {
		t.Error(p.placed)
	}
	pair := "!shared/skills/\n!shared/skills/retro/\n!shared/skills/retro/**\n"
	if bad := probes(pair).unpaired; len(bad) != 0 {
		t.Error(bad)
	}
	for _, bad := range []string{"!shared/skills/*/", "!shared/skills/new/", "!shared/skills/new/**"} {
		if got := probes(pair + bad + "\n").unpaired; !slices.Equal(got, []string{bad}) {
			t.Error(got)
		}
	}
}

func TestIgnoreRules(t *testing.T) {
	root := fixture(t)
	const allow = "!crates/\n!crates/*/\n!crates/*/tests/\n!crates/*/tests/**/\n!crates/*/tests/**/*.rs\n"
	const exclude = "**/sessions/\n**/.cache/\n"
	for _, tc := range []struct {
		rules  string
		want   outcome
		reason string
	}{
		{"*\n" + allow + exclude, pass, ""},
		{"*\n" + exclude + allow, fail, "crates/x/tests/.cache/x.rs"},
		{"*\n" + allow + exclude + "!crates/*/tests/sessions/\n", fail, "crates/x/tests/sessions/x.rs"},
		{"*\n!/README.md\n!claude/\n", pass, ""},
		{"*\n!README.md\n!claude/\n", fail, "claude/README.md"},
		{"*\n!**/README.md\n!claude/\n", fail, "claude/README.md"},
		{"*\n!/**/README.md\n!claude/\n", fail, "claude/README.md"},
		{"*\n!shared/skills/*/\n", fail, "!shared/skills/*/"},
	} {
		write(t, filepath.Join(root, ".gitignore"), tc.rules)
		var out bytes.Buffer
		r := runner{root: root, out: &out, stderr: &out}
		result, err := r.gitignore()
		if err != nil || result != tc.want || !strings.Contains(out.String(), tc.reason) {
			t.Errorf("%q: %v %v %s", tc.rules, result, err, &out)
		}
		if ref := os.Getenv("AI_HARNESS_XTASK_REFERENCE"); ref != "" {
			cmd := exec.Command(ref, "gitignore")
			cmd.Env = append(os.Environ(), "CARGO_MANIFEST_DIR="+filepath.Join(root, "crates", "xtask"))
			rust, err := cmd.CombinedOutput()
			if (err == nil) != (result == pass) || string(rust) != out.String() {
				t.Errorf("%q Rust (%v) %s, Go %s", tc.rules, err, rust, &out)
			}
		}
	}
}

func TestIgnoreRulesRejectInvalidUTF8(t *testing.T) {
	root := fixture(t)
	write(t, filepath.Join(root, ".gitignore"), "*\n")

	// macOS rejects invalid UTF-8 on disk. Git can still track such paths.
	blob, err := git(root, nil, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	entry := []byte("100644 " + strings.TrimSpace(string(blob)) + "\tbad\xffname.txt\x00")
	if _, err := git(root, entry, "update-index", "-z", "--index-info"); err != nil {
		t.Fatal(err)
	}
	r := runner{root: root}
	if _, err := r.gitignore(); err == nil || !strings.Contains(err.Error(), "bad�name.txt") {
		t.Errorf("invalid file name: %v", err)
	}
}
