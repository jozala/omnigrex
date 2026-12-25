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
// Attempt waits or is idle (M7 slice S9), and the timeline of a Work Item what
// happened when (UI-Q7): a wait records when it began, an activation when it
// started and ended, and an Attempt when it was completed or cancelled, all
// stored to the microsecond, zero when not recorded, and none changes once
// recorded; only what started or ended records that it did. The entries of a
// declaration have the time that the Save gives.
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
	t.Run("SaveStoresWhenAnActivationStarted", func(t *testing.T) {
		repositories := binding.Open(t)
		item := queuedActivation(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts[0].Activations[0].State, item.Attempts[0].Activations[0].Started = repository.ActivationActive, stateTimesEpoch
		item = saved(t, repositories, item)
		if got, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || !got.Attempts[0].Activations[0].Started.Equal(stateTimesEpoch) {
			t.Errorf("stored activation = %+v (%v), want it started at %s", got.Attempts[0].Activations[0], err, stateTimesEpoch)
		}
	})
	t.Run("SaveStoresWhenAnAttemptEnded", func(t *testing.T) {
		for _, state := range []repository.AttemptState{repository.AttemptCompleted, repository.AttemptCancelled} {
			repositories := binding.Open(t)
			item := attemptEndedAt(repositories, t, create(t, repositories, "work-item-1"), state, stateTimesEpoch)
			if got, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || !got.Attempts[0].Ended.Equal(stateTimesEpoch) {
				t.Errorf("stored %s Attempt = %+v (%v), want it ended at %s", state, got.Attempts[0], err, stateTimesEpoch)
			}
		}
	})
	t.Run("SaveGivesTheEntriesOfADeclarationItsTime", func(t *testing.T) {
		repositories := binding.Open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		declare(&item.Attempts[0].Activations[0])
		item.Attempts[0].Activations[0].OutcomeOutput = "The plan."
		if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Save() of a declaration without its time = %v, want ErrInvalid", err)
		}
		if stored := saved(t, repositories, item); !stored.DeclaredAt.IsZero() {
			t.Errorf("Save() returned the time %s of the declaration, want none", stored.DeclaredAt)
		}
		entries, err := repositories.Conversation.List(t.Context(), item.ID)
		if err != nil || len(entries) != 2 || !entries[0].At.Equal(stateTimesEpoch) || !entries[1].At.Equal(stateTimesEpoch) {
			t.Errorf("List() = (%+v, %v), want the outcome and the output at %s", entries, err, stateTimesEpoch)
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
		{"AStartRecordedLater", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Started = stateTimesEpoch
		}},
		{"AStartRecordedAfterTheEnd", endedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Started = stateTimesEpoch
		}},
		{"AStartOfAQueuedActivation", queuedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Started = stateTimesEpoch
		}},
		{"AStartOfADroppedActivation", queuedActivation, func(item *repository.WorkItem) {
			activation := &item.Attempts[0].Activations[0]
			activation.State, activation.Dropped, activation.Started = repository.ActivationEnded, repository.DropSuperseded, stateTimesEpoch
		}},
		{"AnEndOfAnActiveAttempt", endedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Ended = stateTimesEpoch
		}},
		{"AnEndOfAnAttemptRecordedLater", completedAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Ended = stateTimesEpoch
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

// queuedActivation stores Attempt 1, active, whose activation is queued.
func queuedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	t.Helper()
	item = withAttempt(repositories, t, item, repository.AttemptActive)
	item.Attempts[0].Activations[0].State = repository.ActivationPending
	return saved(t, repositories, item)
}

// attemptEndedAt stores Attempt 1, which ended at ended in state.
func attemptEndedAt(repositories repository.Repositories, t *testing.T, item repository.WorkItem, state repository.AttemptState, ended time.Time) repository.WorkItem {
	t.Helper()
	item = endedActivation(repositories, t, item)
	item.Attempts[0].State, item.Attempts[0].Ended = state, ended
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
