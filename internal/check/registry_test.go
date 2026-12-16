package check

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestImports(t *testing.T) {
	root := fixture(t)
	for path, text := range map[string]string{
		"cmd/rkit/cli.go":             "package main\nimport \"rkit/internal/pr\"",
		"internal/core/store_test.go": "package core_test\nimport \"rkit/internal/check\"",
		"internal/core/store.go":      "package core\nimport \"os\"",
		"internal/check/scan.go":      "package check\nimport \"rkit/internal/config\"",
	} {
		write(t, filepath.Join(root, path), text)
	}
	if _, err := git(root, nil, "add", "--", "."); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := Run(root, []string{"imports"}, &out, &out); code != 0 {
		t.Fatal(out.String())
	}
	for path, text := range map[string]string{
		"cmd/rkit/cli.go":               "package main\nimport _ \"rkit/internal/check\"",
		"internal/core/store_darwin.go": "//go:build darwin\npackage core\nimport runner `rkit/internal/run`",
		"internal/dispatch/dev.go":      "package dispatch\nimport . \"rkit/internal/testkit\"",
	} {
		write(t, filepath.Join(root, path), text)
	}
	if _, err := git(root, nil, "add", "--", "."); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := Run(root, []string{"imports"}, &out, &out); code != 1 || strings.Count(out.String(), "cannot import") != 3 || !strings.Contains(out.String(), "go run ./cmd/check imports") || !strings.Contains(out.String(), "Keep core") {
		t.Fatal(out.String())
	}
}

func TestList(t *testing.T) {
	var out bytes.Buffer
	if code := Run(t.TempDir(), []string{"check", "--list"}, &out, &out); code != 0 {
		t.Fatal(out.String())
	}
	var names []string
	for _, row := range lines(out.String()) {
		names = append(names, strings.Fields(row)[0])
	}
	if want := strings.Fields("shellcheck json workflows fmt vet tree-shape imports build python-tests hooks-sync bin-paths catalog-roles catalog gitignore agent-names env-names check-public issue-refs skill-links skill-shape doc-refs gitleaks tests internal-refs"); !slices.Equal(names, want) {
		t.Errorf("%q", names)
	}
}

func TestClosedOutput(t *testing.T) {
	rd, wr := io.Pipe()
	rd.Close()
	defer wr.Close()
	var stderr bytes.Buffer
	if code := Run(t.TempDir(), []string{"check", "--list"}, wr, &stderr); code != 1 || strings.Count(stderr.String(), "Cannot write stdout") != 1 {
		t.Fatalf("status %d, message %q", code, stderr.String())
	}
}

func TestTimings(t *testing.T) {
	var out bytes.Buffer
	r := runner{root: t.TempDir(), out: &out, stderr: &out}
	r.report(&out, []step{{name: "fmt", result: pass, took: 1234 * time.Millisecond}, {name: "tests", result: fail, took: time.Second}, {name: "vet", result: notRun}})
	if !strings.Contains(out.String(), "not-run  vet") {
		t.Error(out.String())
	}
	out.Reset()
	r.report(&out, []step{{name: "fmt", result: fail, took: 2000 * time.Millisecond}, {name: "tests", result: pass, took: time.Second}})
	if strings.Count(out.String(), "previous") != 1 || !strings.Contains(out.String(), "previous 1.2s, +0.8s") {
		t.Error(out.String())
	}
}

func TestCheckOutput(t *testing.T) {
	var out bytes.Buffer
	r := runner{root: t.TempDir(), out: &out, stderr: &out}
	test := func(result outcome, verbose bool, expected string) {
		t.Helper()
		out.Reset()
		steps := []step{{name: "example", run: func() (outcome, error) {
			r.print(r.out, "detail")
			return result, nil
		}}}
		got, err := r.run(steps, "", verbose)
		if err != nil || got != result || !strings.Contains(out.String(), expected) || strings.Contains(out.String(), "detail") != (verbose || result != pass) {
			t.Fatalf("got %s %v %s", got, err, out.String())
		}
	}
	test(pass, false, "Checks passed: 1")
	test(pass, true, "go run ./cmd/check example")
	test(fail, false, "go run ./cmd/check example")
	test(notRun, false, "not-run")
}
