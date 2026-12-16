package check

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"rkit/internal/core"
	"strconv"
	"strings"
)

type envException struct{ name, why string }

type envFile struct {
	path    string
	node    *ast.File
	imports map[string]string
}

func (f envFile) callee(expr ast.Expr) string {
	switch n := expr.(type) {
	case *ast.SelectorExpr:
		if id, ok := n.X.(*ast.Ident); ok {
			if path, ok := f.imports[id.Name]; ok {
				return path + "." + n.Sel.Name
			}
		}
	case *ast.Ident:
		if f.imports["."] == "os" && (n.Name == "Getenv" || n.Name == "LookupEnv") {
			return "os." + n.Name
		}
		return filepath.Dir(f.path) + "." + n.Name
	}
	return ""
}

type readerSet map[string][]int

func (f envFile) addReaders(readers readerSet) {
	register := func(name string, params *ast.FieldList, body *ast.BlockStmt) {
		if body == nil {
			return
		}
		var names []string
		for _, field := range params.List {
			for _, id := range field.Names {
				names = append(names, id.Name)
			}
		}
		ast.Inspect(body, func(n ast.Node) bool {
			if _, nested := n.(*ast.FuncLit); nested {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			key := f.callee(call.Fun)
			if key != "os.Getenv" && key != "os.LookupEnv" {
				return true
			}
			if id, ok := call.Args[0].(*ast.Ident); ok {
				for i, param := range names {
					if param == id.Name {
						readers[name] = append(readers[name], i)
					}
				}
			}
			return true
		})
	}
	ast.Inspect(f.node, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncDecl:
			if x.Recv == nil {
				register(filepath.Dir(f.path)+"."+x.Name.Name, x.Type.Params, x.Body)
			}
		case *ast.AssignStmt:
			for i, value := range x.Rhs {
				if fn, ok := value.(*ast.FuncLit); ok && i < len(x.Lhs) {
					if name, ok := x.Lhs[i].(*ast.Ident); ok {
						register(f.path+"."+name.Name, fn.Type.Params, fn.Body)
					}
				}
			}
		}
		return true
	})
}

// Read arguments at the parameter positions forwarded to os.Getenv or
// os.LookupEnv, including through project helpers in another source file.
func envReads(files []source) (map[string]string, error) {
	fset := token.NewFileSet()
	readers := readerSet{"os.Getenv": {0}, "os.LookupEnv": {0}}
	var parsed []envFile
	for _, file := range files {
		tree, err := parser.ParseFile(fset, file.path, strings.Join(file.lines, "\n"), parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		f := envFile{file.path, tree, map[string]string{}}
		for _, imp := range tree.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			name := filepath.Base(path)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			f.imports[name] = strings.TrimPrefix(path, "rkit/")
		}
		f.addReaders(readers)
		parsed = append(parsed, f)
	}
	read := map[string]string{}
	for _, file := range parsed {
		ast.Inspect(file.node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			args := readers[file.callee(call.Fun)]
			if id, ok := call.Fun.(*ast.Ident); ok {
				if local, ok := readers[file.path+"."+id.Name]; ok {
					args = local
				}
			}
			for _, i := range args {
				if i >= len(call.Args) {
					continue
				}
				literal, ok := call.Args[i].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					continue
				}
				name, err := strconv.Unquote(literal.Value)
				if err == nil && read[name] == "" {
					read[name] = fmt.Sprintf("%s:%d", file.path, fset.Position(call.Pos()).Line)
				}
			}
			return true
		})
	}
	return read, nil
}

func (r *runner) envNames() (outcome, error) {
	paths, err := sourcePaths(r.root)
	if err != nil {
		return fail, err
	}
	files, err := readSources(r.root, paths, goSource)
	if err != nil {
		return fail, err
	}
	read, err := envReads(files)
	if err != nil {
		return fail, err
	}
	var stale []envException
	for _, entry := range envExceptions {
		if _, ok := read[entry.name]; !ok {
			stale = append(stale, entry)
		}
		delete(read, entry.name)
	}
	const prefix = "RKIT_"
	found := false
	for _, name := range core.SortedKeys(read) {
		if !strings.HasPrefix(name, prefix) {
			found = true
			r.print(r.out, "%s: %s", read[name], name)
		}
	}
	for _, entry := range stale {
		r.print(r.out, "Stale exception: %s (%s)", entry.name, entry.why)
	}
	if found {
		r.print(r.out, "Variable lacks the %s prefix. Use %s or document the external name as an exception.", prefix, prefix)
	}
	if len(stale) > 0 {
		r.print(r.out, "Remove stale exceptions from the allowlist.")
	}
	if found || len(stale) > 0 {
		return fail, nil
	}
	r.print(r.out, "Verified %s environment variable names in %d files (%d exceptions).", prefix, len(files), len(envExceptions))
	return pass, nil
}
