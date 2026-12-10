package definition

// ActionLabelRemove removes a label from the Work Item's Issue (Q14).
const ActionLabelRemove = "github_label_remove"

// The github_label_remove action removes its label from the Work Item's
// Issue through the Developer App. Removing a label the Issue does not have
// changes nothing.
func init() {
	registerActionKind(actionKind{
		name:      ActionLabelRemove,
		ignorable: true,
		value:     func() map[string]any { return labelSchema("The label to remove from the Work Item's Issue.") },
	})
}
