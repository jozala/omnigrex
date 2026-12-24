package definition

// TriggerReview activates its Stage when a person gives a Review of the Work
// Item's Change Proposal with the trigger's verdict, on the Code Host or in
// Omnigrex (UI-Q25, decision 0109). The Reviewer's own Reviews never fire it.
const TriggerReview = "review"

// InputReview is the input source of the triggering Review with its inline
// comments, which only a review trigger supplies (Q17).
const InputReview = "review"

// The verdicts of a Review (UI-Q25). One that only comments has
// ReviewCommented, which no trigger names and no outcome declares.
const (
	ReviewApproved         = "approved"
	ReviewChangesRequested = "changes_requested"
	ReviewCommented        = "commented"
)

// The commit that the Review judged is the request's revision, so the trigger
// provides the change_proposal input at it, and the review input (Q17).
func init() {
	registerTriggerKind(triggerKind{
		name: TriggerReview,
		value: func() map[string]any {
			return map[string]any{
				"description": "The verdict of a person's Review of the Change Proposal that activates the Stage, given on GitHub or, once a later release brings its UI, in Omnigrex.",
				"type":        "string", "enum": []any{ReviewApproved, ReviewChangesRequested},
			}
		},
		human:                  true,
		providesChangeProposal: true,
		inputs:                 []string{InputReview},
		noun:                   "review",
	})
}
