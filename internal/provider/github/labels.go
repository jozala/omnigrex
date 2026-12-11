package github

import (
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/provider/github/githubsettings"
)

// The label rules of a Definition, the GitHub provider's rule of every
// Definition: no label it names is one that Omnigrex owns in every
// repository (githubsettings.Builtin), two Stages never share a status
// label, since status labels are mutually exclusive (Q19), and no label
// action or github_label trigger names a status label, which the coordinator
// projects level-based (Q19). GitHub compares label names without regard to
// case, and so do these rules.
func init() {
	definition.RegisterRule(validateLabels)
}

func validateLabels(parsed definition.Definition) error {
	var statusLabels []string
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		label := stage.StatusLabel()
		if label == "" {
			continue
		}
		if slices.ContainsFunc(statusLabels, func(other string) bool { return githubsettings.SameLabel(other, label) }) {
			return fmt.Errorf("Stage %s: the status label %s is another Stage's", stageName, label)
		}
		statusLabels = append(statusLabels, label)
	}
	if err := validateActionLabels("on_handoff", parsed.OnHandoff(), statusLabels); err != nil {
		return err
	}
	if err := validateActionLabels("on_cancel", parsed.OnCancel(), statusLabels); err != nil {
		return err
	}
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		if githubsettings.Builtin(stage.StatusLabel()) {
			return fmt.Errorf("Stage %s: the status label %s is one that Omnigrex owns", stageName, stage.StatusLabel())
		}
		for _, actions := range actionLists(stage) {
			if err := validateActionLabels("Stage "+stageName, actions, statusLabels); err != nil {
				return err
			}
		}
	}
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		for _, trigger := range stage.Triggers() {
			if trigger.Kind != TriggerLabel {
				continue
			}
			if githubsettings.Builtin(trigger.Value) {
				return fmt.Errorf("Stage %s: the trigger label %s is one that Omnigrex owns", stageName, trigger.Value)
			}
			if slices.ContainsFunc(statusLabels, func(status string) bool { return githubsettings.SameLabel(status, trigger.Value) }) {
				return fmt.Errorf("Stage %s: the trigger label %s is a status label, which Omnigrex projects", stageName, trigger.Value)
			}
		}
	}
	return nil
}

// validateActionLabels checks the labels of a list of actions: none is a
// label that Omnigrex owns or a Stage status label, in any case.
func validateActionLabels(owner string, actions []definition.Action, statusLabels []string) error {
	for _, label := range actionLabels(actions) {
		if githubsettings.Builtin(label) {
			return fmt.Errorf("%s: the label %s is one that Omnigrex owns", owner, label)
		}
		if slices.ContainsFunc(statusLabels, func(status string) bool { return githubsettings.SameLabel(status, label) }) {
			return fmt.Errorf("%s: a label action names the status label %s, which Omnigrex projects", owner, label)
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

// actionLabels returns the labels of the label actions of a list.
func actionLabels(actions []definition.Action) []string {
	var labels []string
	for _, action := range actions {
		if action.Kind == ActionLabelAdd || action.Kind == ActionLabelRemove {
			labels = append(labels, action.Value)
		}
	}
	return labels
}

// Labels returns every label a Definition names, sorted and without
// duplicates: the Stage status labels, the github_label trigger labels, and
// the labels of the label actions, hooks included. The binding checks them
// against the COMPLETED and Human Handoff labels of the repository's GitHub
// settings file, which the Definition alone does not know.
func Labels(parsed definition.Definition) []string {
	labels := append(actionLabels(parsed.OnHandoff()), actionLabels(parsed.OnCancel())...)
	for _, stageName := range parsed.StageNames() {
		stage, _ := parsed.Stage(stageName)
		if stage.StatusLabel() != "" {
			labels = append(labels, stage.StatusLabel())
		}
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
