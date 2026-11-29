package httpapi

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/problemreports"
)

// The API error codes a problem report may name are the ones Core itself
// answers: every code-shaped string literal this package writes
// as an error code. A code a report carries that is not one of them is "other".
// When a new code is added, regenerate the list (and the shared fixture):
//
//	VELVET_WRITE_PROBLEM_REPORT_SCHEMA=1 go test ./internal/httpapi -run TestAPIErrorCodesAreTheServersOwn
//	VELVET_WRITE_PROBLEM_REPORT_SCHEMA=1 go test ./internal/problemreports -run TestSchemaFixture
func TestAPIErrorCodesAreTheServersOwn(t *testing.T) {
	codes := scanCodes(t, ".")
	if len(codes) < 200 {
		t.Fatalf("only %d codes were found", len(codes))
	}
	if os.Getenv("VELVET_WRITE_PROBLEM_REPORT_SCHEMA") == "1" {
		writeCodes(t, "api_error_codes.go", "APIErrorCodes", "the error codes Core's API answers", codes)
		return
	}
	if got, want := strings.Join(problemreports.APIErrorCodes, ","), strings.Join(codes, ","); got != want {
		t.Fatalf("problemreports.APIErrorCodes is not this package's codes; regenerate it (see this test's comment)")
	}
	// Codes every report path answers are among them.
	for _, code := range []string{"not_found", "invalid_request", "internal_error", "problem_report_offset_mismatch",
		"problem_report_expired", "account_mismatch", "plugin_source_failed", "galleries_disabled_by_policy"} {
		if !contains(codes, code) {
			t.Errorf("%s is missing", code)
		}
	}
}

// Job failure codes are the ones Core's own packages write (an extension's
// own code is "other"): the same scan over every package but this one.
func TestJobFailureCodesAreTheServersOwn(t *testing.T) {
	directories, err := filepath.Glob(filepath.Join("..", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var packages []string
	for _, directory := range directories {
		name := filepath.Base(directory)
		if info, err := os.Stat(directory); err == nil && info.IsDir() && name != "httpapi" && name != "testsupport" && name != "problemreports" {
			packages = append(packages, directory)
		}
	}
	codes := scanCodes(t, packages...)
	if os.Getenv("VELVET_WRITE_PROBLEM_REPORT_SCHEMA") == "1" {
		writeCodes(t, "job_failure_codes.go", "JobFailureCodes", "the job failure codes Core's own packages write", codes)
		return
	}
	if got, want := strings.Join(problemreports.JobFailureCodes, ","), strings.Join(codes, ","); got != want {
		t.Fatalf("problemreports.JobFailureCodes is not Core's codes; regenerate it (see TestAPIErrorCodesAreTheServersOwn)")
	}
}

func contains(values []string, value string) bool {
	index := sort.SearchStrings(values, value)
	return index < len(values) && values[index] == value
}

var apiCodeShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// scanAPIErrorCodes reads every non-test file of this package for code-shaped
// string literals written as an API error code:
//   - an argument of a call to a function whose name holds "APIError";
//   - the value of a field, map key "code", variable or constant whose name ends
//     in "code", and every value of a variable whose name ends in "codes";
//   - an element of a composite literal of an error or failure type, or beside an
//     http.Status value in a call, composite literal or return;
//   - a value returned by a function whose name holds "code", "denied" or "error".
func scanCodes(t *testing.T, directories ...string) []string {
	t.Helper()
	found := map[string]bool{}
	add := func(expression ast.Expr) {
		basic, ok := expression.(*ast.BasicLit)
		if !ok || basic.Kind != token.STRING {
			return
		}
		if value, err := strconv.Unquote(basic.Value); err == nil && apiCodeShape.MatchString(value) {
			found[value] = true
		}
	}
	addAll := func(elements []ast.Expr) {
		for _, element := range elements {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				add(pair.Value)
				continue
			}
			add(element)
		}
	}
	lower := strings.ToLower
	codeName := func(name string) bool { return strings.HasSuffix(lower(name), "code") }
	statusBeside := func(elements []ast.Expr) {
		for _, element := range elements {
			if selector, ok := element.(*ast.SelectorExpr); ok {
				if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == "http" && strings.HasPrefix(selector.Sel.Name, "Status") {
					addAll(elements)
					return
				}
			}
		}
	}
	var files []string
	for _, directory := range directories {
		matched, err := filepath.Glob(filepath.Join(directory, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matched...)
	}
	set := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			name := lower(function.Name.Name)
			if strings.Contains(name, "code") || strings.Contains(name, "denied") || strings.Contains(name, "error") {
				ast.Inspect(function.Body, func(node ast.Node) bool {
					if returned, ok := node.(*ast.ReturnStmt); ok {
						addAll(returned.Results)
					}
					return true
				})
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.CallExpr:
				if ident, ok := typed.Fun.(*ast.Ident); ok && strings.Contains(lower(ident.Name), "apierror") {
					addAll(typed.Args)
				}
				statusBeside(typed.Args)
			case *ast.CompositeLit:
				if ident, ok := typed.Type.(*ast.Ident); ok &&
					(strings.Contains(lower(ident.Name), "error") || strings.Contains(lower(ident.Name), "failure")) {
					addAll(typed.Elts)
				}
				statusBeside(typed.Elts)
			case *ast.ReturnStmt:
				statusBeside(typed.Results)
			case *ast.KeyValueExpr:
				switch key := typed.Key.(type) {
				case *ast.Ident:
					if codeName(key.Name) {
						add(typed.Value)
					}
				case *ast.BasicLit:
					if key.Value == `"code"` {
						add(typed.Value)
					}
				}
			case *ast.AssignStmt:
				for index, left := range typed.Lhs {
					name := ""
					switch target := left.(type) {
					case *ast.Ident:
						name = target.Name
					case *ast.SelectorExpr:
						name = target.Sel.Name
					}
					if codeName(name) && index < len(typed.Rhs) {
						add(typed.Rhs[index])
					}
				}
			case *ast.ValueSpec:
				for index, name := range typed.Names {
					if index >= len(typed.Values) {
						continue
					}
					if codeName(name.Name) {
						add(typed.Values[index])
					}
					if composite, ok := typed.Values[index].(*ast.CompositeLit); ok && strings.HasSuffix(lower(name.Name), "codes") {
						addAll(composite.Elts)
					}
				}
			}
			return true
		})
	}
	codes := make([]string, 0, len(found))
	for code := range found {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

func writeCodes(t *testing.T, file, name, summary string, codes []string) {
	t.Helper()
	var source bytes.Buffer
	source.WriteString("// Code generated by internal/httpapi's problem report code tests; DO NOT EDIT.\n\n")
	source.WriteString("package problemreports\n\n")
	fmt.Fprintf(&source, "// %s are %s.\n", name, summary)
	fmt.Fprintf(&source, "var %s = []string{\n", name)
	for _, code := range codes {
		fmt.Fprintf(&source, "\t%q,\n", code)
	}
	source.WriteString("}\n")
	formatted, err := format.Source(source.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("..", "problemreports", file), formatted, 0o644); err != nil {
		t.Fatal(err)
	}
}
