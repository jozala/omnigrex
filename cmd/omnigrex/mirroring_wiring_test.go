package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// run mirrors the Work Items beside the effects (UI-Q41) and tells the GitHub
// provider the address of the UI, which the mirrored entries link to (UI-Q43).
// run needs a database, a GitHub, and a runtime, so the test reads it instead,
// as TestTheCoordinatorIsComposedWithTheTelemetryPort does.
func TestRunMirrorsAndKnowsTheAddressOfTheUI(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	workers, addresses := 0, 0
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.CallExpr:
			if function, ok := node.Fun.(*ast.Ident); ok && function.Name == "consumeResults" && len(node.Args) != 0 && isSelector(node.Args[0], "configurable", "Mirror") {
				workers++
			}
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && key.Name == "UIAddress" && isSelector(node.Value, "settings", "UIURL") {
				addresses++
			}
		}
		return true
	})
	if workers != 1 || addresses != 1 {
		t.Errorf("run starts %d workers of configurable.Mirror and sets UIAddress: settings.UIURL %d times, want one of each", workers, addresses)
	}
}
