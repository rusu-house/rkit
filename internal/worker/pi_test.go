package worker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPiPrivateFiles(t *testing.T) {
	dir := t.TempDir()
	tree := filepath.Join(dir, "checkout")
	if err := os.Mkdir(tree, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	text := "hello"
	for _, path := range []string{"../other", "/tmp/file", "link/other", ".Git/config", ".env", ".env.local", ".envrc", "a/../b"} {
		if _, err := piFile(tree, path, &text); err == nil {
			t.Errorf("allowed %s", path)
		}
	}
	writer := object{"role": "implementer", "write": true, "model": "provider/model", "effort": "high"}
	responses := []string{`{"write":"note","content":"hello"}`, `{"read":"note"}`, `{"report":"done"}`}
	calls := 0
	report, err := runPi(writer, dir, tree, "task", func(args []string, input string) (string, error) {
		for _, flag := range []string{"--no-tools", "--no-mcp", "--no-extensions", "--no-context-files", "--model", "provider/model", "--thinking", "high"} {
			if !slices.Contains(args, flag) {
				t.Fatal(args)
			}
		}
		if slices.Contains(args, "--continue") != (calls > 0) || calls == 2 && !strings.Contains(input, text) {
			t.Fatal(args, input)
		}
		calls++
		return responses[calls-1], nil
	})
	if err != nil || report != "done" || calls != 3 {
		t.Fatalf("%q: %v", report, err)
	}
	for _, role := range []object{{"role": "investigator", "write": true}, {"role": "implementer", "write": false}} {
		_, err := runPi(role, dir, tree, "task", func([]string, string) (string, error) { return `{"write":"note","content":"changed"}`, nil })
		if err == nil {
			t.Fatal("unexpected write")
		}
	}
	if got, err := os.ReadFile(filepath.Join(tree, "note")); err != nil || string(got) != text {
		t.Fatalf("%q %v", got, err)
	}
}

func TestPiReviewUsesInlineDiff(t *testing.T) {
	dir := t.TempDir()
	report, err := runPi(object{"role": "reviewer"}, dir, filepath.Join(dir, "checkout"), "diff", func(args []string, input string) (string, error) {
		if !slices.Contains(args, "--no-session") || !slices.Contains(args, "--no-tools") || input != "diff" {
			t.Fatal(args, input)
		}
		return "report", nil
	})
	if err != nil || report != "report" {
		t.Fatal(report, err)
	}
}
