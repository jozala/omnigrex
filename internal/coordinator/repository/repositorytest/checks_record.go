package repositorytest

// Phase-two slice V4, review fix round 2: what a checks evaluation records
// once for good, on every binding (integrity review round 2 nits), made
// provider-neutral by F2e-3a (approved F2e-3 split, decision 2): what the
// provider records of an evaluation, for GitHub the base and test merge
// commits of the head's last verified mapping and the frozen required
// checks, is the provider's opaque State, and its rules for it, such as
// that frozen required checks never change, are the provider's.
//
//   - The activation's deadline is absolute: once the checks activation is
//     ACTIVE, its Deadline never changes (repository.go, round-2 nit).
//   - The provider's State is stored and read back byte for byte, an empty
//     state apart from none, and changes while the activation is active.
//   - A State is JSON.
//   - An ended activation never changes, its State included (sameChecks).

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// recordedState is a provider's opaque evaluation state, written in a form
// that no JSON normalization keeps: the repository returns it byte for
// byte.
var recordedState = json.RawMessage(`{"base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","test_merge":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",` +
	`"required_frozen":true,"required":[{"context":"ci","source":"classic","app_id":7},` +
	`{"context":"lint","source":"acme/widgets","source_type":"Repository","app_id":15368,"ruleset_id":41},{"context":"e2e","source":"classic"}]}`)

// recordedEvaluation is checksEvaluation with the provider's recordedState.
func recordedEvaluation() repository.ChecksEvaluation {
	evaluation := checksEvaluation()
	evaluation.State = bytes.Clone(recordedState)
	return evaluation
}

// StoreChecksActivation stores the Work Item work-item-1 with Attempt 1,
// active, whose development activation-1 ended and whose ci activation-2
// is ACTIVE with recordedEvaluation, for a binding's own tests of how it
// stores a checks evaluation, and returns it.
func StoreChecksActivation(t *testing.T, repositories repository.Repositories) repository.WorkItem {
	t.Helper()
	item := withChecksActivation(withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive))
	evaluation := recordedEvaluation()
	item.Attempts[0].Activations[1].Checks = &evaluation
	return saved(t, repositories, item)
}

func runChecksRecord(t *testing.T, binding Binding) {
	open := binding.Open
	runChecksStateWrites(t, open)
	t.Run("SaveStoresTheProvidersStateByteForByte", func(t *testing.T) {
		repositories := open(t)
		item := StoreChecksActivation(t, repositories)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := recordedEvaluation()
		wantRecorded(t, "Get()", got.Attempts[0].Activations[1], want)

		// The provider's state moved while the activation is active, such
		// as for a moved base: it is recorded anew.
		moved := got.Clone()
		moved.Attempts[0].Activations[1].Checks.State = json.RawMessage(`{"base_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","required_frozen":true,"required":[]}`)
		saved(t, repositories, moved)
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantRecorded(t, "Get() after the state moved", again.Attempts[0].Activations[1], *moved.Attempts[0].Activations[1].Checks)
	})
	t.Run("SaveKeepsAnEmptyStateApartFromNone", func(t *testing.T) {
		repositories := open(t)
		item := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		if got, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || got.Attempts[0].Activations[1].Checks == nil || got.Attempts[0].Activations[1].Checks.State != nil {
			t.Fatalf("Get() before the provider recorded a state = (%+v, %v), want no state", got.Attempts, err)
		}
		empty := item.Clone()
		empty.Attempts[0].Activations[1].Checks.State = json.RawMessage(`[]`)
		saved(t, repositories, empty)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if checks := got.Attempts[0].Activations[1].Checks; checks == nil || string(checks.State) != `[]` {
			t.Errorf("Get() checks evaluation = %+v, want the empty state [] kept", checks)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		// Round-2 nit: the deadline is absolute once the activation is
		// ACTIVE, earlier or later.
		{"AnActiveChecksDeadlineExtended", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Deadline = item.Attempts[0].Activations[1].Checks.Deadline.Add(time.Minute)
		}},
		{"AnActiveChecksDeadlineShortened", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Deadline = item.Attempts[0].Activations[1].Checks.Deadline.Add(-time.Minute)
		}},
		{"AChecksStateThatIsNotJSON", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.State = json.RawMessage(`{"required":`)
		}},
		{"AnEndedChecksStateChanged", endedChecksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.State = json.RawMessage(`{"base_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
		}},
		{"AnEndedChecksStateRemoved", endedChecksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.State = nil
		}},
		{"AnEndedChecksStateRecordedLater", endedUnrecordedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.State = bytes.Clone(recordedState)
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
			if got.Revision != item.Revision {
				t.Errorf("Get() after a rejected Save() at revision %d, want %d", got.Revision, item.Revision)
			}
		})
	}
}

// recordedActivation stores Attempt 1, active, whose ci activation is
// ACTIVE with recordedEvaluation.
func recordedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withChecksActivation(withAttempt(repositories, t, item, repository.AttemptActive))
	evaluation := recordedEvaluation()
	item.Attempts[0].Activations[1].Checks = &evaluation
	return saved(t, repositories, item)
}

// endedChecksActivation stores Attempt 1, active, whose ci activation with
// recordedEvaluation ended with its outcome failed.
func endedChecksActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	return saved(t, repositories, endChecks(recordedActivation(repositories, t, item)))
}

// endedUnrecordedActivation stores Attempt 1, active, whose ci activation
// ended with its outcome failed before the provider recorded any state.
func endedUnrecordedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	return saved(t, repositories, endChecks(checksActivation(repositories, t, item)))
}

// endChecks ends the ci activation of item's Attempt 1 with its outcome
// failed, as SaveStoresTheChecksEvaluation does, leaving the Attempt active:
// only the ended activation's own invariant then holds it.
func endChecks(item repository.WorkItem) repository.WorkItem {
	item = item.Clone()
	ci := &item.Attempts[0].Activations[1]
	ci.State = repository.ActivationEnded
	ci.Checks.ClaimedUntil = time.Time{}
	ci.Outcome, ci.OutcomeHead = "failed", ci.Checks.Head
	ci.OutcomeSummary = "Selected ci check #7: failure."
	ci.OutcomeOperation = "checks-activation-2"
	return item
}

// wantRecorded requires that activation's checks evaluation is want,
// field by field, the provider's state byte for byte.
func wantRecorded(t *testing.T, what string, activation repository.Activation, want repository.ChecksEvaluation) {
	t.Helper()
	wantChecks(t, what, activation, &want)
	got := activation.Checks
	if got == nil {
		return
	}
	if !bytes.Equal(got.State, want.State) {
		t.Errorf("%s: provider state = %s, want %s byte for byte", what, got.State, want.State)
	}
}
