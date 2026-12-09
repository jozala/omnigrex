package definition

import "strings"

// TriggerLabel activates its Stage when an actor adds the label to the Work
// Item's Issue (plan section 3.5).
const TriggerLabel = "github_label"

// The github_label trigger is edge-triggered: the addition of the label
// fires it, never the label's presence, and the coordinator removes the
// label once it consumed the addition. The label follows the label rules of
// the Definition (Definition.validateLabels): it is no label that Omnigrex
// owns and no Stage status label, in any case. GitHub compares label names
// without regard to case, and so does the one-Stage-per-label rule.
func init() {
	registerTriggerKind(triggerKind{
		name: TriggerLabel,
		value: func() map[string]any {
			return labelSchema("The label whose addition to the Issue activates the Stage.")
		},
		human: true,
		key:   strings.ToLower,
	})
}
