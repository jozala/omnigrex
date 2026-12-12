package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// TriggerReview activates its Stage when an actor submits a native review
// in the trigger's state on the Work Item's Change Proposal (plan section
// 3.5).
const TriggerReview = "github_pull_request_review"

// InputReview is the input source of the triggering review with its inline
// comments, which only a github_pull_request_review trigger supplies (Q17).
const InputReview = "review"

// The review states a github_pull_request_review trigger may name, as
// GitHub's webhooks report them.
const (
	ReviewStateApproved         = "approved"
	ReviewStateChangesRequested = "changes_requested"
)

// The review's commit is the request's revision, so the trigger provides
// the change_proposal input at it, and the review input (Q17).
func init() {
	definition.RegisterTriggerKind(definition.TriggerKind{
		Name: TriggerReview,
		Value: func() map[string]any {
			return map[string]any{
				"description": "The review state whose submission on the Change Proposal activates the Stage.",
				"type":        "string", "enum": []any{ReviewStateApproved, ReviewStateChangesRequested},
			}
		},
		Human:                  true,
		ProvidesChangeProposal: true,
		Inputs:                 []string{InputReview},
		Noun:                   "review",
	})
}
