package configurabletarget_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryTestRunsInParallel keeps the package's tests parallel. Each test
// owns its fake GitHub, scripted agent, and target database, and the
// PostgreSQL target mostly waits on database round trips, so a sequential
// test lengthens the integration tier on two-CPU development environments.
func TestEveryTestRunsInParallel(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv != nil || !strings.HasPrefix(function.Name.Name, "Test") || function.Name.Name == "TestMain" {
				continue
			}
			checked++
			if !startsWithParallel(function) {
				t.Errorf("%s: %s must call t.Parallel() first", file, function.Name.Name)
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no tests to check")
	}
}

// TestIntegrationFilesRunOnPostgresAlone keeps every in-memory scenario in the
// unit tests: scripts/test-postgres-scenarios.sh skips the in-memory subtests,
// so one that only an integration file starts would never run.
func TestIntegrationFilesRunOnPostgresAlone(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*_integration_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("found no integration files to check")
	}
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.CallExpr:
				if name, ok := node.Fun.(*ast.Ident); ok && strings.HasPrefix(name.Name, "on") && strings.HasSuffix(name.Name, "Targets") {
					t.Errorf("%s: %s also runs on the in-memory target; move the test to a file of the unit tests", file, name.Name)
				}
			case *ast.RangeStmt:
				if name, ok := node.X.(*ast.Ident); ok && strings.HasSuffix(strings.ToLower(name.Name), "targets") {
					t.Errorf("%s: the loop over %s also runs on the in-memory target; move the test to a file of the unit tests", file, name.Name)
				}
			}
			return true
		})
	}
}

func startsWithParallel(function *ast.FuncDecl) bool {
	if function.Body == nil || len(function.Body.List) == 0 {
		return false
	}
	statement, ok := function.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := statement.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Parallel" {
		return false
	}
	receiver, ok := selector.X.(*ast.Ident)
	return ok && receiver.Name == "t"
}
