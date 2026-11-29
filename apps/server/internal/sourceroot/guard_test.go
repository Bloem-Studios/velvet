package sourceroot

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// filesystemCalls are the os and filepath functions that read, open or build
// a path on disk.
var filesystemCalls = map[string]map[string]bool{
	"os": {"Open": true, "OpenFile": true, "OpenRoot": true, "Stat": true, "Lstat": true, "ReadDir": true,
		"ReadFile": true, "Readlink": true},
	"filepath": {"EvalSymlinks": true, "Join": true, "Abs": true, "Rel": true},
}

// sourceLocatorFields are a library source's locator as a source row carries
// it (Locator) and as a location carries it (SourceRoot).
var sourceLocatorFields = map[string]bool{"Locator": true, "SourceRoot": true}

// allowedLocatorReads are the production files that may pass a source locator
// to a filesystem call directly, each with its reason. None does now.
var allowedLocatorReads = map[string]string{}

// guardFunction is a function or method of the package under analysis.
type guardFunction struct {
	file   string
	params []string
	body   *ast.BlockStmt
}

// guardPackage is one package's analysis: its functions by name, the
// parameters a call hands a locator, and which functions return one.
type guardPackage struct {
	files   *token.FileSet
	imports map[string]bool   // package names any file imports
	aliases map[string]string // package variables assigned a package function
	byName  map[string][]*guardFunction
	params  map[*guardFunction]map[int]bool
	returns map[string]*returnSummary
	reads   map[string]bool
}

// returnSummary is what a package function returns: a locator whatever it is
// given (always), or one it is given in a parameter (passes).
type returnSummary struct {
	always bool
	passes map[int]bool
}

// locatorReads lists the filesystem calls in one Go file whose arguments carry
// a library source locator (packageLocatorReads, for a one-file package).
func locatorReads(name string, source []byte) ([]string, error) {
	return packageLocatorReads(map[string][]byte{name: source})
}

