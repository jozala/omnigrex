package repositorytest

// Phase-two slice V3: the projection job of a Work Item (Q19) and the Turn
// grant an activation freezes before its first submission, on every
// binding. RunProjectionAndGrants complements Run, whose suite the V3 tests
// specified before the implementation.

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// RunProjectionAndGrants runs the conformance tests of the projection job
// and of the frozen Turn grant against binding.
func RunProjectionAndGrants(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("SaveStoresTheProjectionJob", func(t *testing.T) {
		repositories := open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		item.Projection = repository.Projection{
			Requested: 3, Projected: 1, Tries: 2, NotBefore: effectsEpoch.Add(time.Minute), ClaimedUntil: effectsEpoch,
			LastError: "the label could not be added",
		}
		stored := saved(t, repositories, item)
		wantProjection(t, "Save()", stored.Projection, item.Projection)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantProjection(t, "Get()", got.Projection, item.Projection)
		got.Projection.Failed, got.Projection.Tries = true, 8
		got = saved(t, repositories, got)
		if again, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || !again.Projection.Failed || again.Projection.Tries != 8 {
			t.Errorf("Get() after the retries were exhausted = (%+v, %v), want them recorded", again.Projection, err)
		}
	})
	t.Run("DueEffectsReturnsTheWorkItemsWhoseProjectionIsDue", func(t *testing.T) {
		repositories := open(t)
		now := effectsEpoch
		for index, tc := range []struct {
			id         string
			projection repository.Projection
		}{
			{"work-item-due-at-once", repository.Projection{Requested: 1}},
			{"work-item-due-1h-ago", repository.Projection{Requested: 2, Projected: 1, NotBefore: now.Add(-time.Hour), ClaimedUntil: now.Add(-time.Hour)}},
			{"work-item-retry-later", repository.Projection{Requested: 1, NotBefore: now.Add(time.Minute)}},
			{"work-item-claimed", repository.Projection{Requested: 1, Tries: 1, ClaimedUntil: now.Add(time.Minute)}},
			{"work-item-projected", repository.Projection{Requested: 2, Projected: 2}},
			{"work-item-exhausted", repository.Projection{Requested: 1, Tries: 8, Failed: true, LastError: "unavailable"}},
		} {
			item := createWithIssue(t, repositories, tc.id, index+1)
			item = withAttempt(repositories, t, item, repository.AttemptActive)
			item.Projection = tc.projection
			saved(t, repositories, item)
		}
		due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
		if want := []string{"work-item-due-at-once", "work-item-due-1h-ago"}; err != nil || !slices.Equal(due, want) {
			t.Errorf("DueEffects() = (%q, %v), want %q", due, err, want)
		}
	})
	t.Run("DueEffectsOrdersADueProjectionWithDueEffects", func(t *testing.T) {
		repositories := open(t)
		now := effectsEpoch
		projected := withAttempt(repositories, t, createWithIssue(t, repositories, "work-item-projection", 1), repository.AttemptActive)
		projected.Projection = repository.Projection{Requested: 1, NotBefore: now.Add(-2 * time.Hour)}
		saved(t, repositories, projected)
		effected := withAttempt(repositories, t, createWithIssue(t, repositories, "work-item-effect", 2), repository.AttemptActive)
		pending := effect("effect-1", "github_label_add", "work:started", repository.EffectPending)
		pending.NotBefore = now.Add(-time.Hour)
		effected.Effects = []repository.Effect{pending}
		effected.Projection = repository.Projection{Requested: 1, NotBefore: now.Add(time.Hour)}
		saved(t, repositories, effected)
		both := withAttempt(repositories, t, createWithIssue(t, repositories, "work-item-both", 3), repository.AttemptActive)
		pending.NotBefore = now.Add(-30 * time.Minute)
		both.Effects = []repository.Effect{pending}
		both.Projection = repository.Projection{Requested: 1, NotBefore: now.Add(-3 * time.Hour)}
		saved(t, repositories, both)
		due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
		if want := []string{"work-item-both", "work-item-projection", "work-item-effect"}; err != nil || !slices.Equal(due, want) {
			t.Errorf("DueEffects() = (%q, %v), want the earliest due job of each Work Item first: %q", due, err, want)
		}
	})
	t.Run("SaveStoresTheTurnGrant", func(t *testing.T) {
		for name, grant := range map[string][]string{"tools": {"get_work_item", "complete_stage"}, "no tools": {}} {
			t.Run(name, func(t *testing.T) {
				repositories := open(t)
				item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
				if got, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || got.Attempts[0].Activations[0].Capabilities != nil {
					t.Fatalf("Get() before the grant = (%+v, %v), want no grant", got.Attempts, err)
				}
				item.Attempts[0].Activations[0].Capabilities = slices.Clone(grant)
				item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"review":4000001}`)
				saved(t, repositories, item)
				got, err := repositories.WorkItems.Get(t.Context(), item.ID)
				if err != nil {
					t.Fatal(err)
				}
				if activation := got.Attempts[0].Activations[0]; activation.Capabilities == nil || !slices.Equal(activation.Capabilities, grant) || string(activation.EvidenceState) != `{"review":4000001}` {
					t.Errorf("Get() activation = %+v, want the grant %q and the provider's evidence state", activation, grant)
				}
			})
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"ProjectedPastRequested", activeAttempt, func(item *repository.WorkItem) {
			item.Projection = repository.Projection{Requested: 1, Projected: 2}
		}},
		{"NegativeProjectionTries", activeAttempt, func(item *repository.WorkItem) {
			item.Projection = repository.Projection{Requested: 1, Tries: -1}
		}},
		{"FewerProjectionRequests", requestedProjection, func(item *repository.WorkItem) {
			item.Projection.Requested--
		}},
		{"FewerProjectedRequests", requestedProjection, func(item *repository.WorkItem) {
			item.Projection.Projected--
		}},
		{"GrantOfAPendingActivation", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Capabilities = []string{"get_work_item"}
		}},
		{"EvidenceStateWithoutAGrant", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"review":1}`)
		}},
		{"EvidenceStateThatIsNotJSON", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Capabilities = []string{"get_work_item"}
			item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`-`)
		}},
		{"ChangedGrant", grantedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Capabilities = []string{"get_work_item", "submit_review"}
		}},
		{"RemovedGrant", grantedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Capabilities = nil
			item.Attempts[0].Activations[0].EvidenceState = nil
		}},
		{"ChangedEvidenceState", grantedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"review":9}`)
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
			wantProjection(t, "Get() after a rejected Save()", got.Projection, item.Projection)
		})
	}
}

// requestedProjection stores Attempt 1, active, with a projection job that
// projected one of its two requests.
func requestedProjection(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withAttempt(repositories, t, item, repository.AttemptActive)
	item.Projection = repository.Projection{Requested: 2, Projected: 1}
	return saved(t, repositories, item)
}

// grantedActivation stores Attempt 1, active, whose activation recorded its
// Turn grant and the provider's evidence state.
func grantedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	item.Attempts[0].Activations[0].Capabilities = []string{"get_work_item"}
	item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"review":7}`)
	return saved(t, repositories, item)
}

// wantProjection compares projection jobs, times as instants.
func wantProjection(t *testing.T, what string, got, want repository.Projection) {
	t.Helper()
	if got.Requested != want.Requested || got.Projected != want.Projected || got.Tries != want.Tries || !got.NotBefore.Equal(want.NotBefore) ||
		!got.ClaimedUntil.Equal(want.ClaimedUntil) || got.LastError != want.LastError || got.Failed != want.Failed {
		t.Errorf("%s: Projection = %+v, want %+v", what, got, want)
	}
}
