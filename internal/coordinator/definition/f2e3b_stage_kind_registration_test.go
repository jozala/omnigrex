package definition_test

// Phase-two slice F2e-3b (delta review of F2e-3a): a Stage kind that its
// provider evaluates (StageKind.Evaluated) is the only kind with a deadline
// (StageKind.Deadline), so the registry refuses a kind that sets one
// without the other, in both directions, before it registers anything:
// the core would otherwise poll an evaluated Stage that never times out, or
// read a deadline of a Stage that runs a Turn. Registration is a program
// error, so the refusal is a panic naming the kind and the rule.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestAStageKindSetsADeadlineExactlyWhenItIsEvaluated(t *testing.T) {
	deadline := func(definition.Stage) time.Duration { return time.Minute }
	for name, kind := range map[string]definition.StageKind{
		"evaluated without a deadline": {Name: "f2e3b_evaluated_without_deadline", Evaluated: true},
		"a deadline without evaluated": {Name: "f2e3b_deadline_without_evaluated", Deadline: deadline},
	} {
		t.Run(name, func(t *testing.T) {
			kind.Properties = func() map[string]any { return map[string]any{} }
			kind.Outcomes = func() map[string]any { return definition.ClosedObject(map[string]any{}) }
			kind.Configure = func(map[string]any) (any, error) { return nil, nil }
			kind.Validate = func(definition.Stage) error { return nil }
			kind.Canonical = func(definition.Stage) map[string]any { return map[string]any{} }
			recovered := registered(kind)
			if recovered == nil {
				t.Fatalf("RegisterStageKind(%s) registered the kind; want a panic", kind.Name)
			}
			message := fmt.Sprint(recovered)
			if !strings.Contains(message, kind.Name) || !strings.Contains(message, "deadline") {
				t.Errorf("RegisterStageKind(%s) panicked with %q, want the kind and its deadline rule named", kind.Name, message)
			}
			for _, registered := range definition.Registered().StageKinds {
				if registered == kind.Name {
					t.Errorf("the refused Stage kind %s is registered", kind.Name)
				}
			}
		})
	}
}

// registered registers kind and returns what its registration panicked
// with, or nil.
func registered(kind definition.StageKind) (recovered any) {
	defer func() { recovered = recover() }()
	definition.RegisterStageKind(kind)
	return nil
}
