package check

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// Each entry describes the internal packages a production package can import.
// Keep development tools separate, even when a build tag hides the dependency.
var dependencies = map[string]string{
	".":                    "",
	"internal/advisor":     "agent args config core shell",
	"internal/agent":       "",
	"internal/args":        "",
	"internal/check":       "agent config core shell",
	"internal/config":      "agent core",
	"internal/core":        "agent",
	"internal/dispatch":    ". agent args config core origin run shell worker",
	"internal/hooks":       ". advisor agent args config core memory origin shell worker",
	"internal/install":     ". agent args config core shell",
	"internal/launch":      "agent args config core origin shell",
	"internal/memory":      "agent args core",
	"internal/origin":      "core",
	"internal/pr":          "agent args core dispatch origin review run shell worker",
	"internal/review":      ". args config core dispatch memory origin run shell worker",
	"internal/run":         "agent args config core origin shell worker",
	"internal/shell":       "",
	"internal/worker":      "agent config core shell workertools",
	"internal/workertools": "args core shell",
	"cmd/check":            "check",
	"cmd/rkit":             ". advisor args dispatch hooks install launch memory pr review run workertools",
}

func allowsImport(dir, path string) bool {
	if path != "rkit" && !strings.HasPrefix(path, "rkit/") {
		return true
	}
	for _, dep := range strings.Fields(dependencies[dir]) {
		if dep == "." && path == "rkit" || path == "rkit/internal/"+dep {
			return true
		}
	}
	return false
}

func (r *runner) imports() (outcome, error) {
	paths, err := sourcePaths(r.root)
	if err != nil {
		return fail, err
	}
	files := token.NewFileSet()
	result := pass
	for _, path := range paths {
		if !goSource(path) {
			continue
		}
		file, err := parser.ParseFile(files, filepath.Join(r.root, path), nil, parser.ImportsOnly)
		if err != nil {
			return fail, err
		}
		dir := filepath.Dir(path)
		for _, spec := range file.Imports {
			name, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fail, err
			}
			if !allowsImport(dir, name) {
				r.print(r.out, "%s:%d: %s cannot import %s", path, files.Position(spec.Pos()).Line, dir, name)
				if dir == "internal/core" {
					r.print(r.out, "Keep core independent of run state. Pass values from the caller.")
				}
				result = fail
			}
		}
	}
	if result == pass {
		r.print(r.out, "Package dependencies verified.")
	} else {
		r.print(r.out, "Move this logic into a caller that can import both packages.")
		r.print(r.out, "Retry with go run ./cmd/check imports.")
	}
	return result, nil
}
