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

// Keep repository variables from redirecting fixture operations into the caller's tree.
func TestMain(m *testing.M) {
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "GIT_") {
			os.Unsetenv(key)
		}
	}
	os.Exit(m.Run())
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "tester")
	t.Setenv("GIT_AUTHOR_EMAIL", "tester@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "tester")
	t.Setenv("GIT_COMMITTER_EMAIL", "tester@example.invalid")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("RKIT_INTERNAL_PATTERNS", filepath.Join(tmp, "patterns.txt"))
	t.Setenv("RKIT_SCAN_RANGE", "HEAD")
	t.Setenv("RKIT_STRICT_SCAN", "")
	t.Setenv("CI", "")
	root := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "--quiet", "--template=", "-b", "main"}, {"commit", "--quiet", "--allow-empty", "-m", "initial"}} {
		if _, err := git(root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func scan(t *testing.T, root string, want int) string {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Run(root, []string{"internal-refs"}, &out, &stderr)
	if code != want {
		t.Fatalf("exit %d, want %d\n%s\n%s", code, want, &out, &stderr)
	}
	return out.String() + stderr.String()
}

func TestInternalRefs(t *testing.T) {
	root := fixture(t)
	src := os.Getenv("RKIT_INTERNAL_PATTERNS")
	if !strings.Contains(scan(t, root, 1), "Commits missing a pattern scan: 1") {
		t.Error("missing patterns")
	}
	t.Setenv("RKIT_SCAN_RANGE", "HEAD..HEAD")
	if !strings.Contains(scan(t, root, 0), "NOT-RUN") {
		t.Error("empty range")
	}
	t.Setenv("RKIT_STRICT_SCAN", "1")
	scan(t, root, 1)
	write(t, src, "# example\n(?i)kiwi\tfruit\n")
	scan(t, root, 1)
	t.Setenv("RKIT_STRICT_SCAN", "")
	t.Setenv("RKIT_SCAN_RANGE", "missing")
	scan(t, root, 1)
	t.Setenv("RKIT_SCAN_RANGE", "HEAD")
	scan(t, root, 0)
	write(t, src, "ok\n(unreadable\n")
	if strings.Contains(scan(t, root, 1), "unreadable") {
		t.Error("pattern leaked")
	}
	for _, pattern := range []string{`\b日本語\b`, `\<hidden\>`} {
		write(t, src, pattern+"\n")
		if shown := scan(t, root, 1); !strings.Contains(shown, "do not match next to non-ASCII") || strings.Contains(shown, pattern) {
			t.Error(shown)
		}
	}
	write(t, src, "(?i)kiwi\tfruit\nteam-.*-bot\tteam\n(?i)\\bc0[0-9a-z]{8,}\tchannel\n")
	id := "C0" + strings.Repeat("a", 38)
	path := filepath.Join(root, "日本語\tfile.txt")
	write(t, path, "kiwi\r\nteam-"+id+"-bot\n"+id+"\n")
	if _, err := git(root, nil, "add", "--", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, nil, "commit", "-q", "-m", "KIWI"); err != nil {
		t.Fatal(err)
	}
	shown := scan(t, root, 1)
	if strings.Count(shown, ": fruit") != 3 || strings.Count(shown, ": team") != 2 || strings.Contains(shown, ": channel") {
		t.Error(shown)
	}
	write(t, path, "clean\n")
	t.Setenv("CI", "1")
	shown = scan(t, root, 1)
	if strings.Count(shown, ": fruit") != 2 || strings.Contains(shown, " — ") {
		t.Error(shown)
	}
}

func TestPatternsMatchJapaneseText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "patterns.txt")
	for _, tc := range []struct{ pattern, line string }{
		{`(?i)\bacme\b|アクメ`, "see acme"},
		{`(?i)\bacme\b|アクメ`, "アクメ社"},
		{`(?i)account[_\s-]*id\D{0,20}\d{6,}`, "account　id: " + strings.Repeat("１", 6)},
		{`　内部`, "　内部"},
	} {
		write(t, path, tc.pattern+"\n")
		rules, err := loadRules(path)
		if err != nil || !rules[0].matches(tc.line) {
			t.Errorf("%s did not match %s: %v", tc.pattern, tc.line, err)
		}
	}
}

