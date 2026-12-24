package github

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// resumeLabel is the label whose addition resumes a Work Item in Human
// Handoff in a new Attempt (Q12), as the legacy coordinator's run label did.
const resumeLabel = "omnigrex:run"

// legacyLabels are the labels of the legacy coordinator that the webhook
// intake still recognizes.
var legacyLabels = []string{resumeLabel, "omnigrex:plan"}

// sameLabel reports whether two label names name one GitHub label: GitHub
// compares label names without regard to case.
func sameLabel(left, right string) bool { return strings.EqualFold(left, right) }

// owned reports whether label names a label that Omnigrex itself owns in
// every repository: a binding label omnigrex:workflow:<name> (Q9), or a
// legacy label omnigrex:run or omnigrex:plan. A Definition never names one
// of them for another purpose.
func owned(label string) bool {
	prefix := webhook.WorkflowBindingLabelPrefix
	if len(label) >= len(prefix) && sameLabel(label[:len(prefix)], prefix) {
		return true
	}
	return slices.ContainsFunc(legacyLabels, func(legacy string) bool { return sameLabel(label, legacy) })
}

// The label rules of a Definition, the GitHub provider's rule of every
// Definition, which binding and omnigrex doctor share through the
// Definition loader: no label it names is one that Omnigrex owns (owned); a
// state's github_label indicator belongs to that state only, distinct from
// the other states' and from every Stage status, while several Stages may
// share one status, since a Work Item has at most one active activation,
// so the statuses of different Stages never show together (Q19, Q31); and
// no label action or github_label trigger names an indicator, which the
// provider presents level-based (decision 0083). GitHub compares label names without regard
// to case, and so do these rules; an error names the label as the
// Definition writes it.
func init() {
	definition.RegisterRule(validateLabels)
}

// indicatorLabel is a github_label indicator of a Definition and the state
// or Stage that declares it; status marks a Stage status.
type indicatorLabel struct {
	owner, label string
	status       bool
}

func validateLabels(parsed definition.Definition) error {
	indicators := indicatorLabels(parsed)
	for index, indicator := range indicators {
		if owned(indicator.label) {
			return fmt.Errorf("%s: the indicator label %s is one that Omnigrex owns", indicator.owner, indicator.label)
		}
		for _, earlier := range indicators[:index] {
			if sameLabel(earlier.label, indicator.label) && !(earlier.status && indicator.status) {
				return fmt.Errorf("%s: the indicator label %s is the indicator label %s of %s; a state's indicator belongs to that state only", indicator.owner, indicator.label, earlier.label, earlier.owner)
			}
		}
	}
	if err := validateActionLabels("on_handoff", parsed.OnHandoff(), indicators); err != nil {
		return err
	}
	if err := validateActionLabels("on_cancel", parsed.OnCancel(), indicators); err != nil {
		return err
	}
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		for _, actions := range actionLists(stage) {
			if err := validateActionLabels("Stage "+stageName, actions, indicators); err != nil {
				return err
			}
		}
		for _, trigger := range stage.Triggers() {
			if trigger.Kind != TriggerLabel {
				continue
			}
			if owned(trigger.Value) {
				return fmt.Errorf("Stage %s: the trigger label %s is one that Omnigrex owns", stageName, trigger.Value)
			}
			if indicator, found := indicatorNamed(indicators, trigger.Value); found {
				return fmt.Errorf("Stage %s: the trigger label %s is the indicator label of %s, which Omnigrex presents", stageName, trigger.Value, indicator.owner)
			}
		}
	}
	return nil
}

// indicatorLabels returns the github_label indicators of a Definition: its
// states' in the order of the states, and then its Stages' statuses in the
// order of the sorted Stage names.
func indicatorLabels(parsed definition.Definition) []indicatorLabel {
	var labels []indicatorLabel
	for _, state := range definition.States() {
		if indicator, declared := parsed.StateIndicator(state); declared && indicator.Kind == IndicatorLabel {
			labels = append(labels, indicatorLabel{owner: "states." + state, label: indicator.Value})
		}
	}
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		if indicator, declared := stage.Status(); declared && indicator.Kind == IndicatorLabel {
			labels = append(labels, indicatorLabel{owner: "Stage " + stageName + " status", label: indicator.Value, status: true})
		}
	}
	return labels
}

