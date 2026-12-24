package definition

// ActionWorkItemDescriptionUpdate replaces the description of the Work Item
// (UI-Q37).
const ActionWorkItemDescriptionUpdate = "work_item_description_update"

func init() {
	registerActionKind(actionKind{
		name:      ActionWorkItemDescriptionUpdate,
		ignorable: true,
		context: &ContextForm{
			Description:  "The new description of the Work Item, which replaces the whole description: its text, or its text, if any, with what of the action context it appends (UI-Q37).",
			Object:       "The text of the description, if any, and what of the action context it appends; it must write something.",
			TextOptional: true,
		},
		value: descriptionText("The text of the description."),
	})
}
