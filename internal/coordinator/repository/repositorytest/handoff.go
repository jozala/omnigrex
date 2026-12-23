package repositorytest

// Phase-two slice V3 (plan sections 3.8-3.10; Q11, Q12, Q14): the built-in
// Human Handoff state of an Attempt, on every binding. Written from the plan
// before the implementation. The tests pin this repository API:
//
//	// AttemptHumanHandoff is an Attempt that stopped for a human: no Stage
//	// activates in it any more, and it is final like COMPLETED. V5 resumes
//	// the interrupted activation in a new Attempt (Q12).
//	const AttemptHumanHandoff AttemptState = "HUMAN_HANDOFF"
//
//	type Attempt struct {
//		...
//		// Handoff is why the Attempt moved to Human Handoff: set exactly
//		// when State is HUMAN_HANDOFF, and never changed once recorded.
//		Handoff *Handoff
//	}
//
//	// HandoffCause classifies why an Attempt moved to Human Handoff. The
//	// causes of an activation that ended without an agent-declared outcome
//	// (V1 C5) are kept apart so that V7 can insert the deployment-owned
//	// infrastructure retry limit before the handoff of TURN_FAILED alone.
//	type HandoffCause string
//	const (
//		HandoffLimitExhausted        HandoffCause = "LIMIT_EXHAUSTED"        // a Stage's activation budget (Q11)
//		HandoffEffectFailed          HandoffCause = "EFFECT_FAILED"          // an effect's bounded retries (Q14)
//		HandoffNoOutcome             HandoffCause = "NO_OUTCOME"             // the Turn completed without declaring
//		HandoffStepBudgetExhausted   HandoffCause = "STEP_BUDGET_EXHAUSTED"  // the Turn's step budget, no retry
//		HandoffPromptFailed          HandoffCause = "PROMPT_FAILED"          // the agent's prompt ended in failure
//		HandoffTurnFailed            HandoffCause = "TURN_FAILED"            // the Turn failed in the runtime
//		HandoffMutationsUnreconciled HandoffCause = "MUTATIONS_UNRECONCILED" // recovery could not reconcile mutations
//	)
//
//	// Handoff names the activation whose ending or whose emitted event
//	// caused the handoff; for LIMIT_EXHAUSTED, also the event whose
//	// activation the budget refused; for EFFECT_FAILED, also the FAILED
//	// effect. Detail is a bounded, human-readable explanation.
//	type Handoff struct {
//		Cause                     HandoffCause
//		Activation, Event, Effect string
//		Detail                    string
//	}
//
//	// RefusalBudgetExhausted replaces V2's STAGE_ALREADY_ACTIVATED: the
//	// event's Stage had used its activation budget in the Attempt (Q11).
//	const RefusalBudgetExhausted Refusal = "BUDGET_EXHAUSTED"
//
//	// EffectSkipped is an effect that never ran because its Attempt moved
//	// to Human Handoff after an earlier effect FAILED: the handoff ends the
//	// effects queued after the FAILED one SKIPPED, so the handoff's own
//	// effects, queued after them, may run (Q12, Q14).
//	const EffectSkipped EffectState = "SKIPPED"
//
// A FAILED effect still blocks the queue while its Attempt is ACTIVE; once
// the Attempt is in Human Handoff naming that effect, the effects queued
// after it end SKIPPED and later effects run in order again.

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// handoffCauses are every cause of a Human Handoff.
var handoffCauses = []repository.HandoffCause{
	repository.HandoffLimitExhausted, repository.HandoffEffectFailed, repository.HandoffNoOutcome, repository.HandoffStepBudgetExhausted,
	repository.HandoffPromptFailed, repository.HandoffTurnFailed, repository.HandoffMutationsUnreconciled,
	repository.HandoffMergeRefused, repository.HandoffMergeTimedOut, repository.HandoffPublishRefused, repository.HandoffPublishTimedOut,
}

// handOff moves Attempt 1 of item, whose activation-1 ended, to Human
// Handoff for cause.
func handOff(item *repository.WorkItem, cause repository.HandoffCause) {
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	item.Attempts[0].State = repository.AttemptHumanHandoff
	item.Attempts[0].Handoff = &repository.Handoff{Cause: cause, Activation: "activation-1", Detail: "The Turn ended without declaring an outcome."}
}

// handedOffAttempt stores Attempt 1 in Human Handoff after its activation
// ended without a declaration.
func handedOffAttempt(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	handOff(&item, repository.HandoffNoOutcome)
	return saved(t, repositories, item)
}

