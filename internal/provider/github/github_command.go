package github

import (
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// TriggerCommand activates its Stage on a new comment on the Work Item's
// Issue, or with on: change_proposal on its current Change Proposal, whose
// first nonblank line is exactly "/omnigrex <name>" (plan section 3.5, Q16).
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
				"description": "The command whose comment /omnigrex <name> on the Issue, or on its Change Proposal with on: change_proposal, activates the Stage: a lowercase word of letters, digits, and inner hyphens.",
				"type":        "string", "pattern": webhook.TriggerCommandPattern, "maxLength": webhook.MaxTriggerCommandLength,
			}
		},
		Human:  true,
		Inputs: []string{InputComment},
		Noun:   "command",
		Target: triggerTarget,
		Validate: func(value string) error {
			if webhook.CollaborationCommand(value) {
				return fmt.Errorf("the command %s is a collaboration command", value)
			}
			return nil
		},
	})
}
