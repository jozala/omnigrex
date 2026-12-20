package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// checksOperation is the operation that records the outcome the provider
// decided for an evaluated activation, such as a github_checks one.
func checksOperation(activation string) string { return "checks-" + activation }

// runPoll polls the evaluation of the Work Item's active evaluated
// activation, such as a github_checks one, when its poll is due (Q10), and
// reports whether it did. The poll is a durable, leased job of the Work
// Item like an effect: a claim holds it while the provider reads outside
// any repository write (Provider.Evaluate), and only the claim's holder
// records the result. A failed read, the core's own read of the Attempt's
// Definition snapshot included, leaves the evaluation waiting until its
// deadline; a deadline that passes decides it.
func (coordinator *Coordinator) runPoll(ctx context.Context, workItem string) (bool, error) {
	item, claimed, found, err := coordinator.claimPoll(ctx, workItem)
	if err != nil || !found {
		return false, err
	}
	attempt, _ := item.ActiveAttempt()
	checks := claimed.Checks
	request := integration.EvaluationRequest{
		WorkItem: referenceOf(item), ChangeProposal: item.ChangeProposal, Stage: claimed.Stage,
		Head: checks.Head, Started: checks.Started, Deadline: checks.Deadline, State: checks.State, Now: coordinator.config.Now,
	}
	var evaluation integration.Evaluation
	request.Unread = integration.UnreadChecks
	failure := coordinator.tryClaimed(ctx, "the checks poll of "+claimed.ID, checks.ClaimedUntil, func(ctx context.Context) error {
		restored, err := coordinator.restore(ctx, attempt.Definition)
		if err != nil {
			request.Unread = integration.UnreadDefinitionSnapshot
			return fmt.Errorf("read the Definition snapshot of the Attempt: %w", err)
		}
		request.Unread, request.Definition, request.Approved = 0, restored, approvedHead(*attempt, restored)
		evaluation = coordinator.config.Provider.Evaluate(ctx, request)
		return evaluation.Failure
	})
	if failure != nil {
		coordinator.config.Logger.WarnContext(ctx, "a read of the checks of a Work Item failed; the next poll reads them again",
			"work_item", workItem, "activation", claimed.ID, "error", failure.Error())
	}
	return true, coordinator.finishPoll(ctx, workItem, claimed, request, evaluation)
}

// claimPoll claims the due poll of the Work Item's active github_checks
// activation: a lease holds it, so a concurrent drain never polls it at the
// same time.
func (coordinator *Coordinator) claimPoll(ctx context.Context, workItem string) (repository.WorkItem, repository.Activation, bool, error) {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return repository.WorkItem{}, repository.Activation{}, false, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		now := coordinator.config.Now()
		if _, due := item.ChecksDue(now); !due {
			return repository.WorkItem{}, repository.Activation{}, false, nil
		}
		activation, _ := item.ActiveChecks()
		activation.Checks.ClaimedUntil = now.Add(effectLease)
		id := activation.ID
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return repository.WorkItem{}, repository.Activation{}, false, fmt.Errorf("claim the checks poll of activation %s: %w", id, err)
		}
		claimed, found := saved.ActiveChecks()
		if !found || claimed.ID != id {
			return repository.WorkItem{}, repository.Activation{}, false, fmt.Errorf("claim the checks poll of activation %s: the saved Work Item lost it", id)
		}
		return saved, *claimed, true, nil
	}
	return repository.WorkItem{}, repository.Activation{}, false, nil
}