// packageLocatorReads lists the filesystem calls in a package's files whose
// arguments carry a library source locator: the field itself; a local assigned
// from it, through any chain of assignments; the parameter of a function,
// method or closure of the package that some call hands one, followed through
// as many calls as it takes; or what a function of the package returns from
// one. A value a sourceroot call returns is the resolver's and carries
// nothing, and a locator put into a locator field of a struct is followed as
// that field.
func packageLocatorReads(sources map[string][]byte) ([]string, error) {
	analysis := &guardPackage{files: token.NewFileSet(), imports: map[string]bool{},
		byName: map[string][]*guardFunction{}, aliases: map[string]string{}, params: map[*guardFunction]map[int]bool{},
		returns: map[string]*returnSummary{}, reads: map[string]bool{}}
	var all []*guardFunction
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		file, err := parser.ParseFile(analysis.files, name, sources[name], 0)
		if err != nil {
			return nil, err
		}
		for _, spec := range file.Imports {
			path := strings.Trim(spec.Path.Value, `"`)
			imported := path[strings.LastIndex(path, "/")+1:]
			if spec.Name != nil {
				imported = spec.Name.Name
			}
			analysis.imports[imported] = true
		}
		for _, declaration := range file.Decls {
			if group, ok := declaration.(*ast.GenDecl); ok {
				for _, spec := range group.Specs {
					if value, ok := spec.(*ast.ValueSpec); ok && len(value.Names) == len(value.Values) {
						for i, expression := range value.Values {
							if target, ok := expression.(*ast.Ident); ok {
								analysis.aliases[value.Names[i].Name] = target.Name
							}
						}
					}
				}
			}
			if function, ok := declaration.(*ast.FuncDecl); ok && function.Body != nil {
				entry := &guardFunction{file: name, params: parameterNames(function.Type), body: function.Body}
				analysis.byName[function.Name.Name] = append(analysis.byName[function.Name.Name], entry)
				all = append(all, entry)
			}
		}
	}
	nameOf := map[*guardFunction]string{}
	for name, functions := range analysis.byName {
		for _, function := range functions {
			nameOf[function] = name
		}
	}
	// What each function returns, given nothing or one parameter, until no
	// summary grows; the reads found meanwhile are discarded.
	analysis.reads = map[string]bool{}
	for grown := true; grown; {
		grown = false
		for _, function := range all {
			summary := analysis.returns[nameOf[function]]
			if summary == nil {
				summary = &returnSummary{passes: map[int]bool{}}
				analysis.returns[nameOf[function]] = summary
			}
			if _, returns := analysis.body(function.file, function.body, map[string]bool{},
				map[*ast.FuncLit]map[int]bool{}, nil); returns && !summary.always {
				summary.always, grown = true, true
			}
			for index, param := range function.params {
				if param == "" || param == "_" || summary.passes[index] {
					continue
				}
				if _, returns := analysis.body(function.file, function.body, map[string]bool{param: true},
					map[*ast.FuncLit]map[int]bool{}, nil); returns {
					summary.passes[index], grown = true, true
				}
			}
		}
	}
	analysis.reads = map[string]bool{}
	queued := map[*guardFunction]bool{}
	var queue []*guardFunction
	enqueue := func(function *guardFunction) {
		if !queued[function] {
			queued[function] = true
			queue = append(queue, function)
		}
	}
	for _, function := range all {
		enqueue(function)
	}
	for len(queue) > 0 {
		function := queue[0]
		queue = queue[1:]
		queued[function] = false
		initial := map[string]bool{}
		for index := range analysis.params[function] {
			if index < len(function.params) && function.params[index] != "" {
				initial[function.params[index]] = true
			}
		}
		calls, _ := analysis.body(function.file, function.body, initial, map[*ast.FuncLit]map[int]bool{}, nil)
		for _, call := range calls {
			for _, callee := range analysis.byName[call.name] {
				if call.argument >= len(callee.params) {
					continue
				}
				if analysis.params[callee] == nil {
					analysis.params[callee] = map[int]bool{}
				}
				if !analysis.params[callee][call.argument] {
					analysis.params[callee][call.argument] = true
					enqueue(callee)
				}
			}
		}
	}
	list := make([]string, 0, len(analysis.reads))
	for read := range analysis.reads {
		list = append(list, read)
	}
	sort.Strings(list)
	return list, nil
}

// taintedCall is a call that hands a locator to a package function's argument.
type taintedCall struct {
	name     string
	argument int
}

func parameterNames(function *ast.FuncType) []string {
	var names []string
	if function.Params == nil {
		return names
	}
	for _, field := range function.Params.List {
		if len(field.Names) == 0 {
			names = append(names, "")
			continue
		}
		for _, name := range field.Names {
			names = append(names, name.Name)
		}
	}
	return names
}

