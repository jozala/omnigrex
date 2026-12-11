package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// The review's commit is the request's revision, so the trigger provides
// the change_proposal input at it (Q17).
func init() {
	definition.RegisterTriggerKind(definition.TriggerKind{
		Name: definition.TriggerReview,
		Value: func() map[string]any {
			return map[string]any{
				"description": "The review state whose submission on the Change Proposal activates the Stage.",
				"type":        "string", "enum": []any{definition.ReviewStateApproved, definition.ReviewStateChangesRequested},
			}
		},
		Human:                  true,
		ProvidesChangeProposal: true,
	})
}
