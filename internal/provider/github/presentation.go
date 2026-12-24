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
// Q31, decision 0069), in every state of the Attempt
// (PresentedAttempt.Shown): while a Stage with a status indicator is
// active, the Issue has that label and no other Stage status label of the
// Definition, whoever added it, though several Stages may share one; with
// no active Stage it has none; it has the waiting_for_input label only while an active
// activation of the ACTIVE Attempt waits for a human answer (decision
// 0069); it has the idle label only while the ACTIVE Attempt has no
// activation active or queued and no ending outcome completing it
// (decision 0095); and it has the completed label (Q28) only once the Attempt is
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
	if !linked(presentation.WorkItem) {
		// Nothing shows the labels until the Work Item gets its Linked Issue,
		// which has them presented again.
		return nil
	}
	attempt := presentation.Attempts[len(presentation.Attempts)-1]
	if !attempt.Restored {
		return errors.New("the presentation has no Definition of the latest Attempt")
	}
	restored := attempt.Definition
	desired := shownLabels(attempt.Shown())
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
	issue, err := provider.issue(ctx, "", presentation.WorkItem, 0)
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
// indicators, which a presentation of an Attempt on it manages, each once,
// though several Stages may share a status label.
func presentedLabels(parsed definition.Definition) labelNames {
	var labels labelNames
	for _, indicator := range indicatorLabels(parsed) {
		if _, found := labels.find(indicator.label); !found {
			labels = append(labels, indicator.label)
		}
	}
	return labels
}

// shownLabels returns the labels of the github_label indicators among the
// shown ones; an indicator of another kind adds none.
func shownLabels(shown []definition.Indicator) labelNames {
	var labels labelNames
	for _, indicator := range shown {
		if indicator.Kind == IndicatorLabel {
			labels = append(labels, indicator.Value)
		}
	}
	return labels
}