// body finds, in one function body with some locals already tainted, the
// filesystem calls a locator reaches (into reads) and the closures it reaches
// (analyzed in place). It returns the package-function calls a locator reaches
// and whether the body returns one.
func (analysis *guardPackage) body(name string, body *ast.BlockStmt, initial map[string]bool,
	closuresSeen map[*ast.FuncLit]map[int]bool, enclosing map[string]*ast.FuncLit) ([]taintedCall, bool) {
	tainted := map[string]bool{}
	for local := range initial {
		tainted[local] = true
	}
	// A closure sees the closures bound around it.
	closures := map[string]*ast.FuncLit{}
	for local, literal := range enclosing {
		closures[local] = literal
	}
	for changed := true; changed; {
		changed = false
		taint := func(target ast.Expr) {
			if ident, ok := target.(*ast.Ident); ok && ident.Name != "_" && !tainted[ident.Name] {
				tainted[ident.Name], changed = true, true
			}
		}
		ast.Inspect(body, func(node ast.Node) bool {
			switch statement := node.(type) {
			case *ast.AssignStmt:
				for index, target := range statement.Lhs {
					value := statement.Rhs[0]
					if len(statement.Rhs) == len(statement.Lhs) {
						value = statement.Rhs[index]
					}
					if literal, ok := value.(*ast.FuncLit); ok {
						if ident, ok := target.(*ast.Ident); ok {
							closures[ident.Name] = literal
						}
						continue
					}
					if analysis.carries(value, tainted) {
						taint(target)
					}
				}
			case *ast.ValueSpec:
				for index, target := range statement.Names {
					if index < len(statement.Values) {
						if literal, ok := statement.Values[index].(*ast.FuncLit); ok {
							closures[target.Name] = literal
							continue
						}
					}
					if index < len(statement.Values) && analysis.carries(statement.Values[index], tainted) {
						taint(target)
					} else if len(statement.Values) == 1 && analysis.carries(statement.Values[0], tainted) {
						taint(target)
					}
				}
			case *ast.RangeStmt:
				if analysis.carries(statement.X, tainted) && statement.Value != nil {
					taint(statement.Value)
				}
			}
			return true
		})
	}
	var calls []taintedCall
	analyzeClosure := func(literal *ast.FuncLit, arguments []ast.Expr) {
		params := parameterNames(literal.Type)
		inner := map[string]bool{}
		for local := range tainted {
			inner[local] = true
		}
		grown := false
		for index, argument := range arguments {
			if index < len(params) && params[index] != "" && analysis.carries(argument, tainted) {
				if closuresSeen[literal] == nil {
					closuresSeen[literal] = map[int]bool{}
				}
				if !closuresSeen[literal][index] {
					closuresSeen[literal][index], grown = true, true
				}
				inner[params[index]] = true
			}
		}
		if grown {
			inside, _ := analysis.body(name, literal.Body, inner, closuresSeen, closures)
			calls = append(calls, inside...)
		}
	}
	handOn := func(callee string, arguments []ast.Expr) {
		callee = analysis.functionName(callee)
		for index, argument := range arguments {
			if analysis.carries(argument, tainted) {
				calls = append(calls, taintedCall{name: callee, argument: index})
			}
		}
	}
	returns := false
	var visit func(node ast.Node) bool
	visit = func(node ast.Node) bool {
		switch value := node.(type) {
		case *ast.FuncLit:
			// A closure's returns are its own; its calls are still this body's.
			ast.Inspect(value.Body, func(inner ast.Node) bool {
				if _, isReturn := inner.(*ast.ReturnStmt); isReturn {
					return true
				}
				return visitCall(inner, analysis, tainted, closures, analyzeClosure, handOn, name)
			})
			return false
		case *ast.ReturnStmt:
			for _, result := range value.Results {
				if analysis.carries(result, tainted) {
					returns = true
				}
			}
		}
		return visitCall(node, analysis, tainted, closures, analyzeClosure, handOn, name)
	}
	ast.Inspect(body, visit)
	return calls, returns
}

// visitCall looks at one call: a filesystem call a locator reaches is a read;
// a closure or package function it reaches is followed.
func visitCall(node ast.Node, analysis *guardPackage, tainted map[string]bool, closures map[string]*ast.FuncLit,
	analyzeClosure func(*ast.FuncLit, []ast.Expr), handOn func(string, []ast.Expr), name string) bool {
	call, ok := node.(*ast.CallExpr)
	if !ok {
		return true
	}
	switch function := call.Fun.(type) {
	case *ast.FuncLit:
		analyzeClosure(function, call.Args)
	case *ast.Ident:
		if literal, ok := closures[function.Name]; ok {
			analyzeClosure(literal, call.Args)
		}
		handOn(function.Name, call.Args)
	case *ast.SelectorExpr:
		if pkg, ok := function.X.(*ast.Ident); ok && filesystemCalls[pkg.Name][function.Sel.Name] {
			for _, argument := range call.Args {
				if analysis.carries(argument, tainted) {
					position := analysis.files.Position(call.Pos())
					analysis.reads[fmt.Sprintf("%s:%d: %s.%s", name, position.Line, pkg.Name, function.Sel.Name)] = true
					break
				}
			}
			return true
		}
		handOn(function.Sel.Name, call.Args)
	}
	return true
}

