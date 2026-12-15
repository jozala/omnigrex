package repositorytest

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

const investigatedCommit = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

// runStageOutput checks the Stage output of a declaration (M6-Q5, M6-Q6,
// decision 0092): it is recorded with its redacted copy as part of the
// immutable declaration, a plan revision records its number in the Work
// Item with the default-branch commit its Turn investigated, and a wait
// keeps the output of the declaration that began it.
func runStageOutput(t *testing.T, binding Binding) {
	t.Run("SaveStoresTheStageOutputAndPlanRevision", func(t *testing.T) {
		repositories := binding.Open(t)
		item := planPublished(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() of a published plan", got, item)
		activation := got.Attempts[0].Activations[0]
		if activation.OutcomeOutput != "# Plan\n\nUse token-1." || activation.RedactedOutcomeOutput != "# Plan\n\nUse [REDACTED]." {
			t.Errorf("stored output = (%q, %q), want the output as written and its redacted copy", activation.OutcomeOutput, activation.RedactedOutcomeOutput)
		}
		if activation.PlanRevision != 1 || activation.InvestigatedCommit != investigatedCommit {
			t.Errorf("stored plan revision = (P%d, %q), want (P1, %q)", activation.PlanRevision, activation.InvestigatedCommit, investigatedCommit)
		}
	})
	t.Run("SaveStoresTheStageOutputOfAWait", func(t *testing.T) {
		repositories := binding.Open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		activation := &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
		activation.OutcomeOutput, activation.RedactedOutcomeOutput = "Draft with token-1.", "Draft with [REDACTED]."
		item = saved(t, repositories, item)
		activation = &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
		activation.OutcomeOutput, activation.RedactedOutcomeOutput = "", ""
		wait := openWait()
		wait.Output, wait.RedactedOutput = "Draft with token-1.", "Draft with [REDACTED]."
		item.Waits = append(item.Waits, wait)
		item = saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWaits(t, "Get() of a wait with a Stage output", got, []repository.Wait{wait})
		changed := got.Clone()
		changed.Waits[0].Output = "Another draft."
		if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
			t.Fatalf("Save() of a wait whose output changed error = %v, want ErrInvalid", err)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"ChangedStageOutput", planPublished, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].OutcomeOutput = "# Another plan"
		}},
		{"ChangedRedactedStageOutput", planPublished, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].RedactedOutcomeOutput = "# Another plan"
		}},
		{"ChangedPlanRevision", planPublished, func(item *repository.WorkItem) { item.Attempts[0].Activations[0].PlanRevision = 2 }},
		{"ChangedInvestigatedCommit", planPublished, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].InvestigatedCommit = "ffffffffffffffffffffffffffffffffffffffff"
		}},
		{"ARedactedStageOutputWithoutTheOutput", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].RedactedOutcomeOutput = "# Plan"
		}},
		{"APlanRevisionWithoutItsInvestigatedCommit", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].PlanRevision = 1
		}},
		{"AnInvestigatedCommitWithoutItsPlanRevision", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].InvestigatedCommit = investigatedCommit
		}},
		{"ARepeatedPlanRevision", planPublished, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State = repository.ActivationEnded
			second := activation("activation-2", "turn-request-2", repository.ActivationActive)
			publishPlan(&second, "operation-2")
			item.Attempts[0].Activations = append(item.Attempts[0].Activations, second)
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			before := cloneWorkItem(item)
			changed := cloneWorkItem(item)
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", got, before)
		})
	}
}

// planPublished stores Attempt 1, active, whose active activation recorded
// the declaration of plan revision P1 with its Stage output.
func planPublished(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	publishPlan(&item.Attempts[0].Activations[0], "operation-1")
	return saved(t, repositories, item)
}

// publishPlan records on activation the declaration of plan revision P1,
// whose Stage output holds a credential.
func publishPlan(activation *repository.Activation, operation string) {
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "planned", "Planned the greeting.", operation
	activation.OutcomeOutput, activation.RedactedOutcomeOutput = "# Plan\n\nUse token-1.", "# Plan\n\nUse [REDACTED]."
	activation.PlanRevision, activation.InvestigatedCommit = 1, investigatedCommit
}