// indicatorNamed returns the indicator whose label is label, in any case.
func indicatorNamed(indicators []indicatorLabel, label string) (indicatorLabel, bool) {
	index := slices.IndexFunc(indicators, func(indicator indicatorLabel) bool { return sameLabel(indicator.label, label) })
	if index < 0 {
		return indicatorLabel{}, false
	}
	return indicators[index], true
}

// validateActionLabels checks the labels of a list of actions, those of the
// Issues of new Work Items included: none is a label that Omnigrex owns, such as a
// binding label, which Omnigrex cannot add itself since the events it
// authors are ignored (M6-Q10), or an indicator label, in any case.
func validateActionLabels(owner string, actions []definition.Action, indicators []indicatorLabel) error {
	for _, label := range actionLabels(actions) {
		if owned(label) {
			return fmt.Errorf("%s: the label %s is one that Omnigrex owns", owner, label)
		}
		if indicator, found := indicatorNamed(indicators, label); found {
			return fmt.Errorf("%s: an action names the indicator label %s of %s, which Omnigrex presents", owner, label, indicator.owner)
		}
	}
	return nil
}

// actionLists returns the Stage's action lists: its on_start hook, its
// outcomes' actions by outcome name, and its on_limit_exhausted hook.
func actionLists(stage definition.Stage) [][]definition.Action {
	lists := [][]definition.Action{stage.OnStart()}
	for _, outcome := range stage.Outcomes() {
		lists = append(lists, stage.OutcomeActions(outcome.Name))
	}
	return append(lists, stage.OnLimitExhausted())
}

// actionLabels returns the labels of the label actions of a list and the
// labels of the Issues of the Work Items that its work_item_create actions
// create.
func actionLabels(actions []definition.Action) []string {
	var labels []string
	for _, action := range actions {
		switch action.Kind {
		case ActionLabelAdd, ActionLabelRemove:
			labels = append(labels, action.Value)
		case definition.ActionWorkItemCreate:
			// The Definition's schema validated the options.
			options, _ := definition.DecodeCreationOptions(action.Options)
			labels = append(labels, options.Labels...)
		}
	}
	return labels
}

// Labels returns every label a Definition names, sorted and without
// duplicates: its github_label indicators, the github_label trigger labels,
// and the labels of the label actions, hooks included.
func Labels(parsed definition.Definition) []string {
	labels := append(actionLabels(parsed.OnHandoff()), actionLabels(parsed.OnCancel())...)
	for _, indicator := range indicatorLabels(parsed) {
		labels = append(labels, indicator.label)
	}
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		for _, trigger := range stage.Triggers() {
			if trigger.Kind == TriggerLabel {
				labels = append(labels, trigger.Value)
			}
		}
		for _, actions := range actionLists(stage) {
			labels = append(labels, actionLabels(actions)...)
		}
	}
	slices.Sort(labels)
	return slices.Compact(labels)
}

// CollaborationKinds returns the kinds of the collaboration on GitHub that a
// Definition uses, sorted and without duplicates: github_label as an indicator
// or a trigger, and the actions that comment and label. They have an effect only
// for a Work Item with a Linked Issue (UI-Q14).
func CollaborationKinds(parsed definition.Definition) []string {
	var kinds []string
	if len(indicatorLabels(parsed)) != 0 {
		kinds = append(kinds, IndicatorLabel)
	}
	lists := [][]definition.Action{parsed.OnHandoff(), parsed.OnCancel()}
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		for _, trigger := range stage.Triggers() {
			if trigger.Kind == TriggerLabel {
				kinds = append(kinds, TriggerLabel)
			}
		}
		lists = append(lists, actionLists(stage)...)
	}
	for _, action := range slices.Concat(lists...) {
		switch action.Kind {
		case ActionComment, ActionLabelAdd, ActionLabelRemove:
			kinds = append(kinds, action.Kind)
		}
	}
	slices.Sort(kinds)
	return slices.Compact(kinds)
}