func runHandoff(t *testing.T, binding Binding) {
	open := binding.Open
	for _, cause := range handoffCauses {
		t.Run("SaveStoresHumanHandoff"+string(cause), func(t *testing.T) {
			repositories := open(t)
			item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
			handOff(&item, cause)
			stored, err := repositories.WorkItems.Save(t.Context(), item)
			if err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			want := cloneHandoff(item)
			want.Revision = item.Revision + 1
			wantWorkItem(t, "Save()", stored, want)
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get()", got, want)
			if _, active := got.ActiveAttempt(); active {
				t.Error("ActiveAttempt() found an Attempt in Human Handoff")
			}
			// Get returns copies.
			got.Attempts[0].Handoff.Detail = "changed"
			if again, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || again.Attempts[0].Handoff.Detail != item.Attempts[0].Handoff.Detail {
				t.Errorf("Get() after a caller changed its copy = (%+v, %v), want the stored Handoff", again.Attempts[0].Handoff, err)
			}
		})
	}
	t.Run("SaveStoresTheHandoffOfARefusedActivation", func(t *testing.T) {
		repositories := open(t)
		item := endedActivation(repositories, t, create(t, repositories, "work-item-1"))
		item.Events = append(item.Events, event("event-1", "work.again", repository.RefusalBudgetExhausted, ""))
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{
			Cause: repository.HandoffLimitExhausted, Activation: "activation-1", Event: "event-1", Detail: "development reached 1 activation per Attempt.",
		}
		stored, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		if got := stored.Attempts[0].Handoff; got == nil || *got != *item.Attempts[0].Handoff {
			t.Errorf("Save() Handoff = %+v, want %+v", got, item.Attempts[0].Handoff)
		}
		if got := stored.Events[0].Refusal; got != repository.RefusalBudgetExhausted {
			t.Errorf("Save() event refusal = %q, want BUDGET_EXHAUSTED", got)
		}
	})
	t.Run("SaveRunsTheHandoffEffectsAfterAFailedEffect", func(t *testing.T) {
		repositories := open(t)
		item := withFailedEffect(repositories, t, create(t, repositories, "work-item-1"))
		if due, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch.Add(24*time.Hour), 10); err != nil || slices.Contains(due, item.ID) {
			t.Fatalf("DueEffects() = (%q, %v) before the handoff, want the FAILED effect to block the queue", due, err)
		}
		item.Attempts[0].Activations[0].State = repository.ActivationEnded
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{
			Cause: repository.HandoffEffectFailed, Activation: "activation-1", Effect: "effect-2", Detail: "the label could not be added",
		}
		item.Effects[2].State = repository.EffectSkipped
		item.Effects = append(item.Effects, effect("effect-4", "github_comment", "A human needs to take over.", repository.EffectPending))
		item = saved(t, repositories, item)
		due, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch.Add(24*time.Hour), 10)
		if err != nil || !slices.Contains(due, item.ID) {
			t.Fatalf("DueEffects() = (%q, %v) after the handoff, want the handoff effect due", due, err)
		}
		if index, found := item.NextEffect(); !found || item.Effects[index].ID != "effect-4" {
			t.Errorf("NextEffect() = %d, %t, want the handoff effect effect-4", index, found)
		}
		item.Effects[3].State, item.Effects[3].Tries, item.Effects[3].FinishedAt = repository.EffectDone, 1, effectsEpoch
		item = saved(t, repositories, item)
		if _, found := item.NextEffect(); found {
			t.Errorf("NextEffect() found an effect after every effect ended")
		}
	})
	t.Run("SaveSkipsTheTurnSubmissionOfAnEndedActivation", func(t *testing.T) {
		repositories := open(t)
		item := endedActivation(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffLimitExhausted, Activation: "activation-1", Detail: "development reached 1 activation per Attempt."}
		item.Effects = append(item.Effects, effect("submission", repository.EffectKindSubmitTurn, "", repository.EffectPending))
		item = saved(t, repositories, item)
		item.Effects[len(item.Effects)-1].State, item.Effects[len(item.Effects)-1].Tries = repository.EffectSkipped, 1
		item = saved(t, repositories, item)
		if skipped := item.Effects[len(item.Effects)-1]; skipped.State != repository.EffectSkipped || !skipped.FinishedAt.IsZero() {
			t.Errorf("Save() stored the submission as %+v, want it SKIPPED without an end", skipped)
		}
		if _, found := item.NextEffect(); found {
			t.Error("NextEffect() found an effect after every effect ended")
		}
	})
	t.Run("SaveAcceptsANewAttemptAfterAHumanHandoff", func(t *testing.T) {
		repositories := open(t)
		item := handedOffAttempt(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts = append(item.Attempts, attemptOf(2, testDefinition.Hash, repository.AttemptActive, "2"))
		if _, err := repositories.WorkItems.Save(t.Context(), item); err != nil {
			t.Fatalf("Save() of a new Attempt after a Human Handoff error = %v", err)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"HandoffNeedsItsRecord", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffNoOutcome)
			item.Attempts[0].Handoff = nil
		}},
		{"HandoffRecordOnlyInHumanHandoff", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffNoOutcome, Activation: "activation-1"}
		}},
		{"HandoffRecordOfACompletedAttempt", endedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].State = repository.AttemptCompleted
			item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffNoOutcome, Activation: "activation-1"}
		}},
		{"UnknownHandoffCause", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, "BORED")
		}},
		{"HandoffNamesAnActivation", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffNoOutcome)
			item.Attempts[0].Handoff.Activation = ""
		}},
		{"HandoffNamesAnActivationOfItsAttempt", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffNoOutcome)
			item.Attempts[0].Handoff.Activation = "activation-9"
		}},
		{"HandoffNamesAnEventOfItsAttempt", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffLimitExhausted)
			item.Attempts[0].Handoff.Event = "event-9"
		}},
		{"HandoffNamesARefusedEvent", activeAttempt, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-1", "work.again", "", ""))
			handOff(item, repository.HandoffLimitExhausted)
			item.Attempts[0].Handoff.Event = "event-1"
		}},
		{"HandoffNamesAnEffectOfItsAttempt", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffEffectFailed)
			item.Attempts[0].Handoff.Effect = "effect-9"
		}},
		{"HandoffNamesAFailedEffect", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].State = repository.ActivationEnded
			handOff(item, repository.HandoffEffectFailed)
			item.Attempts[0].Handoff.Effect = "effect-1"
		}},
		// Human Handoff is final like COMPLETED (Q12): V5 resumes in a new
		// Attempt, never in the handed-off one.
		{"HandedOffAttemptStaysHandedOff", handedOffAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].State, item.Attempts[0].Handoff = repository.AttemptActive, nil
		}},
		{"HandedOffAttemptNeverCompletes", handedOffAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].State, item.Attempts[0].Handoff = repository.AttemptCompleted, nil
		}},
		{"CompletedAttemptNeverHandsOff", completedAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].State = repository.AttemptHumanHandoff
			item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffNoOutcome, Activation: "activation-1"}
		}},
		{"HandoffRecordIsImmutable", handedOffAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffTurnFailed, Activation: "activation-1", Detail: item.Attempts[0].Handoff.Detail}
		}},
		{"HandoffDetailIsImmutable", handedOffAttempt, func(item *repository.WorkItem) {
			handoff := *item.Attempts[0].Handoff
			handoff.Detail = "Something else."
			item.Attempts[0].Handoff = &handoff
		}},
		{"HandedOffAttemptGetsNoActivation", handedOffAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations = append(item.Attempts[0].Activations, activation("activation-2", "turn-request-2", repository.ActivationEnded))
		}},
		{"HandedOffAttemptHasNoActiveActivation", activeAttempt, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffNoOutcome)
			item.Attempts[0].Activations[0].State = repository.ActivationActive
		}},
		{"HandedOffAttemptHasNoPendingActivation", withEventsAndEffects, func(item *repository.WorkItem) {
			handOff(item, repository.HandoffNoOutcome)
		}},
		{"OnlyTheLatestAttemptIsActiveAfterAHandoff", handedOffAttempt, func(item *repository.WorkItem) {
			item.Attempts = append(item.Attempts, attemptOf(2, testDefinition.Hash, repository.AttemptHumanHandoff, "2"))
		}},
		// SKIPPED ends only the effects queued after the FAILED effect that
		// moved the Attempt to Human Handoff.
		{"SkippedEffectOfAnActiveAttempt", withFailedEffect, func(item *repository.WorkItem) {
			item.Effects[2].State = repository.EffectSkipped
		}},
		// A Turn submission is SKIPPED only in its order, once its activation
		// ended.
		{"SkippedTurnSubmissionOfAnActiveActivation", activeAttempt, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("submission", repository.EffectKindSubmitTurn, "", repository.EffectSkipped))
		}},
		{"SkippedTurnSubmissionBeforeAnEarlierEffect", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State, item.Attempts[0].Activations[1].State = repository.ActivationEnded, repository.ActivationEnded
			handOff(item, repository.HandoffNoOutcome)
			item.Effects = append(item.Effects, effect("submission", repository.EffectKindSubmitTurn, "", repository.EffectSkipped))
		}},
		{"SkippedEffectWithoutAFailedOne", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].State = repository.ActivationEnded
			handOff(item, repository.HandoffNoOutcome)
			item.Effects[1].State = repository.EffectSkipped
		}},
		{"EffectsAfterTheFailedOneRunOnlyAfterTheHandoff", withFailedEffect, func(item *repository.WorkItem) {
			item.Effects[2].State = repository.EffectSkipped
			item.Effects = append(item.Effects, effect("effect-4", "github_comment", "A human needs to take over.", repository.EffectDone))
		}},
		{"SkippedEffectStaysSkipped", handedOffFailedEffect, func(item *repository.WorkItem) {
			item.Effects[2].State = repository.EffectPending
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			before := cloneHandoff(item)
			changed := cloneHandoff(item)
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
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

// handedOffFailedEffect stores withFailedEffect's Work Item in Human
// Handoff for its FAILED effect, the effect after it SKIPPED.
func handedOffFailedEffect(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withFailedEffect(repositories, t, item)
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	item.Attempts[0].State = repository.AttemptHumanHandoff
	item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffEffectFailed, Activation: "activation-1", Effect: "effect-2"}
	item.Effects[2].State = repository.EffectSkipped
	return saved(t, repositories, item)
}

// cloneHandoff is cloneAggregate with its own Handoff records.
func cloneHandoff(item repository.WorkItem) repository.WorkItem {
	clone := cloneAggregate(item)
	for index := range clone.Attempts {
		if handoff := clone.Attempts[index].Handoff; handoff != nil {
			copied := *handoff
			clone.Attempts[index].Handoff = &copied
		}
	}
	return clone
}
