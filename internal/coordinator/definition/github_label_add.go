package definition

// ActionLabelAdd adds a label to the Work Item's Issue (Q14).
const ActionLabelAdd = "github_label_add"

// The github_label_add action adds its label to the Work Item's Issue
// through the Developer App. Adding a label the Issue already has changes
// nothing.
func init() {
	registerActionKind(actionKind{
		name:      ActionLabelAdd,
		ignorable: true,
		value:     func() map[string]any { return labelSchema("The label to add to the Work Item's Issue.") },
	})
}
