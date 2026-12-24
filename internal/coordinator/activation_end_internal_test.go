package coordinator

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// M7 slice S9 (M7-Q28, decision 0097 amendment of 2026-12-21): every way
// the engine ends an activation records when it ended, at the time of the
// change in UTC to the microsecond, as the store keeps it, so that
// list_work_items formats the same state_since on every target; an
// activation that ended earlier keeps the time it ended.

// endingNow is the time of the change: not in UTC, and finer than the
// microsecond.
var endingNow = time.Date(2026, 12, 21, 10, 0, 0, 123456789, time.FixedZone("CET", 3600))

// endedAtNow is endingNow as an activation records it.
var endedAtNow = time.Date(2026, 12, 21, 9, 0, 0, 123456000, time.UTC)

// endingEngine is an engine at endingNow over a milestone whose running
// dispatch activation has a queued request of the same Stage behind it.
func endingEngine(t *testing.T) (*engine, *repository.WorkItem) {
	t.Helper()
	item := activeItem("source", "milestone", "dispatch")
	changed := newEngine(&item, sourceDefinition(t, "5", false))
	changed.now = endingNow
	stage, _ := changed.definition.Stage("dispatch")
	if _, requested := changed.request(stage, "omnigrex_action:dispatch", "", "", nil, false); !requested {
		t.Fatal("the request was refused")
	}
	return changed, &item
}

// wantEndedAt checks that each activation of positions ended at at.
func wantEndedAt(t *testing.T, item *repository.WorkItem, at time.Time, positions ...int) {
	t.Helper()
	activations := item.Attempts[len(item.Attempts)-1].Activations
	for _, position := range positions {
		activation := activations[position]
		if activation.State != repository.ActivationEnded || !activation.Ended.Equal(at) || activation.Ended.Location() != time.UTC {
			t.Errorf("activation %d = %s ended at %s, want ended at %s in UTC", position, activation.State, activation.Ended, at)
		}
	}
}

func TestEngineRecordsWhenEachActivationEnded(t *testing.T) {
	t.Run("by its outcome", func(t *testing.T) {
		changed, item := endingEngine(t)
		declaration := definition.Declaration{Outcome: "dispatched", Kind: "done"}
		changed.end(0, &declaration, handoffEnding{})
		wantEndedAt(t, item, endedAtNow, 0)
		wantValid(t, *item)
	})
	t.Run("with the requests queued behind an outcome that ends the Attempt", func(t *testing.T) {
		item := activeItem("slice-1", "slice", "implement")
		changed := newEngine(&item, senderDefinition(t))
		changed.now = endingNow
		stage, _ := changed.definition.Stage("implement")
		changed.activate(stage, "omnigrex_action:implement", "")
		declaration := definition.Declaration{Outcome: "implemented", Kind: "done", EndsAttempt: true}
		changed.end(0, &declaration, handoffEnding{})
		wantEndedAt(t, &item, endedAtNow, 0, 1)
	})
	t.Run("superseded by a newer request", func(t *testing.T) {
		changed, item := endingEngine(t)
		stage, _ := changed.definition.Stage("dispatch")
		changed.request(stage, "omnigrex_action:dispatch", "", "", nil, false)
		if dropped := item.Attempts[0].Activations[1].Dropped; dropped != repository.DropSuperseded {
			t.Fatalf("the first request is dropped %q, want SUPERSEDED", dropped)
		}
		wantEndedAt(t, item, endedAtNow, 1)
		wantValid(t, *item)
	})
	t.Run("dropped as stale at dequeue", func(t *testing.T) {
		changed, item := endingEngine(t)
		activations := item.Attempts[0].Activations
		activations[0].State = repository.ActivationEnded
		activations[1].Revision, changed.head = "revision-1", "revision-2"
		changed.startNext()
		if dropped := activations[1].Dropped; dropped != repository.DropStaleRevision {
			t.Fatalf("the queued request is dropped %q, want STALE_REVISION", dropped)
		}
		wantEndedAt(t, item, endedAtNow, 1)
	})
	t.Run("by a Human Handoff", func(t *testing.T) {
		changed, item := endingEngine(t)
		running := item.Attempts[0].Activations[0].ID
		changed.handOff(repository.Handoff{Cause: repository.HandoffBlocked, Activation: running, Interrupted: running, Detail: "Blocked."}, nil)
		wantEndedAt(t, item, endedAtNow, 0, 1)
		wantValid(t, *item)
	})
	t.Run("by the cancellation", func(t *testing.T) {
		changed, item := endingEngine(t)
		changed.cancel(reasonCancelled)
		wantEndedAt(t, item, endedAtNow, 0, 1)
		wantValid(t, *item)
	})
	t.Run("keeping when it ended earlier", func(t *testing.T) {
		changed, item := endingEngine(t)
		earlier := endedAtNow.Add(-time.Hour)
		queued := &item.Attempts[0].Activations[1]
		queued.State, queued.Ended, queued.Dropped = repository.ActivationEnded, earlier, repository.DropSuperseded
		changed.cancel(reasonCancelled)
		wantEndedAt(t, item, earlier, 1)
		wantEndedAt(t, item, endedAtNow, 0)
	})
}

func TestStateSinceIsTheStampedTimeToTheMicrosecondInUTC(t *testing.T) {
	changed, _ := endingEngine(t)
	if got, want := stateSince(changed.stamp()), "2026-12-21T09:00:00.123456Z"; got != want {
		t.Errorf("state_since of a change at %s = %q, want %q, as the store keeps it", endingNow, got, want)
	}
}
