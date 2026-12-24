package definition

import (
	"encoding/json"
	"fmt"
)

// ActionWorkItemCreate creates another Work Item, on which nothing runs until
// somebody starts a Workflow there (UI-Q29, Q37).
const ActionWorkItemCreate = "work_item_create"

// MaxTitlePrefixLength bounds the title_prefix of a work_item_create action, in
// characters.
const MaxTitlePrefixLength = 64

// CreationOptions are the members of a work_item_create action that are its
// kind's own (Action.Options).
type CreationOptions struct {
	TitlePrefix string   `json:"title_prefix"`
	Labels      []string `json:"labels"`
}

// DecodeCreationOptions reads the options of a work_item_create action; ""
// holds none.
func DecodeCreationOptions(options string) (CreationOptions, error) {
	var decoded CreationOptions
	if options == "" {
		return decoded, nil
	}
	if err := json.Unmarshal([]byte(options), &decoded); err != nil {
		return CreationOptions{}, fmt.Errorf("decode the options of a %s action: %w", ActionWorkItemCreate, err)
	}
	return decoded, nil
}

// descriptionText is the schema of the text of an action that writes a
// description: this one and work_item_description_update. The coordinator runs
// both itself, with or without a Linked Issue, which follows through mirroring.
func descriptionText(description string) func() map[string]any {
	return func() map[string]any {
		return map[string]any{"description": description, "type": "string", "minLength": 1, "maxLength": 4096}
	}
}

func init() {
	registerActionKind(actionKind{
		name:      ActionWorkItemCreate,
		ignorable: true,
		context: &ContextForm{
			Description:  "A new Work Item in the same repository, on which nothing runs until somebody starts a Workflow there: its description, or its description, title prefix, and labels (UI-Q29, Q37).",
			Object:       "The text of the new Work Item's description, if any, what of the action context it appends, the literal prefix of its title, and the labels of its Issue.",
			TextOptional: true,
			Members: map[string]func() map[string]any{
				"title_prefix": func() map[string]any {
					return map[string]any{
						"description": "The literal text before this Work Item's title in the title of the new one.",
						"type":        "string", "minLength": 1, "maxLength": MaxTitlePrefixLength,
					}
				},
				"labels": func() map[string]any {
					return map[string]any{
						"description": "The labels of the new Work Item's Issue, which it gets when this Work Item has a Linked Issue. No binding label omnigrex:workflow:<name>: a person starts the Workflow.",
						"type":        "array", "minItems": 1, "uniqueItems": true,
						"items": LabelSchema("A label of the new Work Item's Issue."),
					}
				},
			},
		},
		value: descriptionText("The text of the new Work Item's description."),
	})
}
