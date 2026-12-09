package definition

import (
	"fmt"
	"regexp"
	"slices"
)

// TriggerCommand activates its Stage on a new Issue comment whose first
// nonblank line is exactly "/omnigrex <name>" (plan section 3.5).
const TriggerCommand = "github_command"

// MaxCommandLength is the longest command name.
const MaxCommandLength = 32

// commandName is a lowercase word of letters, digits, and inner hyphens.
var commandName = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// ReservedCommands are the collaboration commands of decision 0062, which
// no trigger may name.
var ReservedCommands = []string{"amend", "answer", "steer"}

// ValidCommandName reports whether name is a command name that a
// github_command trigger may name: well-formed and not reserved.
func ValidCommandName(name string) bool {
	return len(name) <= MaxCommandLength && commandName.MatchString(name) && !slices.Contains(ReservedCommands, name)
}

func init() {
	registerTriggerKind(triggerKind{
		name: TriggerCommand,
		value: func() map[string]any {
			return map[string]any{
				"description": "The command whose Issue comment /omnigrex <name> activates the Stage: a lowercase word of letters, digits, and inner hyphens.",
				"type":        "string", "pattern": commandName.String(), "maxLength": MaxCommandLength,
			}
		},
		human: true,
		validate: func(value string) error {
			if slices.Contains(ReservedCommands, value) {
				return fmt.Errorf("the command %s is a collaboration command", value)
			}
			return nil
		},
	})
}
