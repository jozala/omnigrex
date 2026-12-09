package repositorytest

// Phase-two slice V5 review fix round 3, on every binding: the stop lane of
// a Human Handoff (F1, J1, J4) and the labels recorded with an Attempt (J8).
// Written before the fixes.
//
// F1: a stop_turn is not claimable while a submit_turn of its activation
// holds an unexpired claim, since the platform may accept that submission
// after the stop ran; it runs as soon as the claim ends: done, failed, or
// expired. A stop may run before a submission that is only backing off,
// unclaimed, since its retry checks that the activation is still ACTIVE.
// The same rule holds for NextDueEffect and DueEffects.
//
// J1, J4: the stop lane runs ahead of the queue: a stop waits for no queue
// effect, and when a stop and a queue effect are both due, the stop runs
// first. The stop lane keeps its own order: no stop ends before an earlier
// stop ended.

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// stopLaneSubmit and stopLaneStop are the kinds of a Turn's submission and
// of its stop.
const (
	stopLaneSubmit = "submit_turn"
	stopLaneStop   = repository.EffectKindStopTurn
)

// stoppingItem stores Attempt 1, whose activation-1 recorded its tool grant
// and had queued effects ahead of the handoff, and then moves it to Human
// Handoff with activation-1 stopping and its stop queued after effects.
// Each effect's state, tries, retry, and claim are as given.
func stoppingItem(t *testing.T, repositories repository.Repositories, id string, queued []repository.Effect, stops ...repository.Effect) repository.WorkItem {
	t.Helper()
	item := withAttempt(repositories, t, create(t, repositories, id), repository.AttemptActive)
	item.Attempts[0].Activations[0].Capabilities = []string{"get_issue"}
	item.Effects = queued
	item = saved(t, repositories, item)
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	item.Attempts[0].Activations[0].Stopping = true
	item.Attempts[0].State = repository.AttemptHumanHandoff
	item.Attempts[0].Handoff = &repository.Handoff{
		Cause: repository.HandoffLimitExhausted, Activation: "activation-1", Stage: "development", Occurrence: "delivery-1", Interrupted: "activation-1",
		Detail: "Stage development used up its budget.",
	}
	item.Effects = append(item.Effects, stops...)
	return saved(t, repositories, item)
}

// stopOf is the PENDING stop of activation-1's Turn request.
func stopOf(id string) repository.Effect {
	return effect(id, stopLaneStop, "turn-request-1", repository.EffectPending)
}

// wantDue checks NextDueEffect and DueEffects of item at now: the effect
// with the ID want is due, or none when want is "".
func wantDue(t *testing.T, repositories repository.Repositories, item repository.WorkItem, now time.Time, want, why string) {
	t.Helper()
	stored, err := repositories.WorkItems.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	index, found := stored.NextDueEffect(now)
	switch {
	case want == "" && found:
		t.Errorf("NextDueEffect() = %s, want none: %s", stored.Effects[index].ID, why)
	case want != "" && (!found || stored.Effects[index].ID != want):
		t.Errorf("NextDueEffect() = %d, %t, want %s: %s", index, found, want, why)
	}
	due, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if listed := slices.Contains(due, item.ID); listed != (want != "") {
		t.Errorf("DueEffects() = %q, want the Work Item listed %t: %s", due, want != "", why)
	}
}

