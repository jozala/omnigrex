package github

import (
	"context"
	"errors"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/provider/github/githubsettings"
)

// Present implements integration.Provider: it projects the Work Item's
// latest Attempt on its Issue as labels, level-based (Q19, decision 0069),
// in every state of the Attempt: while a Stage with a status label is
// active, the Issue has that label and no other Stage status label of the
// Definition, whoever added it; with no active Stage it has none; it has
// the waiting label only while an active activation of the ACTIVE Attempt
// waits for a human answer (decision 0069), which is no Stage status label;
// it has the COMPLETED label (Q28) only once the Attempt is COMPLETED and
// the Human Handoff label (Q12) only once it is in Human Handoff, of the
// repository's GitHub settings at the Attempt's commit, so a later Attempt
// clears the label of an earlier one and no two of the three coexist.
// Labels are matched as GitHub names them, in any case.
//
// The labels an earlier Attempt projected stay managed under the names its
// own snapshot and settings gave them (V3 carry-over 3), so a new Attempt
// removes them though the default branch renamed them since; a label the
// latest Definition names otherwise, such as a trigger label, is left
// alone. An earlier Attempt whose snapshot was not restored contributes
// only its recorded labels.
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
		if stage, found := restored.Stage(active); found && stage.StatusLabel() != "" {
			desired = append(desired, stage.StatusLabel())
		}
	}
	if attempt.Waiting {
		desired = append(desired, githubsettings.WaitingLabel)
	}
	issue, err := provider.issue(ctx, "", presentation.WorkItem)
	if err != nil {
		return err
	}
	completed, handoff := attempt.CompletedLabel, attempt.HandoffLabel
	managed := append(labelNames(restored.StatusLabels()), githubsettings.WaitingLabel, completed, handoff)
	earlier := earlierProjectedLabels(presentation.Attempts[:len(presentation.Attempts)-1])
	named := labelNames(Labels(restored))
	for _, label := range earlier {
		_, current := managed.find(label)
		_, other := named.find(label)
		if !current && !other {
			managed = append(managed, label)
		}
	}
	switch {
	case attempt.Completed:
		desired = append(desired, completed)
	case attempt.HumanHandoff:
		desired = append(desired, handoff)
	}
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	// The managed labels are distinct in any case: Stage status labels
	// are (Q19), the binding rejects a Definition that names a projected
	// label of the settings, and neither may name the waiting label.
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

// earlierProjectedLabels returns the labels that earlier Attempts may have
// projected, under the names of each Attempt's own snapshot and recorded
// labels: its Stage status labels and its COMPLETED and Human Handoff
// labels.
func earlierProjectedLabels(attempts []integration.PresentedAttempt) labelNames {
	var labels labelNames
	add := func(label string) {
		if _, found := labels.find(label); !found {
			labels = append(labels, label)
		}
	}
	for _, attempt := range attempts {
		if attempt.Restored {
			for _, label := range attempt.Definition.StatusLabels() {
				add(label)
			}
		}
		add(attempt.CompletedLabel)
		add(attempt.HandoffLabel)
	}
	return labels
}
