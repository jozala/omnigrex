package repositorytest

// Phase-two slice V4, review fix round 2: the per-activation refs of a
// checks evaluation, on every binding (integrity review round 2 nits): both
// refs or neither, never changed once recorded, and part of what an ended
// activation keeps (sameChecks).
//
// Decision D2 pins the refs in the Change Proposal association at
// publication instead and drops the per-activation refs if they become
// redundant; this file and its call in RunChecksEvaluation then go with
// them.

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func runChecksRefs(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("SaveStoresTheRecordedRefs", func(t *testing.T) {
		repositories := open(t)
		item := refsActivation(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if checks := got.Attempts[0].Activations[1].Checks; checks == nil || checks.HeadRef != "omnigrex/issue-1" || checks.BaseRef != "main" {
			t.Errorf("Get() checks evaluation = %+v, want the refs omnigrex/issue-1 and main", checks)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"ChecksWithOnlyAHeadRef", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.HeadRef = "omnigrex/issue-1"
		}},
		{"ChecksWithOnlyABaseRef", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.BaseRef = "main"
		}},
		{"RecordedHeadRefChanged", refsActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.HeadRef = "renamed/issue-1"
		}},
		{"RecordedBaseRefChanged", refsActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.BaseRef = "release"
		}},
		{"RecordedRefsCleared", refsActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.HeadRef, item.Attempts[0].Activations[1].Checks.BaseRef = "", ""
		}},
		{"RefsAddedToAnEndedChecksActivation", endedUnfrozenActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.HeadRef, item.Attempts[0].Activations[1].Checks.BaseRef = "omnigrex/issue-1", "main"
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
		})
	}
}

// refsActivation stores Attempt 1, active, whose ci activation recorded the
// refs of its Change Proposal.
func refsActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withChecksActivation(withAttempt(repositories, t, item, repository.AttemptActive))
	item.Attempts[0].Activations[1].Checks.HeadRef, item.Attempts[0].Activations[1].Checks.BaseRef = "omnigrex/issue-1", "main"
	return saved(t, repositories, item)
}
