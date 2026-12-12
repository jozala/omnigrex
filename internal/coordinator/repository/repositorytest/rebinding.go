package repositorytest

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// closedWorkItem stores Attempt 1, completed, of a Work Item whose Issue was
// closed, which ended its Workflow (Q9, Q12).
func closedWorkItem(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = completedAttempt(repositories, t, item)
	item.Closed = true
	return saved(t, repositories, item)
}

// dormantWorkItem stores Attempt 1, completed, of a Work Item whose Issue
// was closed and reopened: the Work Item is dormant.
func dormantWorkItem(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = closedWorkItem(repositories, t, item)
	item.Closed, item.Dormant = false, true
	return saved(t, repositories, item)
}

// runRebinding checks the positive counterpart of the binding's invariants
// (slice V11, plan section 3.1): a binding ends with its Workflow, so a
// dormant Work Item, whose Issue was reopened after its closure, may be
// bound to a different Workflow in the write that starts its next Attempt.
// That Attempt's activation here is of a Stage without a Participant or a
// Turn, such as a github_checks Stage, so the check does not depend on how
// the earlier Workflow's Participants are kept.
func runRebinding(t *testing.T, binding Binding) {
	t.Run("SaveRebindsADormantWorkItemToAnotherWorkflow", func(t *testing.T) {
		repositories := binding.Open(t)
		item := dormantWorkItem(repositories, t, create(t, repositories, "work-item-1"))
		item.Workflow, item.Dormant = "y", false
		next := attemptOf(2, otherDefinition.Hash, repository.AttemptActive, "2")
		next.Activations[0].Stage, next.Activations[0].Participant, next.Activations[0].TurnRequestID = "checks", "", ""
		item.Attempts = append(item.Attempts, next)
		saved, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() error = %v, want the rebinding of the dormant Work Item stored", err)
		}
		want := item
		want.Revision = item.Revision + 1
		wantWorkItem(t, "Save()", saved, want)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after the rebinding", got, want)
		if got.Dormant || got.Closed {
			t.Errorf("Get() after the rebinding: (Dormant, Closed) = (%t, %t), want an open Work Item", got.Dormant, got.Closed)
		}
	})
}
