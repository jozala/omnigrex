package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// run lists the repositories of the Developer App's installations when it starts
// and again and again, whatever webhooks it got (UI-Q4). run needs a database, a
// GitHub, and a runtime, so the test reads it instead, as
// TestRunMirrorsAndKnowsTheAddressOfTheUI does.
func TestRunFindsTheInstalledRepositories(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	workers, lists := 0, 0
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.CallExpr:
			if function, ok := node.Fun.(*ast.Ident); ok && function.Name == "consumeResults" && len(node.Args) != 0 {
				ast.Inspect(node.Args[0], func(called ast.Node) bool {
					if call, ok := called.(*ast.CallExpr); ok && isSelector(call.Fun, "configurable", "FindRepositoriesAgain") {
						workers++
					}
					return true
				})
			}
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && key.Name == "Installed" && isSelector(node.Value, "githubServices", "installedRepositories") {
				lists++
			}
		}
		return true
	})
	if workers != 1 || lists != 1 {
		t.Errorf("run starts %d workers of configurable.FindRepositoriesAgain and gives the provider the Developer App's repositories %d times, want one of each", workers, lists)
	}
}
