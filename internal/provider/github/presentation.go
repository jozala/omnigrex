package github

import (
	"context"
	"errors"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
)

// Present implements integration.Provider: it presents the Work Item's
// latest Attempt on its Issue through the github_label indicators of the
// Attempt's own Definition snapshot, level-based (plan section 3.11, Q19,
// Q31, decision 0069), in every state of the Attempt: while a Stage with a
// status indicator is active, the Issue has that label and no other Stage
// status label of the Definition, whoever added it; with no active Stage it
// has none; it has the waiting_for_input label only while an active
// activation of the ACTIVE Attempt waits for a human answer (decision
// 0069); and it has the completed label (Q28) only once the Attempt is
// COMPLETED and the human_handoff label (Q12) only once it is in Human
// Handoff. Every presentation writes the current states again, so a label
// that someone removed while its state lasts is restored, and one added
// while its state does not hold is removed. A state without a declared
// indicator shows nothing (Q32). Labels are matched as GitHub names them,
// in any case.
//
// The labels an earlier Attempt presented stay managed under the names its
// own snapshot gave them (V3 carry-over 3), so a new Attempt removes them
// though the default branch renamed them since; a label the latest
// Definition names otherwise, such as a trigger label, is left alone. An
// earlier Attempt whose snapshot was not restored contributes no label.
func (provider *Integration) Present(ctx context.Context, presentation integration.Presentation) error {
	if len(presentation.Attempts) == 0 {
		return errors.New("the presentation has no Attempt")
	}
	attempt := presentation.Attempts[len(presentation.Attempts)-1]
	if !attempt.Restored {
		return errors.New("the presentation has no Definition of the latest Attempt")
	}
	restored := attempt.Definition
	var desired labelNames
	for _, active := range attempt.Active {
		if stage, found := restored.Stage(active); found {
			desired = desired.withIndicator(stage.Status())
		}
	}
	if attempt.Waiting {
		desired = desired.withIndicator(restored.StateIndicator(definition.StateWaitingForInput))
	}
	switch {
	case attempt.Completed:
		desired = desired.withIndicator(restored.StateIndicator(definition.StateCompleted))
	case attempt.HumanHandoff:
		desired = desired.withIndicator(restored.StateIndicator(definition.StateHumanHandoff))
	}
	managed := presentedLabels(restored)
	named := labelNames(Labels(restored))
	for _, earlier := range presentation.Attempts[:len(presentation.Attempts)-1] {
		if !earlier.Restored {
			continue
		}
		for _, label := range presentedLabels(earlier.Definition) {
			_, current := managed.find(label)
			_, other := named.find(label)
			if !current && !other {
				managed = append(managed, label)
			}
		}
	}
	issue, err := provider.issue(ctx, "", presentation.WorkItem)
	if err != nil {
		return err
	}
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	// The managed labels are distinct in any case: the Definition's rules
	// give each indicator to one state or Stage only (validateLabels).
	for _, label := range managed {
		_, wanted := desired.find(label)
		name, found := present.find(label)
		switch {
		case wanted && !found:
			if err := issue.add(ctx, label); err != nil {
				return err
			}
		case !wanted && found:
			if err := issue.remove(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// presentedLabels returns the labels of a Definition's github_label
// indicators, which a presentation of an Attempt on it manages.
func presentedLabels(parsed definition.Definition) labelNames {
	var labels labelNames
	for _, indicator := range indicatorLabels(parsed) {
		labels = append(labels, indicator.label)
	}
	return labels
}

// withIndicator returns names with the label of a declared github_label
// indicator; an undeclared indicator, or one of another kind, adds none.
func (names labelNames) withIndicator(indicator definition.Indicator, declared bool) labelNames {
	if !declared || indicator.Kind != IndicatorLabel {
		return names
	}
	return append(names, indicator.Value)
}
