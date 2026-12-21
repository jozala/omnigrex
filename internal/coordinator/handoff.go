package coordinator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// handoffEnding is the classified cause of a Turn that ended without an
// agent-declared outcome, which moves its Attempt to Human Handoff (Q12),
// with a human-readable detail.
type handoffEnding struct {
	cause  repository.HandoffCause
	detail string
}

// classifyEnding classifies why a Turn whose technical result is technical
// ended without a declaration. A recovery that could not reconcile the
// Turn's mutations is MUTATIONS_UNRECONCILED; any other recovery (the
// worker died, hung, lost its lease, or was killed out of memory), a launch
// prerequisite conflict, a prompt error, or a missing prompt response is
// TURN_FAILED, the cause a deployment-owned infrastructure retry limit may
// precede (V7); a Turn its step budget stopped is STEP_BUDGET_EXHAUSTED and
// never retried; a prompt that ended in failure or at an output limit is
// PROMPT_FAILED; and a Turn that completed without an accepted declaration
// is NO_OUTCOME.
func classifyEnding(technical turnexecution.TechnicalResult) handoffEnding {
	recovery, response := technical.Recovery, technical.PromptResponse
	switch {
	case recovery != nil && recovery.MutationReconciliationExhausted:
		return handoffEnding{repository.HandoffMutationsUnreconciled,
			"Recovery stopped the Turn and could not reconcile its mutations: " + recovery.MutationReconciliationDiagnostic}
	case recovery != nil && recovery.RuntimeOOM:
		return handoffEnding{repository.HandoffTurnFailed, "Recovery stopped the Turn after an out-of-memory kill."}
	case recovery != nil:
		// The Turn did not end on its own: recovery stopped it and
		// established the outcome of every mutation, none of which recorded
		// a declaration.
		return handoffEnding{repository.HandoffTurnFailed, "Recovery stopped the Turn and reconciled its mutations; none declared an outcome."}
	case technical.PrerequisiteConflict:
		return handoffEnding{repository.HandoffTurnFailed, "A launch prerequisite of the Turn conflicted with existing external state."}
	case technical.PromptError != "":
		return handoffEnding{repository.HandoffTurnFailed, fmt.Sprintf("The Turn failed (%s): %s", technical.PromptError, technical.PromptDiagnostic)}
	case response == nil:
		return handoffEnding{repository.HandoffTurnFailed, "The Turn ended without a prompt response."}
	case stepBudgetStopped(response):
		return handoffEnding{repository.HandoffStepBudgetExhausted,
			fmt.Sprintf("The step budget of %s steps stopped the Turn before it declared an outcome.", response.StepBudget.Limit)}
	case response.Status != agent.Completed || response.LimitReached:
		return handoffEnding{repository.HandoffPromptFailed, fmt.Sprintf("The prompt ended %s (%s) without an outcome declaration.", response.Status, response.FailureClass)}
	}
	return handoffEnding{repository.HandoffNoOutcome, "The Turn completed without an accepted outcome declaration."}
}

// stepBudgetStopped reports whether a completed prompt's complete step
// budget observation shows that the budget stopped it (decision 0045).
func stepBudgetStopped(response *agent.Outcome) bool {
	budget := response.StepBudget
	return response.Admitted && response.Status == agent.Completed && !response.LimitReached &&
		budget != nil && budget.Valid() && budget.Complete && budget.Stopped
}

