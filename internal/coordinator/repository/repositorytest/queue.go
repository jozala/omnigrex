package repositorytest

// Phase-two slice V5 (plan section 3.9, Q15): the activation queue. At most
// one activation of a Work Item is active; further accepted requests wait as
// PENDING activations in FIFO order. A newly queued request for a Stage
// supersedes an older queued request for the same Stage, and a queued
// request whose revision is no longer current is rejected at dequeue. Both
// end the queued activation without its ever having been active, with the
// reason recorded, so the Work Item's history shows why it never ran.
//
// Expected API of package internal/coordinator/repository, beside V3's and
// V6's:
//
//	type Activation struct {
//		...
//		// Revision is the revision reference the activation's trigger
//		// carried, such as the Change Proposal head a review was
//		// submitted on or a push updated, or "" when it carried none. It
//		// is recorded when the activation is requested and never changes.
//		Revision string
//		// Dropped records why a queued activation ended without having
//		// been active, or "" when it was not dropped. Only an ENDED
//		// activation with no Turn grant, no declaration, and not settling
//		// is dropped, and Dropped never changes once recorded.
//		Dropped DropReason
//	}
//	type DropReason string
//	const (
//		DropSuperseded    DropReason = "SUPERSEDED"
//		DropStaleRevision DropReason = "STALE_REVISION"
//	)

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

const queuedRevision = "dddddddddddddddddddddddddddddddddddddddd"

// RunActivationQueue runs the activation queue checks against open.
func RunActivationQueue(t *testing.T, open Open) {
	t.Run("SaveStoresQueuedActivationsInOrderWithTheirRevisions", func(t *testing.T) {
		repositories := open(t)
		item := queuedActivations(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get()", got, item)
		activations := got.Attempts[0].Activations
		if len(activations) != 3 || activations[1].ID != "activation-fix" || activations[2].ID != "activation-notes" {
			t.Fatalf("Get() activations = %+v, want the active one, then the queue in order", activations)
		}
		if activations[1].OnChangeProposal || !activations[2].OnChangeProposal {
			t.Errorf("Get() targets = (%t, %t), want the command's on the Change Proposal only", activations[1].OnChangeProposal, activations[2].OnChangeProposal)
		}
		if activations[1].Revision != queuedRevision || activations[2].Revision != "" {
			t.Errorf("Get() revisions = (%q, %q), want (%s, none)", activations[1].Revision, activations[2].Revision, queuedRevision)
		}
	})
	for _, reason := range []repository.DropReason{repository.DropSuperseded, repository.DropStaleRevision} {
		t.Run("SaveStoresAQueuedActivationDropped"+string(reason), func(t *testing.T) {
			repositories := open(t)
			item := queuedActivations(repositories, t, create(t, repositories, "work-item-1"))
			item.Attempts[0].Activations[1].State = repository.ActivationEnded
			item.Attempts[0].Activations[1].Dropped = reason
			item = saved(t, repositories, item)
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get()", got, item)
			if dropped := got.Attempts[0].Activations[1]; dropped.State != repository.ActivationEnded || dropped.Dropped != reason || dropped.Revision != queuedRevision {
				t.Errorf("Get() dropped activation = %+v, want ENDED, dropped %s, with its revision", dropped, reason)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"APendingDroppedActivation", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Dropped = repository.DropSuperseded
		}},
		{"AnActiveDroppedActivation", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Dropped = repository.DropSuperseded
		}},
		{"AnUnknownDropReason", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].State = repository.ActivationEnded
			item.Attempts[0].Activations[1].Dropped = "CANCELLED"
		}},
		{"DroppingAnActivationThatWasActive", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State = repository.ActivationEnded
			item.Attempts[0].Activations[0].Dropped = repository.DropStaleRevision
		}},
		{"ADroppedActivationWithATurnGrant", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].State = repository.ActivationEnded
			item.Attempts[0].Activations[1].Capabilities = []string{"get_work_item"}
			item.Attempts[0].Activations[1].Dropped = repository.DropStaleRevision
		}},
		{"ADroppedActivationWithADeclaration", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].State = repository.ActivationEnded
			declare(&item.Attempts[0].Activations[1])
			item.Attempts[0].Activations[1].Dropped = repository.DropSuperseded
		}},
		{"AChangedDropReason", droppedQueued, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Dropped = repository.DropStaleRevision
		}},
		{"AClearedDropReason", droppedQueued, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Dropped = ""
		}},
		{"AChangedRevision", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Revision = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
		}},
		{"ARemovedRevision", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Revision = ""
		}},
		{"AChangedTarget", queuedActivations, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[2].OnChangeProposal = false
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			changed := item.Clone()
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", got, item)
		})
	}
	// A dropped activation consumed no budget and never ran, so the Attempt
	// may complete after it, and its activation of the same Stage starts
	// after it.
	t.Run("SaveStoresAnAttemptThatCompletesAfterADroppedActivation", func(t *testing.T) {
		repositories := open(t)
		item := droppedQueued(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts[0].Activations[0].State = repository.ActivationEnded
		declare(&item.Attempts[0].Activations[0])
		item.Attempts[0].Activations[2].State = repository.ActivationEnded
		item.Attempts[0].State = repository.AttemptCompleted
		item = saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get()", got, item)
	})
}

// queuedActivations stores Attempt 1, active, with its active development activation
// and two queued activations behind it: activation-fix of Stage review_fix,
// requested by a review at queuedRevision, and activation-notes of Stage
// notes, requested by a command on the Change Proposal that carries no
// revision (phase-two V10).
func queuedActivations(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	fix := activation("activation-fix", "activation-fix", repository.ActivationPending)
	fix.Stage, fix.Trigger, fix.Revision = "review_fix", "github_pull_request_review:changes_requested", queuedRevision
	notes := activation("activation-notes", "activation-notes", repository.ActivationPending)
	notes.Stage, notes.Trigger = "notes", "omnigrex_action:release-notes"
	notes.Occurrence, notes.OnChangeProposal = "delivery-notes", true
	item.Attempts[0].Activations = append(item.Attempts[0].Activations, fix, notes)
	return saved(t, repositories, item)
}

// droppedQueued is queuedActivations with activation-fix dropped as superseded.
func droppedQueued(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = queuedActivations(repositories, t, item)
	item.Attempts[0].Activations[1].State = repository.ActivationEnded
	item.Attempts[0].Activations[1].Dropped = repository.DropSuperseded
	return saved(t, repositories, item)
}
