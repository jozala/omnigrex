package repositorytest

import (
	"strconv"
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

// runRebinding checks the positive counterpart of the Workflow's invariants
// (slice V11; M8 slice S6, UI-Q28, Q29): a Work Item without an ACTIVE Attempt,
// also one that nobody started and that has no Workflow, gets a Workflow in the
// write that starts its next Attempt.
// That Attempt's activation here is of a Stage without a Participant or a
// Turn, such as a github_checks Stage, so the check does not depend on how
// the earlier Workflow's Participants are kept.
func runRebinding(t *testing.T, binding Binding) {
	for name, before := range map[string]func(repository.Repositories, *testing.T) repository.WorkItem{
		"SaveRebindsADormantWorkItemToAnotherWorkflow": func(repositories repository.Repositories, t *testing.T) repository.WorkItem {
			return dormantWorkItem(repositories, t, create(t, repositories, "work-item-1"))
		},
		"SaveStartsAnotherWorkflowAfterACompletedAttempt": func(repositories repository.Repositories, t *testing.T) repository.WorkItem {
			return completedAttempt(repositories, t, create(t, repositories, "work-item-1"))
		},
		"SaveStartsTheFirstWorkflow": func(repositories repository.Repositories, t *testing.T) repository.WorkItem {
			if err := repositories.Snapshots.Put(t.Context(), otherDefinition); err != nil {
				t.Fatal(err)
			}
			created, err := repositories.WorkItems.Create(t.Context(), newWorkItem("work-item-1", ""))
			if err != nil {
				t.Fatalf("Create() of a Work Item without a Workflow error = %v", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() of a Work Item without a Workflow", got, created)
			// Saving it without starting it keeps it without a Workflow.
			created.Closed = true
			created = saved(t, repositories, created)
			created.Closed = false
			return saved(t, repositories, created)
		},
	} {
		t.Run(name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := before(repositories, t)
			item.Workflow, item.Dormant = "y", false
			number := len(item.Attempts) + 1
			next := attemptOf(number, otherDefinition.Hash, repository.AttemptActive, strconv.Itoa(number))
			next.Activations[0].Stage, next.Activations[0].Participant, next.Activations[0].TurnRequestID = "checks", "", ""
			item.Attempts = append(item.Attempts, next)
			saved, err := repositories.WorkItems.Save(t.Context(), item)
			if err != nil {
				t.Fatalf("Save() error = %v, want the Workflow stored with its Attempt", err)
			}
			want := item
			want.Revision = item.Revision + 1
			wantWorkItem(t, "Save()", saved, want)
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after the start", got, want)
			if got.Dormant || got.Closed {
				t.Errorf("Get() after the start: (Dormant, Closed) = (%t, %t), want an open Work Item", got.Dormant, got.Closed)
			}
		})
	}
}
