package repositorytest

// Phase-two slice V5 review fix round 4, on every binding: the in-flight
// hold of the stop lane matches the stop's own activation (r4 integrity
// (c)). Written before the fixes; it holds on the current code.

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func runStopLaneR4(t *testing.T, binding Binding) {
	open := binding.Open
	// (c) (pin, V5 r3 F1): only a claimed submission of the stop's own
	// activation holds the stop; the platform cannot accept a Turn of the
	// stopped activation through another activation's submission. Attempt 1
	// ended with activation-1 stopping while a submission of activation-2
	// holds an unexpired claim: the stop of activation-1 is due on
	// NextDueEffect and DueEffects. Pins against holding every stop behind
	// any claimed submission.
	t.Run("AStopDoesNotWaitForAnotherActivationsClaimedSubmission", func(t *testing.T) {
		repositories := open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.Attempts[0].Activations[0].Capabilities = []string{"get_work_item"}
		item.Attempts[0].Activations = append(item.Attempts[0].Activations, activation("activation-2", "turn-request-2", repository.ActivationPending))
		submit := effect("effect-1", stopLaneSubmit, "", repository.EffectPending)
		submit.Activation = "activation-2"
		submit.Tries, submit.ClaimedUntil = 1, effectsEpoch.Add(5*time.Minute)
		item.Effects = []repository.Effect{submit}
		item = saved(t, repositories, item)
		for index := range item.Attempts[0].Activations {
			item.Attempts[0].Activations[index].State = repository.ActivationEnded
		}
		item.Attempts[0].Activations[0].Stopping = true
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{
			Cause: repository.HandoffLimitExhausted, Activation: "activation-1", Stage: "development", Occurrence: "delivery-1", Interrupted: "activation-1",
			Detail: "Stage development used up its budget.",
		}
		item.Effects = append(item.Effects, stopOf("effect-2"))
		item = saved(t, repositories, item)
		wantDue(t, repositories, item, effectsEpoch, "effect-2",
			"the claimed submission is activation-2's, which can never start activation-1's Turn")
	})
}
