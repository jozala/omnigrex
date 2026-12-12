package repositorytest

// Phase-two slice F2e-3a, the orchestrator's condition on decision 1: the
// provider's rules for its opaque state, such as that GitHub's required
// checks freeze once and keep their App, are the provider's, but they rely
// on the store writing the state only through the conditional update the
// core uses. Every Save, the claim of a checks poll and the record of a
// freeze or a grant's evidence state included, is a compare-and-set on the
// Work Item's revision, so a writer that read an earlier revision can never
// overwrite or remove what another writer recorded: its Save is ErrStale
// and the stored state stays the other writer's, byte for byte. Of
// concurrent writers from one revision exactly one wins.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// freeze is a provider's state of a freeze by writer.
func freeze(writer int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"required_frozen":true,"required":[{"context":"ci","source":"classic","app_id":%d}]}`, writer+1))
}

func runChecksStateWrites(t *testing.T, open Open) {
	t.Run("AStaleSaveNeverOverwritesTheProvidersState", func(t *testing.T) {
		repositories := open(t)
		loaded := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		first := loaded.Clone()
		setChecksState(&first, freeze(0))
		saved(t, repositories, first)
		second := loaded.Clone()
		setChecksState(&second, freeze(1))
		wantStaleKeeps(t, repositories, second, func(got repository.WorkItem) bool { return checksStateIs(got, freeze(0)) }, "the first freeze")
	})
	t.Run("AStaleSaveNeverRemovesTheProvidersState", func(t *testing.T) {
		repositories := open(t)
		loaded := recordedActivation(repositories, t, create(t, repositories, "work-item-1"))
		// A drain claims the poll, which records nothing of the provider's.
		claimed := loaded.Clone()
		claimed.Attempts[0].Activations[1].Checks.ClaimedUntil = claimed.Attempts[0].Activations[1].Checks.Started.Add(time.Minute)
		saved(t, repositories, claimed)
		second := loaded.Clone()
		setChecksState(&second, nil)
		wantStaleKeeps(t, repositories, second, func(got repository.WorkItem) bool { return checksStateIs(got, recordedState) }, "the recorded state")
	})
	t.Run("ConcurrentFreezesFromOneRevisionHaveOneWinner", func(t *testing.T) {
		repositories := open(t)
		loaded := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		wantOneWinner(t, repositories, loaded, func(item *repository.WorkItem, writer int) { setChecksState(item, freeze(writer)) },
			func(got repository.WorkItem, writer int) bool { return checksStateIs(got, freeze(writer)) })
	})
}

func runEvidenceStateWrites(t *testing.T, open Open) {
	t.Run("AStaleSaveNeverOverwritesTheEvidenceState", func(t *testing.T) {
		repositories := open(t)
		loaded := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		first := loaded.Clone()
		setEvidenceState(&first, evidenceState)
		saved(t, repositories, first)
		second := loaded.Clone()
		setEvidenceState(&second, json.RawMessage(`{"review":8,"proposal":9002}`))
		wantStaleKeeps(t, repositories, second, func(got repository.WorkItem) bool { return evidenceStateIs(got, evidenceState) }, "the first evidence state")
	})
	t.Run("ConcurrentEvidenceStatesFromOneRevisionHaveOneWinner", func(t *testing.T) {
		repositories := open(t)
		loaded := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		state := func(writer int) json.RawMessage {
			return json.RawMessage(fmt.Sprintf(`{"review":%d,"proposal":9001}`, writer+1))
		}
		wantOneWinner(t, repositories, loaded, func(item *repository.WorkItem, writer int) { setEvidenceState(item, state(writer)) },
			func(got repository.WorkItem, writer int) bool { return evidenceStateIs(got, state(writer)) })
	})
}

// wantStaleKeeps requires that a Save of stale, read at an earlier
// revision, is ErrStale, and that the stored Work Item still holds what
// keeps reports.
func wantStaleKeeps(t *testing.T, repositories repository.Repositories, stale repository.WorkItem, keeps func(repository.WorkItem) bool, what string) {
	t.Helper()
	if _, err := repositories.WorkItems.Save(t.Context(), stale); !errors.Is(err, repository.ErrStale) {
		t.Fatalf("Save() from a stale revision error = %v, want ErrStale", err)
	}
	got, err := repositories.WorkItems.Get(t.Context(), stale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != stale.Revision+1 || !keeps(got) {
		t.Errorf("Get() after a stale Save() = revision %d, %+v; want revision %d with %s kept byte for byte", got.Revision, got.Attempts, stale.Revision+1, what)
	}
}

// wantOneWinner saves, concurrently from loaded's revision, one change by
// each of several writers, and requires that exactly one Save succeeds,
// every other is ErrStale, and the stored state is the winner's.
func wantOneWinner(t *testing.T, repositories repository.Repositories, loaded repository.WorkItem, write func(*repository.WorkItem, int), wrote func(repository.WorkItem, int) bool) {
	t.Helper()
	const writers = 8
	var wait sync.WaitGroup
	results := make([]error, writers)
	for writer := range writers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			item := loaded.Clone()
			write(&item, writer)
			_, results[writer] = repositories.WorkItems.Save(context.Background(), item)
		}()
	}
	wait.Wait()
	winner := -1
	for writer, err := range results {
		switch {
		case err == nil && winner < 0:
			winner = writer
		case err == nil:
			t.Errorf("writers %d and %d both saved from revision %d, want exactly one", winner, writer, loaded.Revision)
		case !errors.Is(err, repository.ErrStale):
			t.Errorf("concurrent Save() of writer %d error = %v, want nil or ErrStale", writer, err)
		}
	}
	if winner < 0 {
		t.Fatalf("no concurrent Save() from revision %d succeeded, want exactly one", loaded.Revision)
	}
	got, err := repositories.WorkItems.Get(t.Context(), loaded.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != loaded.Revision+1 || !wrote(got, winner) {
		t.Errorf("Get() after concurrent Saves = revision %d, %+v; want revision %d with writer %d's state byte for byte", got.Revision, got.Attempts, loaded.Revision+1, winner)
	}
}
