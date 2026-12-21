package github

import (
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// TriggerLabel activates its Stage when an actor adds the label to the Work
// Item's Issue, or with on: change_proposal to its current Change Proposal
// (plan section 3.5, Q16).
const TriggerLabel = "github_label"

// IndicatorLabel presents a state as the label on the Work Item's Issue
// (plan section 3.11, Q31).
const IndicatorLabel = "github_label"

// StartedByLabel is the started_by entry that admits a human's binding
// label, omnigrex:workflow:<name>, on an Issue (M7-Q23).
const StartedByLabel = "github_label"

// The github_label trigger is edge-triggered: the addition of the label
// fires it, never the label's presence, and the coordinator removes the
// label from where it was added, the Issue or the Pull Request, once it
// consumed the addition. The github_label indicator is
// level-based: the label is on the Issue exactly while its state lasts,
// restored when someone removes it and removed when the state ends
// (Present). Both follow the label rules of the Definition
// (validateLabels): no label is one that Omnigrex owns, no trigger label is
// an indicator, and no two states or Stages share an indicator, in any
// case. GitHub compares label names without regard to case, and so does the
// one-Stage-per-label rule.
func init() {
	definition.RegisterHumanBinding(StartedByLabel)
	definition.RegisterIndicatorKind(definition.IndicatorKind{
		Name: IndicatorLabel,
		Value: func() map[string]any {
			return definition.LabelSchema("The label that Omnigrex keeps on the Issue while the state lasts.")
		},
	})
	definition.RegisterTriggerKind(definition.TriggerKind{
		Name: TriggerLabel,
		Value: func() map[string]any {
			return definition.LabelSchema("The label whose addition to the Issue, or to its Change Proposal with on: change_proposal, activates the Stage.")
		},
		Human:   true,
		Key:     strings.ToLower,
		Consume: ActionLabelRemove,
		Noun:    "label",
		Target:  triggerTarget,
	})
}
