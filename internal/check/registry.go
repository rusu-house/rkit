package check

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"rkit/internal/shell"
	"strings"
	"time"
	"unicode"
)

type step struct {
	name, group, kind, description string
	run                            func() (outcome, error)
	result                         outcome
	took                           time.Duration
}

func (r *runner) steps(span string) []step {
	task := func(name, group, kind, description string, run func() (outcome, error)) step {
		return step{name: name, group: group, kind: kind, description: description, run: run}
	}
	code := func(name, kind, what string, run func() (outcome, error)) step {
		return task(name, "code", kind, what, run)
	}
	program := func(args ...string) func() (outcome, error) {
		return func() (outcome, error) { return r.program(args...) }
	}
	return []step{
		code("shellcheck", "lint", "Shell scripts", program("shellcheck", "rkit.sh", "install.sh", "uninstall.sh", "scripts/release-check.sh", "scripts/native-smoke.sh", "internal/testkit/command.sh")),
		code("json", "lint", "JSON configuration syntax", r.json),
		code("workflows", "lint", "Workflow script syntax", r.workflows),
		code("fmt", "lint", "Go formatting", r.format),
		code("vet", "lint", "Go static analysis", program("go", "vet", "./...")),
		code("tree-shape", "lint", "File length, symlinks, and test scripts", r.treeShape),
		code("imports", "boundary", "Go package dependencies", r.imports),
		code("build", "wiring", "Build the CLI", program("go", "build", "-o", binaryPath, "./cmd/rkit")),
		code("python-tests", "wiring", "Grading and script tests without model calls", r.pythonTests),
		code("hooks-sync", "inventory", "Hook ownership and command registration", r.hooksSync),
		code("bin-paths", "inventory", "Installed binary paths", r.binPaths),
		code("catalog-roles", "inventory", "Hook role coverage", r.catalogRoles),
		code("catalog", "boundary", "List skills, agents, and hooks (--check validates definitions)", func() (outcome, error) { return r.catalog(true) }),
		code("gitignore", "boundary", "Tracked files, exclusions, and skill allowlist", r.gitignore),
		code("agent-names", "boundary", "Agent names outside adapters", r.agentNames),
		code("env-names", "boundary", "Environment variable prefixes and exceptions", r.envNames),
		code("check-public", "lint", "Organization-specific text, paths, and links", r.checkPublic),
		code("issue-refs", "boundary", "Issue and PR numbers and URLs", r.issueRefs),
		code("skill-links", "boundary", "Installed skill links", r.skillLinks),
		code("skill-shape", "lint", "Skill structure and cross-references", r.skillShape),
		code("doc-refs", "inventory", "Document links, headings, paths, and commands", r.docRefs),
		task("gitleaks", "boundary", "boundary", "Secrets in RANGE", func() (outcome, error) { return r.gitleaks(span) }),
		code("tests", "wiring", "Go tests", r.tests),
		task("internal-refs", "boundary", "boundary", "Private references in RANGE and the worktree", func() (outcome, error) { return r.internalRefs(span) }),
	}
}

func (r *runner) checkNames() []string {
	names := []string{"check", "check-code", "check-boundary"}
	for _, s := range r.steps("") {
		names = append(names, s.name)
	}
	return names
}

func (s step) command(span string) string {
	cmd := "go run ./cmd/check " + s.name
	switch s.name {
	case "catalog":
		return cmd + " --check"
	case "internal-refs":
		return "RKIT_SCAN_RANGE=" + shell.Quote(span) + " " + cmd
	case "gitleaks":
		return "gitleaks git --redact " + shell.Quote("--log-opts=-m "+span) + " ."
	}
	return cmd
}

func validRange(span string) error {
	if span == "" || strings.IndexFunc(span, unicode.IsSpace) >= 0 {
		return fmt.Errorf("RANGE must be nonempty and contain no whitespace, got '%s'", span)
	}
	return nil
}

func (r *runner) execute(args []string) (outcome, error) {
	if len(args) == 0 || len(args) > 2 {
		return "", nil
	}
	span, ok := os.LookupEnv("RANGE")
	if !ok {
		span = "origin/main..HEAD"
	}
	switch args[0] {
	case "check", "check-code", "check-boundary":
		list := len(args) == 2 && args[1] == "--list"
		verbose := len(args) == 2 && args[1] == "--verbose"
		if len(args) == 2 && !list && !verbose {
			return "", nil
		}
		var steps []step
		for _, s := range r.steps(span) {
			if args[0] == "check" || args[0] == "check-"+s.group {
				steps = append(steps, s)
			}
		}
		if list {
			for _, s := range steps {
				r.print(r.out, "%-16s %-9s %-12s %s: %s", s.name, s.group, s.kind, s.description, s.command(span))
			}
			return pass, nil
		}
		if args[0] != "check-code" {
			if err := validRange(span); err != nil {
				return fail, err
			}
		}
		return r.run(steps, span, verbose)
	case "catalog":
		if len(args) == 2 && args[1] != "--check" {
			return "", nil
		}
		return r.catalog(len(args) == 2)
	}
	if len(args) != 1 {
		return "", nil
	}
	switch args[0] {
	case "internal-refs":
		return r.internalRefs(os.Getenv("RKIT_SCAN_RANGE"))
	case "gitleaks":
		if err := validRange(span); err != nil {
			return fail, err
		}
	}
	for _, s := range r.steps(span) {
		if s.name == args[0] {
			return s.run()
		}
	}
	return "", nil
}

func (r *runner) run(steps []step, span string, verbose bool) (outcome, error) {
	overall := pass
	for i := range steps {
		s := &steps[i]
		if overall == fail {
			s.result = notRun
			continue
		}
		stdout := r.out
		var details bytes.Buffer
		if !verbose {
			r.out = &details
		}
		r.print(r.out, "==> %s: %s", s.name, s.command(span))
		if r.writeErr != nil {
			return fail, r.writeErr
		}
		start := time.Now()
		result, err := s.run()
		s.took = time.Since(start)
		r.out = stdout
		if !verbose && (err != nil || result != pass) {
			r.print(stdout, "%s", details.String())
		}
		if err != nil {
			r.print(r.stderr, "%v", err)
			result = fail
		}
		s.result = result
		if result != pass {
			overall = result
		}
	}
	if r.writeErr != nil {
		return fail, r.writeErr
	}
	if verbose || overall != pass {
		r.report(r.out, steps)
	} else {
		r.report(io.Discard, steps)
		r.print(r.out, "Checks passed: %d", len(steps))
	}
	return overall, nil
}
