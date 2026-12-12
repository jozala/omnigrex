package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// ActionLabelRemove removes a label from the Work Item's Issue, or with on:
// change_proposal from its current Change Proposal (Q14, plan section 3.8).
const ActionLabelRemove = "github_label_remove"

// The github_label_remove action removes its label from the Work Item's
// Issue, or from its Pull Request, through the Developer App. Removing a
// label it does not have changes nothing.
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:      ActionLabelRemove,
		Ignorable: true,
		Target:    actionTarget,
		Value: func() map[string]any {
			return definition.LabelSchema("The label to remove from the Work Item's Issue, or from its Change Proposal with on: change_proposal.")
		},
	})
}