func runStopLane(t *testing.T, binding Binding) {
	open := binding.Open
	claimed := func() repository.Effect {
		submit := effect("effect-1", stopLaneSubmit, "", repository.EffectPending)
		submit.Tries, submit.ClaimedUntil = 1, effectsEpoch.Add(5*time.Minute)
		return submit
	}
	t.Run("AStopWaitsForTheClaimOfItsActivationsSubmission", func(t *testing.T) {
		repositories := open(t)
		item := stoppingItem(t, repositories, "work-item-1", []repository.Effect{claimed()}, stopOf("effect-2"))
		wantDue(t, repositories, item, effectsEpoch, "",
			"the submission is claimed and in flight, so the platform may still accept it after a stop found nothing to cancel")
		wantDue(t, repositories, item, effectsEpoch.Add(6*time.Minute), "effect-2", "the submission's claim expired")
	})
	for _, end := range []repository.EffectState{repository.EffectDone, repository.EffectFailed} {
		t.Run("AStopRunsOnceItsActivationsSubmissionIs"+string(end), func(t *testing.T) {
			repositories := open(t)
			item := stoppingItem(t, repositories, "work-item-1", []repository.Effect{claimed()}, stopOf("effect-2"))
			item.Effects[0].State, item.Effects[0].ClaimedUntil, item.Effects[0].FinishedAt = end, time.Time{}, effectsEpoch
			item = saved(t, repositories, item)
			wantDue(t, repositories, item, effectsEpoch, "effect-2", "the submission's claim ended "+string(end))
		})
	}
	t.Run("AStopRunsBeforeABackingOffSubmission", func(t *testing.T) {
		repositories := open(t)
		submit := effect("effect-1", stopLaneSubmit, "", repository.EffectPending)
		submit.Tries, submit.NotBefore, submit.LastError = 1, effectsEpoch.Add(30*time.Minute), "the platform is down"
		item := stoppingItem(t, repositories, "work-item-1", []repository.Effect{submit}, stopOf("effect-2"))
		wantDue(t, repositories, item, effectsEpoch, "effect-2", "an unclaimed submission that backs off checks the activation again before it submits")
	})
	t.Run("AStopDoesNotWaitBehindABackingOffQueueEffect", func(t *testing.T) {
		repositories := open(t)
		removal := effect("effect-1", "github_label_remove", "work:polish", repository.EffectPending)
		removal.Tries, removal.NotBefore, removal.LastError = 6, effectsEpoch.Add(32*time.Minute), "502 Bad Gateway"
		stop := stopOf("effect-2")
		stop.Tries, stop.NotBefore, stop.LastError = 1, effectsEpoch.Add(time.Minute), "the platform is down"
		item := stoppingItem(t, repositories, "work-item-1", []repository.Effect{removal}, stop)
		wantDue(t, repositories, item, effectsEpoch.Add(2*time.Minute), "effect-2", "the stop lane waits for no queue effect")
	})
	t.Run("AStopRunsBeforeADueQueueEffect", func(t *testing.T) {
		repositories := open(t)
		comment := effect("effect-1", "github_comment", "A human needs to take over.", repository.EffectPending)
		item := stoppingItem(t, repositories, "work-item-1", []repository.Effect{comment}, stopOf("effect-2"))
		wantDue(t, repositories, item, effectsEpoch, "effect-2", "the stop lane runs ahead of the queue")
	})
	t.Run("SaveRejectsAStopThatEndsBeforeAnEarlierStop", func(t *testing.T) {
		repositories := open(t)
		item := stoppingItem(t, repositories, "work-item-1", nil, stopOf("effect-1"), stopOf("effect-2"))
		item.Effects[1].State, item.Effects[1].Tries, item.Effects[1].FinishedAt = repository.EffectDone, 1, effectsEpoch
		if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Save() of a stop DONE after a PENDING earlier stop error = %v, want ErrInvalid", err)
		}
		item.Effects[0].State, item.Effects[0].Tries, item.Effects[0].FinishedAt = repository.EffectDone, 1, effectsEpoch
		if _, err := repositories.WorkItems.Save(t.Context(), item); err != nil {
			t.Errorf("Save() of both stops DONE in order error = %v", err)
		}
	})
	// J8: an Attempt records the labels its completion and its Human
	// Handoff add, and Save rejects one without them.
	for name, clear := range map[string]func(*repository.Attempt){
		"Completed": func(attempt *repository.Attempt) { attempt.CompletedLabel = "" },
		"Handoff":   func(attempt *repository.Attempt) { attempt.HandoffLabel = "" },
	} {
		t.Run("SaveRejectsAnAttemptWithout"+name+"Label", func(t *testing.T) {
			repositories := open(t)
			item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
			clear(&item.Attempts[0])
			if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() of an Attempt without its %s label error = %v, want ErrInvalid", name, err)
			}
		})
	}
}
