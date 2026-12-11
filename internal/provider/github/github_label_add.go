package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// The github_label_add action adds its label to the Work Item's Issue
// through the Developer App. Adding a label the Issue already has changes
// nothing.
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:      definition.ActionLabelAdd,
		Ignorable: true,
		Value:     func() map[string]any { return definition.LabelSchema("The label to add to the Work Item's Issue.") },
	})
}
