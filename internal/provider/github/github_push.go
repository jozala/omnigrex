package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// The pushed head is the request's revision, so the trigger provides the
// change_proposal input at it (Q17).
func init() {
	definition.RegisterTriggerKind(definition.TriggerKind{
		Name: definition.TriggerPush,
		Value: func() map[string]any {
			return map[string]any{
				"description": "The branch whose push activates the Stage: change_proposal, the head branch of the Work Item's Change Proposal.",
				"type":        "string", "enum": []any{definition.PushChangeProposal},
			}
		},
		Human:                  true,
		ProvidesChangeProposal: true,
	})
}