// finishPoll records the provider's evaluation under the poll's claim: the
// evaluation it leaves, and the next poll while the evaluation waits. An
// evaluation that hands the activation off moves the Attempt to Human
// Handoff with its cause (Q12). A decided evaluation ends the activation
// with its outcome, whose actions run and whose events carry the evaluated
// head and a payload with the provider's bounded summary (Q17, Q18). A poll
// that read nothing (EvaluationRequest.Unread) is evaluated now, on the
// Attempt's Definition snapshot, which it reads again. A claim that another
// drain took over after its lease records nothing.
func (coordinator *Coordinator) finishPoll(ctx context.Context, workItem string, claimed repository.Activation, request integration.EvaluationRequest, evaluation integration.Evaluation) error {
	for range staleRetries {
		stored, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		current, found := stored.ActiveChecks()
		if !found || current.ID != claimed.ID || !current.Checks.ClaimedUntil.Equal(claimed.Checks.ClaimedUntil) {
			return nil
		}
		item := stored.Clone()
		attempt, _ := item.ActiveAttempt()
		index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == claimed.ID })
		activation := &attempt.Activations[index]
		restored, err := coordinator.restore(ctx, attempt.Definition)
		if err != nil {
			return err
		}
		if request.Unread != 0 {
			request.Definition, request.Approved = restored, approvedHead(*attempt, restored)
			evaluation = coordinator.config.Provider.Evaluate(ctx, request)
		}
		stage, _ := restored.Stage(activation.Stage)
		checks := activation.Checks
		checks.Head, checks.Started, checks.State = evaluation.Head, evaluation.Started, slices.Clone(evaluation.State)
		checks.ClaimedUntil = time.Time{}
		// The poll's own read of the Change Proposal is the live head
		// against which an outcome that dequeues checks a queued request's
		// revision (Q15, V5 r1 D1, V5 r2 E3): whenever that read succeeded,
		// also when other evidence was unavailable; a poll whose read of the
		// Change Proposal failed checks none (V5 r3 N1).
		head := ""
		if evaluation.HeadRead {
			head = checks.Head
		}
		engine := &engine{item: &item, attempt: attempt.Number - 1, definition: restored, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now(), head: head}
		switch {
		case evaluation.Handoff != nil:
			engine.handOff(repository.Handoff{Cause: evaluation.Handoff.Cause, Activation: activation.ID, Detail: evaluation.Handoff.Detail}, nil)
		case evaluation.Outcome == "":
			checks.NextPoll = evaluation.NextPoll
		default:
			outcome, defined := stageOutcome(stage, evaluation.Outcome)
			if !defined {
				return fmt.Errorf("the provider decided the outcome %s, which the Stage %s does not define", evaluation.Outcome, stage.Name())
			}
			activation.Outcome, activation.OutcomeHead = outcome.Name, checks.Head
			activation.OutcomeSummary, activation.RedactedOutcomeSummary = evaluation.Summary, coordinator.redactedCopy(evaluation.Summary)
			activation.OutcomeOperation = checksOperation(activation.ID)
			engine.end(index, &definition.Declaration{Outcome: outcome.Name, Head: checks.Head, EndsAttempt: outcome.EndsAttempt}, handoffEnding{})
		}
		_, err = coordinator.saveChange(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the checks poll of activation %s: %w", claimed.ID, err)
		}
		switch {
		case evaluation.Verdict != "":
			coordinator.config.Logger.InfoContext(ctx, "the coordinator decided the checks of a Work Item",
				"work_item", workItem, "attempt", attempt.Number, "activation", claimed.ID, "stage", activation.Stage,
				"verdict", evaluation.Verdict, "head", checks.Head, "failing_checks", evaluation.Failing)
		case evaluation.Handoff != nil:
			coordinator.config.Logger.WarnContext(ctx, "the coordinator stopped reading the checks of a Work Item",
				"work_item", workItem, "attempt", attempt.Number, "activation", claimed.ID, "stage", activation.Stage,
				"cause", string(evaluation.Handoff.Cause))
		}
		coordinator.logChange(ctx, stored, item)
		return nil
	}
	return fmt.Errorf("record the checks poll of activation %s: %w", claimed.ID, repository.ErrStale)
}

// approvedHead is the Change Proposal head that the Attempt's latest
// review_approved declaration verified, by the outcome kinds of the
// Attempt's Definition snapshot, or "" when the Attempt has none (M7-Q26).
func approvedHead(attempt repository.Attempt, snapshot definition.Definition) string {
	for index := len(attempt.Activations) - 1; index >= 0; index-- {
		activation := attempt.Activations[index]
		if activation.State != repository.ActivationEnded || activation.Outcome == "" {
			continue
		}
		stage, found := snapshot.Stage(activation.Stage)
		if !found {
			continue
		}
		if outcome, defined := stageOutcome(stage, activation.Outcome); defined && outcome.Kind == definition.OutcomeKindReviewApproved {
			return activation.OutcomeHead
		}
	}
	return ""
}

// stageOutcome returns the Stage's outcome of name, if the Stage defines
// it.
func stageOutcome(stage definition.Stage, name string) (definition.Outcome, bool) {
	index := slices.IndexFunc(stage.Outcomes(), func(outcome definition.Outcome) bool { return outcome.Name == name })
	if index < 0 {
		return definition.Outcome{}, false
	}
	return stage.Outcomes()[index], true
}
