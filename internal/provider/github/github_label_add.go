package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// ActionLabelAdd adds a label to the Work Item's Issue, or with on:
// change_proposal to its current Change Proposal (Q14, plan section 3.8).
const ActionLabelAdd = "github_label_add"

// The github_label_add action adds its label to the Work Item's Issue, or
// to its Pull Request, through the Developer App. Adding a label it already
// has changes nothing.
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:      ActionLabelAdd,
		Ignorable: true,
		Target:    actionTarget,
		Value: func() map[string]any {
			return definition.LabelSchema("The label to add to the Work Item's Issue, or to its Change Proposal with on: change_proposal.")
		},
	})
}
