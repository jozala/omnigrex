package main

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// run gives the events of every Turn to the coordinator, from which people see what
// each agent does (UI-Q23). run needs a database, a GitHub, and a runtime, so the test
// reads it instead, as TestRunMirrorsAndKnowsTheAddressOfTheUI does.
func TestRunGivesTheAgentEventsToTheCoordinator(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	given := 0
	ast.Inspect(file, func(node ast.Node) bool {
		field, ok := node.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if key, ok := field.Key.(*ast.Ident); !ok || key.Name != "AgentEventSink" {
			return true
		}
		ast.Inspect(field.Value, func(called ast.Node) bool {
			if call, ok := called.(*ast.CallExpr); ok && isSelector(call.Fun, "configurable", "AgentEvents") {
				given++
			}
			return true
		})
		return true
	})
	if given != 1 {
		t.Errorf("run gives the execution Worker configurable.AgentEvents() %d times, want once", given)
	}
}

// countingSink counts its events and fails each with err.
type countingSink struct {
	events *int
	err    error
}

func (sink countingSink) Emit(context.Context, agentevent.AgentEvent) error {
	*sink.events++
	return sink.err
}

func TestEverySinkGetsTheEventThatAnotherOneFails(t *testing.T) {
	first, second, refused := 0, 0, errors.New("refused")
	sinks := agentEventSinks{countingSink{&first, refused}, countingSink{&second, nil}}
	if err := sinks.Emit(t.Context(), agentevent.AgentEvent{}); !errors.Is(err, refused) || first != 1 || second != 1 {
		t.Errorf("Emit() = %v after %d and %d events, want the failure and one event each", err, first, second)
	}
}
