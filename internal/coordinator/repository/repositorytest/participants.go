package repositorytest

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runParticipantBindings checks the runtime binding and the superseding of
// Participants (slice V11, decision 0082): a Participant records its runtime
// binding once; a superseded Participant stays recorded with its Agent
// Session while a new Participant runs its Agent Profile; and neither change
// is ever undone.
func runParticipantBindings(t *testing.T, binding Binding) {
	bound := strings.Repeat("b", 64)
	changed := strings.Repeat("c", 64)
	t.Run("SaveRecordsAParticipantsRuntimeBindingAndSupersedesIt", func(t *testing.T) {
		repositories := binding.Open(t)
		item := completedAttempt(repositories, t, create(t, repositories, "work-item-1"))
		item.Participants[0].RuntimeBinding = bound
		item = saved(t, repositories, item)
		item.Participants[0].Superseded = true
		item.Participants = append(item.Participants, repository.Participant{
			ID: "participant-developer-2", Profile: "developer", SessionID: "session-developer-2", RuntimeBinding: changed,
		})
		next := attemptOf(2, otherDefinition.Hash, repository.AttemptActive, "2")
		next.Activations[0].Participant = "participant-developer-2"
		item.Attempts = append(item.Attempts, next)
		stored, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() error = %v, want the superseding Participant stored", err)
		}
		want := item
		want.Revision = item.Revision + 1
		wantWorkItem(t, "Save()", stored, want)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after the superseding", got, want)
		if current, found := got.Participant("developer"); !found || current.ID != "participant-developer-2" {
			t.Errorf("current developer Participant = (%+v, %t), want participant-developer-2", current, found)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"ARecordedRuntimeBindingChange", func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
			item = completedAttempt(repositories, t, item)
			item.Participants[0].RuntimeBinding = bound
			return saved(t, repositories, item)
		}, func(item *repository.WorkItem) { item.Participants[0].RuntimeBinding = changed }},
		{"AnInvalidRuntimeBinding", completedAttempt, func(item *repository.WorkItem) { item.Participants[0].RuntimeBinding = "not-a-digest" }},
		{"ASupersedingUndone", func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
			item = completedAttempt(repositories, t, item)
			item.Participants[0].Superseded = true
			return saved(t, repositories, item)
		}, func(item *repository.WorkItem) { item.Participants[0].Superseded = false }},
		{"TwoCurrentParticipantsOfAProfile", completedAttempt, func(item *repository.WorkItem) {
			item.Participants = append(item.Participants, repository.Participant{ID: "participant-developer-2", Profile: "developer", SessionID: "session-developer-2"})
		}},
		{"AnActiveActivationOfASupersededParticipant", activeAttempt, func(item *repository.WorkItem) {
			item.Participants[0].Superseded = true
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			before := cloneWorkItem(item)
			next := cloneWorkItem(item)
			tc.change(&next)
			if _, err := repositories.WorkItems.Save(t.Context(), next); !errors.Is(err, repository.ErrInvalid) {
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