func TestPatternSources(t *testing.T) {
	root := fixture(t)
	home := os.Getenv("HOME")
	for path, count := range map[string]int{"config/rkit/internal-patterns.txt": 1, ".config/rkit/internal-patterns.txt": 2} {
		write(t, filepath.Join(home, path), strings.Repeat("fruit\n", count))
	}
	if !strings.Contains(scan(t, root, 0), "patterns: 1") {
		t.Error("absolute XDG_CONFIG_HOME")
	}
	t.Setenv("XDG_CONFIG_HOME", "relative")
	if !strings.Contains(scan(t, root, 0), "patterns: 2") {
		t.Error("relative XDG_CONFIG_HOME")
	}
	write(t, filepath.Join(root, "internal-patterns.local.txt"), strings.Repeat("fruit\n", 3))
	if !strings.Contains(scan(t, root, 0), "patterns: 3") {
		t.Error("local file")
	}
	write(t, os.Getenv("RKIT_INTERNAL_PATTERNS"), strings.Repeat("fruit\n", 4))
	if !strings.Contains(scan(t, root, 0), "patterns: 4") {
		t.Error("explicit file")
	}
}

func TestBoundary(t *testing.T) {
	root := fixture(t)
	bin := filepath.Join(os.Getenv("HOME"), "bin")
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+strings.TrimSpace(string(out)))
	check := func(span string, want int) string {
		t.Helper()
		t.Setenv("RANGE", span)
		var buf bytes.Buffer
		if code := Run(root, []string{"check-boundary"}, &buf, &buf); code != want {
			t.Fatalf("exit %d want %d\n%s", code, want, &buf)
		}
		return buf.String()
	}
	for _, span := range []string{"", "HEAD HEAD", "HEAD\u3000HEAD"} {
		if !strings.Contains(check(span, 1), "whitespace") {
			t.Error(span)
		}
	}
	if out := check("HEAD", 1); !strings.Contains(out, "gitleaks not found") || !strings.Contains(out, "not-run  internal-refs") {
		t.Error("continued after failed scan")
	}
	stub := filepath.Join(bin, "gitleaks")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(check("HEAD", 1), "Missing patterns") {
		t.Error("scanned without patterns")
	}
	got, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "args"))
	if err != nil || string(got) != "git\n--redact\n--log-opts=-m HEAD\n.\n" {
		t.Errorf("%q, %v", got, err)
	}
	write(t, os.Getenv("RKIT_INTERNAL_PATTERNS"), "fruit")
	check("HEAD", 0)
	if !strings.Contains(check("HEAD..HEAD", 0), "not-run  internal-refs") {
		t.Error("empty range")
	}
}

func TestText(t *testing.T) {
	if !slices.Equal(lines("a\r\nb\rc\vd\x1ce\u2028f\n"), []string{"a", "b", "c", "d", "e", "f"}) {
		t.Error("line breaks")
	}
	if sourcePath("./sub//./../x.txt") != "sub/../x.txt" {
		t.Error("pattern path")
	}
}

func TestHistoryPaths(t *testing.T) {
	root := fixture(t)
	write(t, os.Getenv("RKIT_INTERNAL_PATTERNS"), "matchword")
	write(t, filepath.Join(root, "file.txt"), "other")
	if _, err := git(root, nil, "add", "--", "."); err != nil {
		t.Fatal(err)
	}
	sha, err := gitText(root, "rev-parse", ":file.txt")
	if err != nil {
		t.Fatal(err)
	}
	bad := "bad\xffname.txt"
	if _, err := git(root, nil, "update-index", "--add", "--cacheinfo", "100644,"+strip(sha)+","+bad); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, nil, "commit", "-q", "-m", "add"); err != nil {
		t.Fatal(err)
	}
	if result := scan(t, root, 1); !strings.Contains(result, "git ls-files output is not UTF-8") {
		t.Error(result)
	}
	if _, err := git(root, nil, "update-index", "--force-remove", "--", bad); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, nil, "commit", "-q", "-m", "remove"); err != nil {
		t.Fatal(err)
	}
	if result := scan(t, root, 1); !strings.Contains(result, "git ls-tree output is not UTF-8") {
		t.Error(result)
	}
}

func TestLinkedWorktree(t *testing.T) {
	root := fixture(t)
	tree := filepath.Join(filepath.Dir(root), "linked")
	if _, err := git(root, nil, "worktree", "add", "--quiet", "--detach", tree); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "internal-patterns.local.txt"), "fruit")
	if result := scan(t, tree, 0); !strings.Contains(result, "patterns: 1") {
		t.Error(result)
	}
	write(t, filepath.Join(tree, "internal-patterns.local.txt"), "fruit\nvegetable")
	if result := scan(t, tree, 0); !strings.Contains(result, "patterns: 2") {
		t.Error(result)
	}
}
