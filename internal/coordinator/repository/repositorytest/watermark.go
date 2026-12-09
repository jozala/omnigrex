package repositorytest

// Phase-two slice V3, review fix round 1 (C3): an activation records the
// Change Proposal its review watermark was captured from with its Turn
// grant, so that a review activation without a watermark of the Work Item's
// associated Change Proposal has no review evidence (Q5). Every binding
// stores it with the grant, never without one, and never changes it.

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// RunReviewWatermark runs the review watermark checks against open.
func RunReviewWatermark(t *testing.T, open Open) {
	t.Run("SaveStoresTheReviewWatermarkWithItsChangeProposal", func(t *testing.T) {
		repositories := open(t)
		item := watermarkedActivation(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if activation := got.Attempts[0].Activations[0]; activation.ReviewWatermark != 7 || activation.ReviewWatermarkProposal != 9001 {
			t.Errorf("Get() activation = %+v, want the review watermark 7 of the Change Proposal 9001", activation)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"ReviewWatermarkProposalWithoutAGrant", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].ReviewWatermarkProposal = 9001
		}},
		{"NegativeReviewWatermarkProposal", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Capabilities = []string{"get_issue"}
			item.Attempts[0].Activations[0].ReviewWatermarkProposal = -1
		}},
		{"ChangedReviewWatermarkProposal", watermarkedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].ReviewWatermarkProposal = 9002
		}},
		{"RemovedReviewWatermarkProposal", watermarkedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].ReviewWatermarkProposal = 0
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
}

// watermarkedActivation stores Attempt 1, active, whose activation recorded
// its Turn grant and the review watermark 7 of the Change Proposal 9001.
func watermarkedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	activation := &item.Attempts[0].Activations[0]
	activation.Capabilities = []string{"get_issue", "submit_review"}
	activation.ReviewWatermark, activation.ReviewWatermarkProposal = 7, 9001
	return saved(t, repositories, item)
}
