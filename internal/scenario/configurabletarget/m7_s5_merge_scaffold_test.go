package configurabletarget_test

// Test-side scaffolding of the M7 slice S5 acceptance scenarios
// (m7_s5_merge_test.go): while no provider registers the github_merge Stage
// kind, this file registers a placeholder of it, with the members and
// outcomes of plan section 3.7, so that mergeWorkflow loads and the
// scenarios reach their merge assertions instead of stopping at the
// rejected binding. The placeholder merges nothing: the GitHub provider
// does not evaluate it. Once the provider registers github_merge, the
// placeholder registers nothing and this file is inert.

import (
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

const mergeStageKind = "github_merge"

func init() {
	if slices.Contains(definition.Registered().StageKinds, mergeStageKind) {
		return
	}
	outcome := definition.ClosedObject(map[string]any{
		"ends_attempt": map[string]any{"type": "boolean"},
		"actions":      definition.ActionsSchema("The actions run in order after the coordinator decides the outcome."),
	})
	definition.RegisterStageKind(definition.StageKind{
		Name: mergeStageKind,
		Properties: func() map[string]any {
			return map[string]any{
				"method":   map[string]any{"type": "string", "enum": []any{"squash", "merge", "rebase"}},
				"deadline": map[string]any{"type": "string", "minLength": 2},
			}
		},
		Required: []string{"method", "deadline"},
		Outcomes: func() map[string]any {
			return definition.ClosedObject(map[string]any{"merged": outcome, "conflicted": outcome}, "merged", "conflicted")
		},
		Evaluated: true,
		Deadline:  func(definition.Stage) time.Duration { return 2 * time.Hour },
		Configure: func(members map[string]any) (any, error) {
			return map[string]any{"method": members["method"], "deadline": members["deadline"]}, nil
		},
		Validate:  func(definition.Stage) error { return nil },
		Canonical: func(stage definition.Stage) map[string]any { return stage.Settings().(map[string]any) },
	})
}
