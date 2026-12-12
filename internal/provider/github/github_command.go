package github

import (
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// TriggerCommand activates its Stage on a new Issue comment whose first
// nonblank line is exactly "/omnigrex <name>" (plan section 3.5).
const TriggerCommand = "github_command"

// InputComment is the input source of the text that follows the
// "/omnigrex <name>" line of the triggering command, which only a
// github_command trigger supplies (Q17).
const InputComment = "comment"

// The command name follows webhook.ValidTriggerCommand: the schema checks
// its form, and Parse that it is no clarification command of decision
// 0062, which the collaboration handler keeps.
func init() {
	definition.RegisterTriggerKind(definition.TriggerKind{
		Name: TriggerCommand,
		Value: func() map[string]any {
			return map[string]any{
				"description": "The command whose Issue comment /omnigrex <name> activates the Stage: a lowercase word of letters, digits, and inner hyphens.",
				"type":        "string", "pattern": webhook.TriggerCommandPattern, "maxLength": webhook.MaxTriggerCommandLength,
			}
		},
		Human:  true,
		Inputs: []string{InputComment},
		Validate: func(value string) error {
			if webhook.CollaborationCommand(value) {
				return fmt.Errorf("the command %s is a collaboration command", value)
			}
			return nil
		},
	})
}
