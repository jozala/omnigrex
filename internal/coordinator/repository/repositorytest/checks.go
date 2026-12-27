package repositorytest

// Phase-two slice V4: the evaluation state of an activation of a
// github_checks Stage (Q10, Q15), on every binding. The tests are written
// from the plan before the implementation.
//
// A github_checks activation runs no Turn and holds no Participant: while it
// polls the checks of the Change Proposal head, it is the Attempt's one
// active activation, and the Work Item is due for its next read of the
// checks like it is for an effect, so the coordinator's effect worker polls
// it (legacy CI admission polled through a deferred job).
//
// Expected API of package internal/coordinator/repository, beside V3's:
//
//	// ChecksEvaluation is the state of a github_checks activation: the
//	// Change Proposal head it evaluates, when the evaluation of that head
//	// started (the registration grace's anchor, restarted when the head
//	// moves), the activation's absolute deadline (kept when the head moves),
//	// when the next read of the checks is due, and the claim of a poll in
//	// progress.
//	type ChecksEvaluation struct {
//		Head                                       string
//		Started, Deadline, NextPoll, ClaimedUntil  time.Time
//	}
//	// Checks is the evaluation state of a github_checks activation, nil
//	// for an activation of an agent Stage.
//	Activation.Checks *ChecksEvaluation
//	// HandoffChecksTimedOut hands off a github_checks activation whose
//	// deadline passed when its Stage defines no timed_out outcome (Q10, Q12).
//	const HandoffChecksTimedOut HandoffCause = "CHECKS_TIMED_OUT"
//
// Invariants Save enforces (ErrInvalid):
//
//   - An activation with Checks has no Participant, no Turn request, and
//     no Turn grant: it runs no Turn (Q15, Q22).
//   - Checks has a Head, a Started time, and a Deadline, and Started is not
//     after Deadline. Only an evaluation whose provider reads its head
//     (ProviderHead, M7 S10) lacks a Head, until that read; ProviderHead
//     and a Head so read never change.
//   - An activation's kind never changes: Checks is neither added to an
//     activation stored without it nor removed from one stored with it.
//
// DueEffects also returns a Work Item whose active Attempt has an active
// activation whose Checks.NextPoll is due at now and whose ClaimedUntil
// does not hold, ordered with its due effects and projection by the
// earliest due time.

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// RunChecksEvaluation runs the conformance tests of the github_checks
// activation state against binding.
func RunChecksEvaluation(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("SaveStoresTheChecksEvaluation", func(t *testing.T) {
		repositories := open(t)
		item := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := checksEvaluation()
		wantChecks(t, "Get()", got.Attempts[0].Activations[1], &want)
		if participant := got.Attempts[0].Activations[1].Participant; participant != "" {
			t.Errorf("Get() checks activation Participant = %q, want none", participant)
		}
		// The head moved: the evaluation restarts on the new head, with the
		// grace anchored anew and the deadline kept (legacy retarget).
		moved := got.Clone()
		moved.Attempts[0].Activations[1].Checks.Head = "dddddddddddddddddddddddddddddddddddddddd"
		moved.Attempts[0].Activations[1].Checks.Started = effectsEpoch.Add(20 * time.Minute)
		moved.Attempts[0].Activations[1].Checks.NextPoll = effectsEpoch.Add(20 * time.Minute)
		moved.Attempts[0].Activations[1].Checks.ClaimedUntil = effectsEpoch.Add(21 * time.Minute)
		saved(t, repositories, moved)
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChecks(t, "Get() after the head moved", again.Attempts[0].Activations[1], moved.Attempts[0].Activations[1].Checks)
		// The ended activation keeps its evaluation and records its outcome.
		ended := again.Clone()
		ended.Attempts[0].Activations[1].State = repository.ActivationEnded
		ended.Attempts[0].Activations[1].Outcome = "failed"
		ended.Attempts[0].Activations[1].OutcomeHead = "dddddddddddddddddddddddddddddddddddddddd"
		ended.Attempts[0].Activations[1].OutcomeSummary = "Selected ci check #7: failure."
		ended.Attempts[0].Activations[1].OutcomeOperation = "checks-activation-2"
		saved(t, repositories, ended)
		final, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if activation := final.Attempts[0].Activations[1]; activation.State != repository.ActivationEnded || activation.Outcome != "failed" {
			t.Errorf("Get() ended checks activation = %+v, want ENDED with outcome failed", activation)
		}
		wantChecks(t, "Get() after the activation ended", final.Attempts[0].Activations[1], moved.Attempts[0].Activations[1].Checks)
	})
	// M7 S10 (M7-Q66): an evaluation whose provider reads its head, such as
	// a github_checks Stage's on the default branch, stores no head until
	// that read, and keeps the head it read.
	t.Run("SaveStoresAnEvaluationWhoseProviderReadsItsHead", func(t *testing.T) {
		repositories := open(t)
		unread := withChecksActivation(withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive))
		unread.Attempts[0].Activations[1].Checks.Head, unread.Attempts[0].Activations[1].Checks.ProviderHead = "", true
		item := saved(t, repositories, unread)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChecks(t, "Get() before the read", got.Attempts[0].Activations[1], unread.Attempts[0].Activations[1].Checks)
		read := got.Clone()
		read.Attempts[0].Activations[1].Checks.Head = "dddddddddddddddddddddddddddddddddddddddd"
		saved(t, repositories, read)
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChecks(t, "Get() after the read", again.Attempts[0].Activations[1], read.Attempts[0].Activations[1].Checks)
		for name, change := range map[string]func(*repository.ChecksEvaluation){
			"a head moved after the read":    func(checks *repository.ChecksEvaluation) { checks.Head = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee" },
			"a head cleared after the read":  func(checks *repository.ChecksEvaluation) { checks.Head = "" },
			"the provider no longer reading": func(checks *repository.ChecksEvaluation) { checks.ProviderHead = false },
		} {
			changed := again.Clone()
			change(changed.Attempts[0].Activations[1].Checks)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() with %s: error = %v, want ErrInvalid", name, err)
			}
		}
	})
	t.Run("DueEffectsReturnsTheWorkItemsWhoseChecksPollIsDue", func(t *testing.T) {
		repositories := open(t)
		now := effectsEpoch.Add(30 * time.Minute)
		for index, tc := range []struct {
			id     string
			change func(*repository.WorkItem)
		}{
			{"work-item-poll-due-now", func(item *repository.WorkItem) { pollAt(item, now, time.Time{}) }},
			{"work-item-poll-due-1m-ago", func(item *repository.WorkItem) { pollAt(item, now.Add(-time.Minute), now.Add(-time.Minute)) }},
			{"work-item-poll-later", func(item *repository.WorkItem) { pollAt(item, now.Add(time.Second), time.Time{}) }},
			{"work-item-poll-claimed", func(item *repository.WorkItem) { pollAt(item, now.Add(-time.Minute), now.Add(time.Second)) }},
			{"work-item-poll-ended", func(item *repository.WorkItem) {
				pollAt(item, now.Add(-time.Minute), time.Time{})
				activation := &item.Attempts[0].Activations[1]
				activation.State = repository.ActivationEnded
				activation.Outcome, activation.OutcomeHead = "passed", activation.Checks.Head
				activation.OutcomeSummary, activation.OutcomeOperation = "The selected checks passed.", "checks-"+activation.ID
			}},
		} {
			item := checksActivation(repositories, t, createWithIssue(t, repositories, tc.id, index+1))
			tc.change(&item)
			saved(t, repositories, item)
		}
		due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
		if want := []string{"work-item-poll-due-1m-ago", "work-item-poll-due-now"}; err != nil || !slices.Equal(due, want) {
			t.Errorf("DueEffects() = (%q, %v), want the due, unclaimed polls of active activations oldest first: %q", due, err, want)
		}
		if due, err := repositories.WorkItems.DueEffects(t.Context(), now, 1); err != nil || !slices.Equal(due, []string{"work-item-poll-due-1m-ago"}) {
			t.Errorf("DueEffects() with limit 1 = (%q, %v), want the oldest due poll", due, err)
		}
	})
	// UI-Q30, Q50: a Stage that may merge the Change Proposal waits until its
	// Attempt took out what would close the subject by that merge, or gave up.
	t.Run("AChecksPollWaitsForTheAttemptsKeepOpen", func(t *testing.T) {
		repositories := open(t)
		now := effectsEpoch.Add(time.Hour)
		keepOpen := func(state repository.EffectState) repository.Effect {
			kept := effect("", repository.EffectKindKeepOpen, "", state)
			kept.IgnoreFailure = true
			switch state {
			case repository.EffectPending:
				kept.Tries, kept.NotBefore = 1, now.Add(time.Minute)
			default:
				kept.Tries, kept.FinishedAt = 8, now
			}
			return kept
		}
		later := effect("", "github_comment", "Working.", repository.EffectPending)
		later.NotBefore = now.Add(time.Minute)
		for index, tc := range []struct {
			id      string
			effects []repository.Effect
			due     bool
		}{
			{"work-item-keep-open-retried", []repository.Effect{keepOpen(repository.EffectPending)}, false},
			{"work-item-keep-open-behind-another-effect", []repository.Effect{later, keepOpen(repository.EffectPending)}, false},
			{"work-item-keep-open-done", []repository.Effect{keepOpen(repository.EffectDone)}, true},
			{"work-item-keep-open-failed", []repository.Effect{keepOpen(repository.EffectFailed)}, true},
			{"work-item-another-effect", []repository.Effect{later}, true},
		} {
			item := withChecksActivation(withAttempt(repositories, t, createWithIssue(t, repositories, tc.id, index+1), repository.AttemptActive))
			pollAt(&item, now, time.Time{})
			for position, queued := range tc.effects {
				queued.ID = fmt.Sprintf("%s-effect-%d", tc.id, position+1)
				item.Effects = append(item.Effects, queued)
			}
			stored := saved(t, repositories, item)
			if _, due := stored.ChecksDue(now); due != tc.due {
				t.Errorf("ChecksDue() of %s = %t, want %t", tc.id, due, tc.due)
			}
			due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
			if err != nil || slices.Contains(due, tc.id) != tc.due {
				t.Errorf("DueEffects() = (%q, %v), want %s in it: %t", due, err, tc.id, tc.due)
			}
		}
	})
	t.Run("DueEffectsOrdersADueChecksPollWithDueEffects", func(t *testing.T) {
		repositories := open(t)
		now := effectsEpoch.Add(30 * time.Minute)
		polled := checksActivation(repositories, t, createWithIssue(t, repositories, "work-item-poll", 1))
		pollAt(&polled, now.Add(-2*time.Hour), time.Time{})
		saved(t, repositories, polled)
		effected := withAttempt(repositories, t, createWithIssue(t, repositories, "work-item-effect", 2), repository.AttemptActive)
		pending := effect("effect-1", "github_label_add", "work:started", repository.EffectPending)
		pending.NotBefore = now.Add(-time.Hour)
		effected.Effects = []repository.Effect{pending}
		saved(t, repositories, effected)
		both := checksActivation(repositories, t, createWithIssue(t, repositories, "work-item-both", 3))
		pollAt(&both, now.Add(-30*time.Minute), time.Time{})
		pending.NotBefore = now.Add(-3 * time.Hour)
		both.Effects = []repository.Effect{pending}
		saved(t, repositories, both)
		due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
		if want := []string{"work-item-both", "work-item-poll", "work-item-effect"}; err != nil || !slices.Equal(due, want) {
			t.Errorf("DueEffects() = (%q, %v), want the earliest due job of each Work Item first: %q", due, err, want)
		}
	})
	t.Run("AHandedOffAttemptPollsNoChecks", func(t *testing.T) {
		repositories := open(t)
		now := effectsEpoch.Add(30 * time.Minute)
		item := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		pollAt(&item, now.Add(-time.Minute), time.Time{})
		item.Attempts[0].Activations[1].State = repository.ActivationEnded
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffChecksTimedOut, Activation: item.Attempts[0].Activations[1].ID, Detail: "The selected checks did not finish within 1h0m0s."}
		saved(t, repositories, item)
		if due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10); err != nil || len(due) != 0 {
			t.Errorf("DueEffects() = (%q, %v), want no poll of a handed-off Attempt", due, err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil || got.Attempts[0].Handoff == nil || got.Attempts[0].Handoff.Cause != repository.HandoffChecksTimedOut {
			t.Errorf("Get() = (%+v, %v), want the CHECKS_TIMED_OUT handoff", got.Attempts, err)
		}
	})
	// V4 round 1, decision D1: a checks activation whose Change Proposal
	// was closed, merged, retargeted, or whose head branch changed hands
	// its Attempt off with cause CHANGE_PROPOSAL_CHANGED.
	t.Run("SaveStoresAChangeProposalChangedHandoff", func(t *testing.T) {
		repositories := open(t)
		item := checksActivation(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts[0].Activations[1].State = repository.ActivationEnded
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffCause("CHANGE_PROPOSAL_CHANGED"), Activation: item.Attempts[0].Activations[1].ID, Detail: "Pull Request #2 was closed."}
		saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil || got.Attempts[0].Handoff == nil || got.Attempts[0].Handoff.Cause != "CHANGE_PROPOSAL_CHANGED" {
			t.Errorf("Get() = (%+v, %v), want the CHANGE_PROPOSAL_CHANGED handoff", got.Attempts, err)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"ChecksWithAParticipant", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Participant = "participant-developer"
		}},
		{"ChecksWithATurnRequest", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].TurnRequestID = "turn-request-2"
		}},
		{"ChecksWithATurnGrant", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Capabilities = []string{"get_work_item"}
		}},
		{"ChecksWithoutAHead", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Head = ""
		}},
		{"ChecksOfAChangeProposalHeadTurnedToAProviderHead", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.ProviderHead = true
		}},
		{"ChecksWithoutADeadline", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Deadline = time.Time{}
		}},
		{"ChecksWithoutAStart", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Started = time.Time{}
		}},
		{"ChecksStartedAfterTheDeadline", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks.Started = item.Attempts[0].Activations[1].Checks.Deadline.Add(time.Second)
		}},
		{"ChecksRemoved", checksActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].Checks = nil
		}},
		{"ChecksAddedToAnAgentActivation", activeAttempt, func(item *repository.WorkItem) {
			evaluation := checksEvaluation()
			item.Attempts[0].Activations[0].Checks = &evaluation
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
	runChecksRecord(t, binding)
	t.Run("CreateRejectsAChecksActivationWithAParticipant", func(t *testing.T) {
		repositories := open(t)
		item := withChecksActivation(withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive))
		item.Attempts[0].Activations[1].Participant = "participant-developer"
		if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
			t.Fatalf("Save() error = %v, want ErrInvalid", err)
		}
	})
}

