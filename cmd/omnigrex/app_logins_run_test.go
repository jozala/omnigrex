package main

// Phase-two V3, the V2 r3 nit on guard J2: app_logins_composition_test.go
// tests withAppLogins, and this test pins that run composes the
// configurable coordinator's Config through it. run needs a database, a
// GitHub, and a runtime to reach the coordinator, so the test reads the
// composition root instead: every coordinator.New call of package main is
// in run, and its Config is withAppLogins of the configured GitHub
// services. A Config that sets the logins some other way, or none, fails
// it.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestRunComposesTheCoordinatorWithTheAppLogins(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fileSet := token.NewFileSet()
	var calls []string
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || !selects(call.Fun, "coordinator", "New") {
					return true
				}
				position := fileSet.Position(call.Pos()).String()
				calls = append(calls, position)
				if function.Name.Name != "run" || function.Recv != nil {
					t.Errorf("%s: coordinator.New is called in %s, want only in run", position, function.Name.Name)
				}
				if len(call.Args) != 1 || !composesAppLogins(call.Args[0]) {
					t.Errorf("%s: coordinator.New is not called with githubServices.withAppLogins(coordinator.Config{...})", position)
				}
				return true
			})
		}
	}
	if len(calls) != 1 {
		t.Errorf("package main calls coordinator.New at %q, want exactly once, in run", calls)
	}
}

// composesAppLogins reports whether argument is
// githubServices.withAppLogins(coordinator.Config{...}).
func composesAppLogins(argument ast.Expr) bool {
	call, ok := argument.(*ast.CallExpr)
	if !ok || !selects(call.Fun, "githubServices", "withAppLogins") || len(call.Args) != 1 {
		return false
	}
	literal, ok := call.Args[0].(*ast.CompositeLit)
	return ok && selects(literal.Type, "coordinator", "Config")
}

// selects reports whether expression is the selector receiver.name.
func selects(expression ast.Expr, receiver, name string) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	identifier, ok := selector.X.(*ast.Ident)
	return ok && identifier.Name == receiver
}
