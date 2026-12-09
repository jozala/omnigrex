package repositorytest

// Phase-two slice V4, review fix round 2: what a checks evaluation records
// once for good, on every binding (integrity review round 2 nits).
//
//   - The activation's deadline is absolute: once the checks activation is
//     ACTIVE, its Deadline never changes (repository.go, round-2 nit).
//   - The base and test merge commits of the head's last verified mapping and
//     the frozen required checks are stored and read back whole: every
//     field of every required check, its App and source type included
//     (integrity gap G6), and a frozen empty list stays frozen.
//   - Required checks are held only once frozen, and frozen checks never
//     change nor unfreeze.
//   - An ended activation never changes, its recorded commits and required
//     checks included (sameChecks).

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// recordedRequired are the frozen required checks of recordedEvaluation:
// one of classic branch protection bound to App 7, one of a ruleset bound
// to check runs, and one of any producer.
var recordedRequired = []repository.RequiredCheck{
	{Context: "ci", Source: "classic", AppID: 7},
	{Context: "lint", Source: "acme/widgets", SourceType: "Repository", AppID: 15368, RulesetID: 41},
	{Context: "e2e", Source: "classic"},
}

// recordedEvaluation is checksEvaluation with the head's verified mapping
// and frozen required checks recorded.
func recordedEvaluation() repository.ChecksEvaluation {
	evaluation := checksEvaluation()
	evaluation.BaseSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	evaluation.TestMerge = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	evaluation.RequiredFrozen = true
	evaluation.Required = slices.Clone(recordedRequired)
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
	t.Run("SaveStoresTheRecordedCommitsAndRequiredChecks", func(t *testing.T) {
		repositories := open(t)
		item := StoreChecksActivation(t, repositories)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := recordedEvaluation()
		wantRecorded(t, "Get()", got.Attempts[0].Activations[1], want)

		// The head's base moved: the mapping is recorded anew, the frozen
		// checks are kept.
		moved := got.Clone()
		moved.Attempts[0].Activations[1].Checks.BaseSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		moved.Attempts[0].Activations[1].Checks.TestMerge = "ffffffffffffffffffffffffffffffffffffffff"
		saved(t, repositories, moved)
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantRecorded(t, "Get() after the base moved", again.Attempts[0].Activations[1], *moved.Attempts[0].Activations[1].Checks)
	})
	t.Run("SaveStoresAFrozenEmptyRequiredList", func(t *testing.T) {
		repositories := open(t)
		item := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		frozen := item.Clone()
		frozen.Attempts[0].Activations[1].Checks.RequiredFrozen = true
		frozen.Attempts[0].Activations[1].Checks.Required = []repository.RequiredCheck{}
		saved(t, repositories, frozen)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if checks := got.Attempts[0].Activations[1].Checks; checks == nil || !checks.RequiredFrozen || len(checks.Required) != 0 {
			t.Errorf("Get() checks evaluation = %+v, want none required, frozen", checks)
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
		{"RequiredChecksNotFrozen", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Required = slices.Clone(recordedRequired)
		}},
		{"FrozenRequiredChecksChanged", recordedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Required[0].AppID = 0
		}},
		{"FrozenRequiredChecksDropped", recordedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Required = item.Attempts[0].Activations[1].Checks.Required[:2]
		}},
		{"FrozenRequiredChecksUnfrozen", recordedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.RequiredFrozen = false
			item.Attempts[0].Activations[1].Checks.Required = nil
		}},
		{"AnEndedChecksBaseChanged", endedChecksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.BaseSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		}},
		{"AnEndedChecksTestMergeChanged", endedChecksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.TestMerge = "ffffffffffffffffffffffffffffffffffffffff"
		}},
		{"AnEndedChecksFrozenLater", endedUnfrozenActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.RequiredFrozen = true
			item.Attempts[0].Activations[1].Checks.Required = slices.Clone(recordedRequired)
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

// endedUnfrozenActivation stores Attempt 1, active, whose ci activation
// ended with its outcome failed before it froze any required checks.
func endedUnfrozenActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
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
// field by field, the frozen required checks whole.
func wantRecorded(t *testing.T, what string, activation repository.Activation, want repository.ChecksEvaluation) {
	t.Helper()
	wantChecks(t, what, activation, &want)
	got := activation.Checks
	if got == nil {
		return
	}
	if got.BaseSHA != want.BaseSHA || got.TestMerge != want.TestMerge || got.RequiredFrozen != want.RequiredFrozen || !slices.Equal(got.Required, want.Required) {
		t.Errorf("%s: recorded commits and required checks = %s %s %t %+v, want %s %s %t %+v", what,
			got.BaseSHA, got.TestMerge, got.RequiredFrozen, got.Required, want.BaseSHA, want.TestMerge, want.RequiredFrozen, want.Required)
	}
}
