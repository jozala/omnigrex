package main

// Phase-two slice V13 (plan section 3.15, LL4 and LL6): the production
// composition gives the configurable coordinator the telemetry package's
// implementation of its neutral telemetry port, so the coordinator's
// operations and Human Handoff counter reach the exporter. The coordinator
// is composed inline in run, so the test reads the composition from the
// source: the coordinator.Config literal sets Telemetry to
// telemetry.Coordinator{}.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func isSelector(expression ast.Expr, pkg, name string) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	identifier, ok := selector.X.(*ast.Ident)
	return ok && identifier.Name == pkg && selector.Sel.Name == name
}

func TestTheCoordinatorIsComposedWithTheTelemetryPort(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	configs, wired := 0, 0
	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.CompositeLit)
		if !ok || !isSelector(literal.Type, "coordinator", "Config") {
			return true
		}
		configs++
		for _, element := range literal.Elts {
			field, ok := element.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if key, ok := field.Key.(*ast.Ident); !ok || key.Name != "Telemetry" {
				continue
			}
			if value, ok := field.Value.(*ast.CompositeLit); ok && isSelector(value.Type, "telemetry", "Coordinator") {
				wired++
			}
		}
		return true
	})
	if configs != 1 {
		t.Fatalf("main.go composes %d coordinator.Config literals, want the one of run", configs)
	}
	if wired != 1 {
		t.Fatal("main.go composes the configurable coordinator without Telemetry: telemetry.Coordinator{}")
	}
}
