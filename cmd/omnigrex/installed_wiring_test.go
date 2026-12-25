package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// run lists the repositories of the Developer App's installations when it starts
// and again and again, whatever webhooks it got (UI-Q4), and soon after a failure: the
// worker looks each minute whether the list is an hour old or failed. run needs a database, a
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
					call, ok := called.(*ast.CallExpr)
					if !ok || !isSelector(call.Fun, "configurable", "FindRepositoriesAgain") {
						return true
					}
					workers++
					if len(call.Args) != 2 || !isIdent(call.Args[1], "repositoryListInterval") {
						t.Error("the list of repositories is not read again after repositoryListInterval")
					}
					if len(node.Args) != 4 || !isIdent(node.Args[1], "repositoryListRetry") || !isIdent(node.Args[2], "repositoryListRetry") {
						t.Error("the worker does not look each repositoryListRetry whether the list is to be read again")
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

func isIdent(node ast.Expr, name string) bool {
	identifier, ok := node.(*ast.Ident)
	return ok && identifier.Name == name
}