// effectFailure is the Human Handoff of an effect that FAILED in an active
// Attempt (Q14) with failure: CHANGE_PROPOSAL_CHANGED, which names no
// effect, for a Turn submission whose Change Proposal was closed or merged,
// as a CI gate hands off on one (V4), and EFFECT_FAILED otherwise, whose
// detail, for a Turn submission without a required input, is what the
// input lacks and what supplies it.
func effectFailure(effect repository.Effect, failure error) repository.Handoff {
	var changed changedProposalError
	if errors.As(failure, &changed) {
		return repository.Handoff{
			Cause: repository.HandoffChangeProposalChanged, Activation: effect.Activation,
			Detail: changed.detail + " No Turn works on it.",
		}
	}
	var missing missingInputError
	if errors.As(failure, &missing) {
		return repository.Handoff{Cause: repository.HandoffEffectFailed, Activation: effect.Activation, Effect: effect.ID, Detail: missing.detail}
	}
	return repository.Handoff{
		Cause: repository.HandoffEffectFailed, Activation: effect.Activation, Effect: effect.ID,
		Detail: fmt.Sprintf("The %s effect %s failed after %d tries: %s", effect.Kind, effect.ID, effect.Tries, effect.LastError),
	}
}

// requestProjection counts a change of the Work Item's projected state, so
// that the projection job projects it with fresh retries (Q19).
func requestProjection(item *repository.WorkItem) {
	projection := &item.Projection
	projection.Requested++
	projection.Tries, projection.Failed, projection.LastError = 0, false, ""
	projection.NotBefore = time.Time{}
}

// bounded returns text cut to at most limit characters.
func bounded(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-3]) + "..."
	}
	return text
}

// logChange reports what the change from before to after did that its
// state records durably: the activations its events' refusals refused, the
// queued activations it dropped, the Attempts it started after the first,
// and the Attempts it moved to Human Handoff, which it also counts, with
// the Handoff's redacted detail (LL3). Its callers call it once the write
// of after succeeded, and only then.
func (coordinator *Coordinator) logChange(ctx context.Context, before, after repository.WorkItem) {
	for _, event := range after.Events[len(before.Events):] {
		switch {
		case event.Refusal != "":
			coordinator.config.Logger.WarnContext(ctx, "an emitted event activated no Stage",
				"work_item", after.ID, "event", event.ID, "name", event.Name, "refusal", string(event.Refusal), "sender", event.Sender)
		case event.Sender != "" && event.Activation != "":
			coordinator.config.Logger.InfoContext(ctx, "an event from a Started Work Item activated a Stage of its Source Work Item",
				"work_item", after.ID, "event", event.ID, "name", event.Name, "sender", event.Sender, "activation", event.Activation)
		case event.Sender != "":
			coordinator.config.Logger.InfoContext(ctx, "an event from a Started Work Item started nothing: no Stage of its Source Work Item subscribes to it with from: started",
				"work_item", after.ID, "event", event.ID, "name", event.Name, "sender", event.Sender)
		}
	}
	for index, attempt := range after.Attempts {
		if index >= len(before.Attempts) && index > 0 && len(attempt.Activations) != 0 {
			coordinator.config.Logger.InfoContext(ctx, "a Work Item started a new Attempt",
				"work_item", after.ID, "attempt", attempt.Number, "stage", attempt.Activations[0].Stage, "activation", attempt.Activations[0].ID)
		}
		for activationIndex, activation := range attempt.Activations {
			if activation.Dropped == "" || index < len(before.Attempts) && activationIndex < len(before.Attempts[index].Activations) &&
				before.Attempts[index].Activations[activationIndex].Dropped != "" {
				continue
			}
			coordinator.config.Logger.InfoContext(ctx, "a queued activation ended without running",
				"work_item", after.ID, "attempt", attempt.Number, "activation", activation.ID, "stage", activation.Stage, "dropped", string(activation.Dropped))
		}
		if attempt.Handoff == nil || index < len(before.Attempts) && before.Attempts[index].Handoff != nil {
			continue
		}
		handoff := attempt.Handoff
		coordinator.config.Logger.WarnContext(ctx, "a Work Item moved to Human Handoff; no Stage runs until a human resumes it",
			"work_item", after.ID, "attempt", attempt.Number, "cause", string(handoff.Cause), "activation", handoff.Activation,
			"event", handoff.Event, "effect", handoff.Effect, "detail", coordinator.redactedHandoffDetail(attempt))
		coordinator.recordHandoff(ctx, attempt)
	}
}