// checksEvaluation is the state of a github_checks activation that started
// at effectsEpoch with a deadline of one hour.
func checksEvaluation() repository.ChecksEvaluation {
	return repository.ChecksEvaluation{
		Head: "cccccccccccccccccccccccccccccccccccccccc", Started: effectsEpoch, Deadline: effectsEpoch.Add(time.Hour),
		NextPoll: effectsEpoch.Add(15 * time.Second), ClaimedUntil: effectsEpoch.Add(time.Second),
	}
}

// withChecksActivation ends the development activation of item's Attempt 1
// with its published outcome and adds the active ci activation-2 that
// evaluates the published head, without a Participant or Turn request.
func withChecksActivation(item repository.WorkItem) repository.WorkItem {
	item = item.Clone()
	development := &item.Attempts[0].Activations[0]
	development.State = repository.ActivationEnded
	declare(development)
	evaluation := checksEvaluation()
	item.Attempts[0].Activations = append(item.Attempts[0].Activations, repository.Activation{
		ID: "activation-2", Stage: "ci", Trigger: "proposal.published", State: repository.ActivationActive, Checks: &evaluation,
	})
	return item
}

// checksActivation stores Attempt 1, active, whose development activation
// ended and whose ci activation evaluates the checks.
func checksActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	return saved(t, repositories, withChecksActivation(withAttempt(repositories, t, item, repository.AttemptActive)))
}

// pollAt sets when the checks activation of item polls next and its claim.
func pollAt(item *repository.WorkItem, next, claimedUntil time.Time) {
	checks := *item.Attempts[0].Activations[1].Checks
	checks.NextPoll, checks.ClaimedUntil = next, claimedUntil
	item.Attempts[0].Activations[1].Checks = &checks
}

func wantChecks(t *testing.T, what string, activation repository.Activation, want *repository.ChecksEvaluation) {
	t.Helper()
	got := activation.Checks
	if got == nil {
		t.Fatalf("%s: activation %+v has no checks evaluation, want %+v", what, activation, want)
	}
	if got.Head != want.Head || got.ProviderHead != want.ProviderHead || !got.Started.Equal(want.Started) || !got.Deadline.Equal(want.Deadline) || !got.NextPoll.Equal(want.NextPoll) || !got.ClaimedUntil.Equal(want.ClaimedUntil) {
		t.Errorf("%s: checks evaluation = %+v, want %+v", what, *got, *want)
	}
}
