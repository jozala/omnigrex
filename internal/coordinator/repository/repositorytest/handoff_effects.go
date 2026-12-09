package repositorytest

// Phase-two V3 review fix round 1, T5 (C2), red before the fix: a FAILED
// effect blocks the effect queue only while its Attempt is ACTIVE (Q14).
// Once its Attempt is in Human Handoff, the escalation already happened, so
// the effects after it, the handoff's hooks and any later Attempt's effects,
// are due and end in queue order, while the FAILED effect keeps its record.
// NextEffect, DueEffects, and Save agree on this in every binding.

import (
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// failedAfterHandoff stores Attempt 1 in Human Handoff whose outcome action
// effect-1, queued before the handoff, FAILED after it, followed by the
// handoff's hook effect-2, PENDING.
func failedAfterHandoff(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	t.Helper()
	item = endedActivation(repositories, t, item)
	item.Effects = []repository.Effect{effect("effect-1", "github_label_add", "work:published", repository.EffectPending)}
	item = saved(t, repositories, item)
	item.Attempts[0].State = repository.AttemptHumanHandoff
	item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffNoOutcome, Activation: "activation-1", Detail: "No outcome."}
	item.Effects = append(item.Effects, effect("effect-2", "github_comment", "A human needs to take over.", repository.EffectPending))
	item = saved(t, repositories, item)
	failed := &item.Effects[0]
	failed.State, failed.Tries, failed.FinishedAt, failed.LastError = repository.EffectFailed, 8, effectsEpoch, "the label could not be added"
	return saved(t, repositories, item)
}

func runFailedEffectsAfterHandoff(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("AFailedEffectOfAHandedOffAttemptBlocksNothing", func(t *testing.T) {
		repositories := open(t)
		item := failedAfterHandoff(repositories, t, create(t, repositories, "work-item-1"))
		if index, found := item.NextEffect(); !found || item.Effects[index].ID != "effect-2" {
			t.Fatalf("NextEffect() = %d, %t, want the hook effect-2 after the FAILED effect-1 of the handed-off Attempt", index, found)
		}
		if !item.EffectDue(effectsEpoch.Add(time.Hour)) {
			t.Errorf("EffectDue() = false, want the hook effect-2 due")
		}
		due, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch.Add(time.Hour), 10)
		if err != nil || !slices.Contains(due, item.ID) {
			t.Fatalf("DueEffects() = (%q, %v), want the Work Item due for its hook effect", due, err)
		}
		item.Effects[1].State, item.Effects[1].Tries, item.Effects[1].FinishedAt = repository.EffectDone, 1, effectsEpoch.Add(time.Hour)
		stored, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() of the hook effect DONE after the FAILED effect error = %v", err)
		}
		if failed := stored.Effects[0]; failed.State != repository.EffectFailed || failed.Tries != 8 || failed.LastError == "" {
			t.Errorf("FAILED effect = %+v, want its failure kept", failed)
		}
		if _, found := stored.NextEffect(); found {
			t.Errorf("NextEffect() found an effect after every effect ended")
		}
	})
	t.Run("AFailedEffectOfAHandedOffAttemptBlocksNoLaterAttempt", func(t *testing.T) {
		repositories := open(t)
		item := failedAfterHandoff(repositories, t, create(t, repositories, "work-item-1"))
		item.Effects[1].State, item.Effects[1].Tries, item.Effects[1].FinishedAt = repository.EffectDone, 1, effectsEpoch.Add(time.Hour)
		item.Attempts = append(item.Attempts, attemptOf(2, testDefinition.Hash, repository.AttemptActive, "2"))
		later := effect("effect-3", "submit_turn", "unlimited", repository.EffectPending)
		later.Attempt, later.Activation = 2, "activation-2"
		item.Effects = append(item.Effects, later)
		item = saved(t, repositories, item)
		if index, found := item.NextEffect(); !found || item.Effects[index].ID != "effect-3" {
			t.Fatalf("NextEffect() = %d, %t, want the later Attempt's effect-3", index, found)
		}
		due, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch.Add(2*time.Hour), 10)
		if err != nil || !slices.Contains(due, item.ID) {
			t.Fatalf("DueEffects() = (%q, %v), want the Work Item due for the later Attempt's effect", due, err)
		}
		item.Effects[2].State, item.Effects[2].Tries, item.Effects[2].FinishedAt = repository.EffectDone, 1, effectsEpoch.Add(2*time.Hour)
		if _, err := repositories.WorkItems.Save(t.Context(), item); err != nil {
			t.Fatalf("Save() of the later Attempt's effect DONE error = %v", err)
		}
	})
	t.Run("AFailedEffectOfAnActiveAttemptBlocksItsQueue", func(t *testing.T) {
		repositories := open(t)
		item := withFailedEffect(repositories, t, create(t, repositories, "work-item-1"))
		if index, found := item.NextEffect(); !found || item.Effects[index].State != repository.EffectFailed || item.EffectDue(effectsEpoch.Add(24*time.Hour)) {
			t.Errorf("NextEffect() = %d, %t, want the FAILED effect blocking the active Attempt's queue", index, found)
		}
	})
}