// packageCall reports a call to a function or method of the package itself.
func (analysis *guardPackage) packageCall(call *ast.CallExpr) (string, bool) {
	switch function := call.Fun.(type) {
	case *ast.Ident:
		name := analysis.functionName(function.Name)
		_, ok := analysis.byName[name]
		return name, ok
	case *ast.SelectorExpr:
		if pkg, ok := function.X.(*ast.Ident); ok && analysis.imports[pkg.Name] {
			return "", false // another package's function
		}
		_, ok := analysis.byName[function.Sel.Name]
		return function.Sel.Name, ok
	}
	return "", false
}

func (analysis *guardPackage) functionName(name string) string {
	seen := map[string]bool{}
	for analysis.aliases[name] != "" && !seen[name] {
		seen[name] = true
		name = analysis.aliases[name]
	}
	return name
}

// carries reports an expression that holds a source locator: the field, a
// tainted local, or a package function's result when its summary returns
// one, outside
// any sourceroot call (or object store call: a managed store is not a path)
// and outside a locator field of a struct literal (that field is followed by
// name wherever it is read).
func (analysis *guardPackage) carries(expression ast.Expr, tainted map[string]bool) bool {
	found := false
	ast.Inspect(expression, func(node ast.Node) bool {
		if found {
			return false
		}
		switch value := node.(type) {
		case *ast.FuncLit:
			return false // a closure value is followed where it is called
		case *ast.KeyValueExpr:
			if key, ok := value.Key.(*ast.Ident); ok && sourceLocatorFields[key.Name] {
				return false
			}
		case *ast.CallExpr:
			if selector, ok := value.Fun.(*ast.SelectorExpr); ok {
				// A SHA-256 digest cannot name the original source path. Cache
				// keys may depend on source facts without carrying its locator.
				if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == "sha256" && selector.Sel.Name == "Sum256" {
					return false
				}
				if pkg, ok := selector.X.(*ast.Ident); ok && (pkg.Name == "sourceroot" || pkg.Name == "assetstore") {
					return false // the resolver's result, or an object store's own copy
				}
				if store, ok := selector.X.(*ast.SelectorExpr); ok && store.Sel.Name == "AssetStore" {
					return false // an object store's own local copy, not a path under the locator
				}
			}
			if callee, ok := analysis.packageCall(value); ok {
				// Its result carries a locator only as its summary says; its
				// arguments are followed into it.
				if summary := analysis.returns[callee]; summary != nil {
					found = summary.always
					for index, argument := range value.Args {
						if summary.passes[index] && analysis.carries(argument, tainted) {
							found = true
						}
					}
				}
				return false
			}
		case *ast.SelectorExpr:
			if sourceLocatorFields[value.Sel.Name] {
				found = true
				return false
			}
		case *ast.Ident:
			if tainted[value.Name] {
				found = true
			}
		}
		return true
	})
	return found
}

