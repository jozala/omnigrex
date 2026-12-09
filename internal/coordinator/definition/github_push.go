package definition

// TriggerPush activates its Stage when an actor pushes to the trigger's
// target (plan section 3.5).
const TriggerPush = "github_push"

// PushChangeProposal is the head branch of the Work Item's Change Proposal,
// the only push target.
const PushChangeProposal = "change_proposal"

// The pushed head is the request's revision, so the trigger provides the
// change_proposal input at it (Q17).
func init() {
	registerTriggerKind(triggerKind{
		name: TriggerPush,
		value: func() map[string]any {
			return map[string]any{
				"description": "The branch whose push activates the Stage: change_proposal, the head branch of the Work Item's Change Proposal.",
				"type":        "string", "enum": []any{PushChangeProposal},
			}
		},
		human:                  true,
		providesChangeProposal: true,
	})
}
