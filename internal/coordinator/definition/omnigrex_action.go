package definition

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// TriggerAction is the trigger of a Human Action that a Stage declares by its
// name (UI-Q11, decision 0108): a person runs it in Omnigrex or through its
// integration, such as with /omnigrex <name> on GitHub.
const TriggerAction = "omnigrex_action"

// InputComment is the input source of the text that the person who ran the
// triggering action gave it, which only an omnigrex_action trigger supplies
// (Q17).
const InputComment = "comment"

// MaxActionDescriptionLength bounds the description of a declared action, in
// characters.
const MaxActionDescriptionLength = 300

// The members of an omnigrex_action trigger that no other trigger takes.
const (
	memberDescription = "description"
	memberInput       = "input"
)

// The texts that a declared action takes from the person who runs it
// (UI-Q11): none, one that may be missing, which an action that says nothing
// takes, or one that it needs.
const (
	ActionInputNone     = "none"
	ActionInputOptional = "optional"
	ActionInputRequired = "required"
)

// maxActionNameLength is the length of the longest action name.
const maxActionNameLength = 32

var actionName = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// collaborationCommands are the clarification commands of decision 0062, whose
// names no action takes, since both are written as /omnigrex <name>.
var collaborationCommands = []string{"amend", "answer", "steer"}

// ValidActionName reports whether a Stage can declare an action name: a
// lowercase word of letters, digits, and inner hyphens that is no
// clarification command.
func ValidActionName(name string) bool {
	return len(name) <= maxActionNameLength && actionName.MatchString(name) && !slices.Contains(collaborationCommands, name)
}

func init() {
	registerTriggerKind(triggerKind{
		name: TriggerAction,
		value: func() map[string]any {
			return map[string]any{
				"description": "The name of the action with which a person activates the Stage, also as /omnigrex <name> on GitHub: a lowercase word of letters, digits, and inner hyphens.",
				"type":        "string", "pattern": actionName.String(), "maxLength": maxActionNameLength,
			}
		},
		human:  true,
		inputs: []string{InputComment},
		noun:   "command",
		validate: func(value string) error {
			if slices.Contains(collaborationCommands, value) {
				return fmt.Errorf("the action %s has the name of a collaboration command", value)
			}
			return nil
		},
	})
}

// actionMembers are the JSON Schemas of the members that only an
// omnigrex_action trigger takes.
func actionMembers() map[string]any {
	return map[string]any{
		memberDescription: map[string]any{
			"description": "What the omnigrex_action trigger's action does, for the person who chooses it (UI-Q11); every action needs one.",
			"type":        "string", "minLength": 1, "maxLength": MaxActionDescriptionLength,
		},
		memberInput: map[string]any{
			"description": "Whether the omnigrex_action trigger's action takes a text from the person who runs it (UI-Q11); optional without it.",
			"type":        "string", "enum": []any{ActionInputNone, ActionInputOptional, ActionInputRequired},
		},
	}
}

// validateAction checks the members that only an omnigrex_action trigger
// takes, and those that it does not take (UI-Q11): every way to run an action
// runs it, so it has no target, and whoever may run it is decided where it is
// run, not in the Definition (UI-Q12).
func (trigger stageTrigger) validateAction() error {
	if trigger.kind != TriggerAction {
		if trigger.description != "" || trigger.input != "" {
			return fmt.Errorf("the %s trigger %s takes no %s or %s; only an %s trigger does", trigger.kind, trigger.value, memberDescription, memberInput, TriggerAction)
		}
		return nil
	}
	switch {
	case trigger.targeted:
		return fmt.Errorf("the action %s takes no member %s: it runs wherever a person runs it", trigger.value, memberOn)
	case trigger.actor != "":
		return fmt.Errorf("the action %s takes no member %s", trigger.value, memberActor)
	case trigger.description == "":
		return errors.New("the action " + trigger.value + " has no description")
	}
	return nil
}

// oneLine is text on one line, as a list of actions shows it.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
