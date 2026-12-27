package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// The accounts of the settings reach both ways into Omnigrex: the inbox of the
// webhooks, and the repositories that it offers.
func TestTheGitHubAccountsLimitWebhooksAndRepositories(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	settings, listed := map[string]int{}, 0
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && isSelector(node.Value, "settings", "GitHubAccounts") {
				settings[key.Name]++
			}
		case *ast.CallExpr:
			if function, ok := node.Fun.(*ast.SelectorExpr); ok && function.Sel.Name == "InstalledRepositories" && len(node.Args) == 3 && isSelector(node.Args[2], "github", "accounts") {
				listed++
			}
		}
		return true
	})
	if settings["Accounts"] != 1 || settings["accounts"] != 1 || listed != 1 {
		t.Errorf("main.go gives the accounts to %v and lists the repositories of them %d times, want each once", settings, listed)
	}
}
