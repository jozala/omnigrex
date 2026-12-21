package repositorytest

import (
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// stateTimesEpoch is when the waits and activations of runStateTimes began
// and ended, to the microsecond, as the store keeps them.
var stateTimesEpoch = time.Date(2026, 12, 21, 9, 30, 15, 123456000, time.UTC)

// runStateTimes checks the times that tell list_work_items since when an
// Attempt waits or is idle (M7 slice S9): a wait records when it began and
// an activation when it ended, both stored to the microsecond, zero when
// not recorded, and neither changes once recorded; only an ended
// activation records its end.
func runStateTimes(t *testing.T, binding Binding) {
	t.Run("SaveStoresWhenAWaitBegan", func(t *testing.T) {
		repositories := binding.Open(t)
		item := waitingSince(repositories, t, create(t, repositories, "work-item-1"), stateTimesEpoch)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Waits) != 1 || !got.Waits[0].Began.Equal(stateTimesEpoch) {
			t.Errorf("stored Waits = %+v, want one that began at %s", got.Waits, stateTimesEpoch)
		}
	})
	t.Run("SaveStoresWhenAnActivationEnded", func(t *testing.T) {
		repositories := binding.Open(t)
		ended := stateTimesEpoch.Add(time.Hour)
		item := endedAt(repositories, t, create(t, repositories, "work-item-1"), ended)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if activation := got.Attempts[0].Activations[0]; !activation.Ended.Equal(ended) {
			t.Errorf("stored activation = %+v, want it ended at %s", activation, ended)
		}
		unrecorded := endedActivation(repositories, t, create(t, repositories, "work-item-2"))
		if got, err = repositories.WorkItems.Get(t.Context(), unrecorded.ID); err != nil || !got.Attempts[0].Activations[0].Ended.IsZero() {
			t.Errorf("stored activation without its end = %+v (%v), want no time", got.Attempts[0].Activations[0], err)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"AWaitThatChangesWhenItBegan", func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
			return waitingSince(repositories, t, item, stateTimesEpoch)
		}, func(item *repository.WorkItem) { item.Waits[0].Began = stateTimesEpoch.Add(time.Second) }},
		{"AWaitThatForgetsWhenItBegan", func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
			return waitingSince(repositories, t, item, stateTimesEpoch)
		}, func(item *repository.WorkItem) { item.Waits[0].Began = time.Time{} }},
		{"AnEndThatChanges", func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
			return endedAt(repositories, t, item, stateTimesEpoch)
		}, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Ended = stateTimesEpoch.Add(time.Second)
		}},
		{"AnEndRecordedLater", endedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Ended = stateTimesEpoch
		}},
		{"AnEndOfAnActiveActivation", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Ended = stateTimesEpoch
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			changed := item.Clone()
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
		})
	}
}

// waitingSince stores Attempt 1, active, whose activation waits for an
// answer since began.
func waitingSince(repositories repository.Repositories, t *testing.T, item repository.WorkItem, began time.Time) repository.WorkItem {
	t.Helper()
	item = activeAttempt(repositories, t, item)
	activation := &item.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
	item = saved(t, repositories, item)
	item.Attempts[0].Activations[0].Outcome = ""
	item.Attempts[0].Activations[0].OutcomeSummary = ""
	item.Attempts[0].Activations[0].OutcomeOperation = ""
	wait := openWait()
	wait.Began = began
	item.Waits = append(item.Waits, wait)
	return saved(t, repositories, item)
}

// endedAt stores Attempt 1, active, whose activation ended at ended with
// the outcome published.
func endedAt(repositories repository.Repositories, t *testing.T, item repository.WorkItem, ended time.Time) repository.WorkItem {
	t.Helper()
	item = activeAttempt(repositories, t, item)
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	item.Attempts[0].Activations[0].Ended = ended
	declare(&item.Attempts[0].Activations[0])
	return saved(t, repositories, item)
}
