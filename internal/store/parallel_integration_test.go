//go:build integration

package store_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// sequentialTests are the only tests of the package that may run alone.
var sequentialTests = map[string]string{
	"TestPiRecoveryLocalImageAvailability": "changes the environment of the process",
	"TestPiControlledWorkflow":             "TestPiFailureRecovery would remove its Runtime Processes",
	"TestPiFailureRecovery":                "recovers every Runtime Process on the Docker host",
	"TestPiProtectedStateRecovery":         "needs the shared state volume without a running Runtime Process",
	"TestPiSlowRepositoryBootstrap":        "TestPiFailureRecovery would remove its Runtime Processes",
}

// TestEveryTestRunsInParallel keeps the package's tests parallel. Each test
// has its own database and mostly waits for it, so a sequential test only
// makes the integration tier longer.
func TestEveryTestRunsInParallel(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string]bool)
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
			name := function.Name.Name
			found[name] = true
			if _, sequential := sequentialTests[name]; sequential == startsWithParallel(function) {
				t.Errorf("%s: %s must call t.Parallel() first, unless sequentialTests says why it cannot", file, name)
			}
		}
	}
	for name := range sequentialTests {
		if !found[name] {
			t.Errorf("sequentialTests names the unknown test %s", name)
		}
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