// locator only through this package.
func TestSourceLocatorsAreReadOnlyThroughTheResolver(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var violations []string
	packages := map[string]map[string][]byte{}
	for _, tree := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			name := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
			if entry.IsDir() {
				if name == "internal/sourceroot" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			if _, allowed := allowedLocatorReads[name]; allowed {
				return nil
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			directory := filepath.Dir(name)
			if packages[directory] == nil {
				packages[directory] = map[string][]byte{}
			}
			packages[directory][name] = content
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, files := range packages {
		reads, err := packageLocatorReads(files)
		if err != nil {
			t.Fatal(err)
		}
		violations = append(violations, reads...)
	}
	sort.Strings(violations)
	for _, violation := range violations {
		t.Errorf("a source locator read outside internal/sourceroot: %s", violation)
	}
	for name, reason := range allowedLocatorReads {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("%s is allowed without a reason", name)
		}
	}
}

// Each way of handing a locator to a filesystem
// call is caught, and the resolver's result is not.
func TestTheGuardCatchesEveryBypassShape(t *testing.T) {
	caught := map[string]string{
		"the field":           `os.Stat(source.Locator)`,
		"a location's root":   `os.Open(location.SourceRoot)`,
		"a local":             "root := source.Locator\n\tos.ReadDir(root)",
		"a var declaration":   "var root = location.SourceRoot\n\tfilepath.Abs(root)",
		"a chain":             "a := source.Locator\n\tb := a + \"/x\"\n\tc := b\n\tos.Lstat(c)",
		"a multi-assignment":  "root, n := source.Locator, 1\n\t_ = n\n\tos.OpenFile(root, 0, 0)",
		"a join argument":     `filepath.Join(source.Locator, "x")`,
		"a second argument":   `filepath.Rel("/", location.SourceRoot)`,
		"a nested expression": `os.ReadFile(strings.TrimSpace(source.Locator) + "/x")`,
		"a closure":           "root := source.Locator\n\tfunc() { os.OpenRoot(root) }()",
		"a reassignment":      "var root string\n\troot = source.Locator\n\tfilepath.EvalSymlinks(root)",
		"a readlink":          `os.Readlink(source.Locator)`,
	}
	for shape, body := range caught {
		reads, err := locatorReads("bypass.go", []byte("package p\n\nfunc f() {\n\t"+body+"\n}\n"))
		if err != nil {
			t.Fatalf("%s: %v", shape, err)
		}
		if len(reads) == 0 {
			t.Errorf("the guard missed %s: %s", shape, body)
		}
	}
	for call := range filesystemCalls["os"] {
		if reads, _ := locatorReads("call.go", []byte("package p\n\nfunc f() {\n\tos."+call+"(source.Locator)\n}\n")); len(reads) == 0 {
			t.Errorf("the guard missed os.%s", call)
		}
	}
	for call := range filesystemCalls["filepath"] {
		if reads, _ := locatorReads("call.go", []byte("package p\n\nfunc f() {\n\tfilepath."+call+"(source.Locator)\n}\n")); len(reads) == 0 {
			t.Errorf("the guard missed filepath.%s", call)
		}
	}
	// Through parameters.
	throughParameters := map[string]string{
		"a package function alias": "var read = open\n\nfunc open(path string) { os.Open(path) }\n\nfunc f() { read(source.Locator) }",
		"a helper's parameter":     "func open(path string) { os.Open(path) }\n\nfunc f() { open(source.Locator) }",
		"a method's parameter": "type opener struct{}\n\nfunc (opener) open(path string) { os.Stat(path) }\n\n" +
			"func f(o opener) { o.open(location.SourceRoot) }",
		"two helpers deep": "func outer(root string) { inner(\"x\", root) }\n\nfunc inner(_ string, path string) " +
			"{ filepath.EvalSymlinks(path) }\n\nfunc f() { outer(source.Locator) }",
		"a closure's parameter": "func f() {\n\topen := func(path string) { os.Lstat(path) }\n\topen(source.Locator)\n}",
		"an immediate closure":  "func f() {\n\tfunc(path string) { os.ReadDir(path) }(location.SourceRoot)\n}",
		"a helper's result": "func root(s Source) string { return s.Locator }\n\n" +
			"func f() { os.Open(root(source)) }",
		"a helper passing it on": "func same(path string) string { return path }\n\n" +
			"func f() { p := same(location.SourceRoot); os.Stat(p) }",
		"a closure forwarding to a closure": "func f() {\n\tread := func(path string) { os.Stat(path) }\n" +
			"\tforward := func(root string) { read(root) }\n\tforward(source.Locator)\n}",
		"a closure via a local": "func f() {\n\troot := source.Locator\n\tvar read = func(p string) { os.ReadFile(p) }\n\tread(root)\n}",
	}
	for shape, declarations := range throughParameters {
		reads, err := locatorReads("parameters.go", []byte("package p\n\n"+declarations+"\n"))
		if err != nil {
			t.Fatalf("%s: %v", shape, err)
		}
		if len(reads) == 0 {
			t.Errorf("the guard missed %s:\n%s", shape, declarations)
		}
	}
	split, err := packageLocatorReads(map[string][]byte{
		"helper.go": []byte("package p\n\nfunc open(path string) { os.Open(path) }\n"),
		"caller.go": []byte("package p\n\nfunc f() { open(source.Locator) }\n"),
	})
	if err != nil || len(split) == 0 {
		t.Errorf("the guard missed a helper in another file of the package: %v, %v", split, err)
	}
	if reads, _ := locatorReads("clean.go", []byte("package p\n\nfunc open(path string) { os.Open(path) }\n\n"+
		"func f() {\n\troot, _ := sourceroot.Resolve(source.Locator)\n\topen(root)\n}\n")); len(reads) != 0 {
		t.Errorf("the guard flagged a helper given the resolver's root: %v", reads)
	}
	if reads, _ := locatorReads("clean.go", []byte("package p\n\n"+
		"func secure(location Location) string {\n\troot, _ := sourceroot.Resolve(location.SourceRoot)\n"+
		"\treturn sourceroot.Path(root, location.RelativePath)\n}\n\n"+
		"func f(root, relative string) { p := secure(Location{SourceRoot: root, RelativePath: relative}); os.Open(p) }\n\n"+
		"func g() { f(source.Locator, \"x\") }\n")); len(reads) != 0 {
		t.Errorf("the guard flagged a locator put in a struct for the resolver: %v", reads)
	}
	if reads, _ := locatorReads("clean.go", []byte("package p\n\nfunc prefix(path string) string { return path }\n\n"+
		"func f() { _ = prefix(source.Locator) }\n\nfunc g() { p := prefix(\"/tmp\"); os.Stat(p) }\n")); len(reads) != 0 {
		t.Errorf("the guard let one caller's locator taint another's result: %v", reads)
	}
	clean := map[string]string{
		"a digest cache key":  "digest := sha256.Sum256([]byte(source.Locator))\n\tos.Open(hex.EncodeToString(digest[:]))",
		"the resolver's root": "root, _ := sourceroot.Resolve(source.Locator)\n\tos.Stat(root)",
		"the resolver's path": "path, _ := sourceroot.Path(location.SourceRoot, rel)\n\tos.Open(path)",
		"an unrelated path":   `os.Stat(config.Root)`,
		"an object store copy": "local, _, _ := service.config.AssetStore.Materialize(ctx, location.SourceRoot, rel, dir)\n\t" +
			"os.Stat(local)",
	}
	for shape, body := range clean {
		reads, err := locatorReads("clean.go", []byte("package p\n\nfunc f() {\n\t"+body+"\n}\n"))
		if err != nil {
			t.Fatalf("%s: %v", shape, err)
		}
		if len(reads) != 0 {
			t.Errorf("the guard flagged %s: %v", shape, reads)
		}
	}
	if reads, err := locatorReads("alias.go", []byte("package p\n\nvar resolve = secure\n"+
		"func secure(path string) string { root, _ := sourceroot.Resolve(path); return root }\n"+
		"func f() { path := resolve(source.Locator); os.Open(path) }\n")); err != nil || len(reads) != 0 {
		t.Errorf("the guard flagged a package alias of the resolver: %v, %v", reads, err)
	}
}
