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
		WorkItem: coordinator.referenceOf(item), ChangeProposal: item.ChangeProposal, Stage: claimed.Stage,
		Head: checks.Head, Started: checks.Started, Deadline: checks.Deadline, State: checks.State, Now: coordinator.config.Now,
		StaysOpen: item.Reopening() || item.Mirror.LeftApart,
	}
	var evaluation integration.Evaluation
	request.Unread = integration.UnreadChecks
	failure := coordinator.tryClaimed(ctx, "the checks poll of "+claimed.ID, checks.ClaimedUntil, func(ctx context.Context) error {
		restored, err := coordinator.restore(ctx, attempt.Definition)
		if err != nil {
			request.Unread = integration.UnreadDefinitionSnapshot
			return fmt.Errorf("read the Definition snapshot of the Attempt: %w", err)
		}
		approved, err := coordinator.approvedFor(ctx, item, restored, claimed.Stage)
		if err != nil {
			request.Unread = integration.UnreadDefinitionSnapshot
			return err
		}
		publication, err := coordinator.publicationFor(ctx, item, restored, claimed.Stage)
		if err != nil {
			request.Unread = integration.UnreadPublication
			return err
		}
		request.Unread, request.Definition, request.Approved, request.Publication = 0, restored, approved, publication
		evaluation = coordinator.config.Provider.Evaluate(ctx, request)
		return evaluation.Failure
	})
	// The record comes before the state that says that the comment is posted,
	// so a poll after a failure in between records it.
	if err := coordinator.recordPosted(ctx, workItem, evaluation.MessageKey, evaluation.Message, 0); err != nil {
		return true, err
	}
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
			approved, err := coordinator.approvedFor(ctx, item, restored, activation.Stage)
			if err != nil {
				return err
			}
			// The poll read nothing, so the provider reads nothing either,
			// and the plan a Stage publishes is not needed.
			request.Definition, request.Approved = restored, approved
			evaluation = coordinator.config.Provider.Evaluate(ctx, request)
		}
		stage, _ := restored.Stage(activation.Stage)
		checks := activation.Checks
		checks.Head, checks.Started, checks.State = evaluation.Head, evaluation.Started, slices.Clone(evaluation.State)
		checks.ClaimedUntil = time.Time{}
		// The overview tells the verdict on the Change Proposal that the poll
		// read, also one for which the Stage defines no outcome (UI-Q23). An
		// evaluation of another head, such as the default branch's, is none.
		if !checks.ProviderHead && slices.Contains(repository.ChecksOutcomes, evaluation.Verdict) {
			item.LastChecks = repository.LastChecks{Outcome: evaluation.Verdict, ChangeProposal: slices.Clone(request.ChangeProposal)}
		}
		// The poll's own read of the Change Proposal is the live head
		// against which an outcome that dequeues checks a queued request's
		// revision (Q15, V5 r1 D1, V5 r2 E3): whenever that read succeeded,
		// also when other evidence was unavailable; a poll whose read of the
		// Change Proposal failed checks none (V5 r3 N1).
		head := ""
		if evaluation.HeadRead {
			head = checks.Head
		}
		// A Stage that evaluates no Change Proposal head, such as a
		// github_checks Stage on the default branch, read none, so an
		// outcome of it that dequeues, one that neither ends the Attempt nor
		// hands off, checks a queued request's revision against the live
		// head that the coordinator reads, as an agent outcome does; a read
		// that fails checks none, as a poll that could not read the Pull
		// Request does (Q15, M7-Q66). It is read again on every save retry,
		// as for an agent outcome, since the change that made the save stale
		// may be a push that queued a request at the new head.
		if outcome, defined := stageOutcome(stage, evaluation.Outcome); defined && evaluation.Handoff == nil && !outcome.EndsAttempt && !stage.OutcomesVerifyHead() {
			read, err := coordinator.queueHead(ctx, coordinator.readsWhenNeeded(ctx, item), item, false)
			if err != nil {
				coordinator.config.Logger.WarnContext(ctx, "the coordinator could not read the Change Proposal head for the queue after an evaluated outcome",
					"work_item", workItem, "activation", claimed.ID, "stage", activation.Stage, "error", err)
			}
			head = read
		}
		engine := &engine{item: &item, attempt: attempt.Number - 1, definition: restored, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now(), head: head, polled: true}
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
			// The outcome of a Stage that evaluates no Change Proposal, such
			// as a github_checks Stage on the default branch, verifies no
			// Change Proposal head, so its events carry none; its summary
			// names the head it evaluated (M7-Q66).
			verified := ""
			if stage.OutcomesVerifyHead() {
				verified = checks.Head
			}
			activation.Outcome, activation.OutcomeHead, item.DeclaredAt = outcome.Name, verified, engine.now
			activation.OutcomeSummary, activation.RedactedOutcomeSummary = evaluation.Summary, coordinator.redactedCopy(evaluation.Summary)
			activation.OutcomeOperation = checksOperation(activation.ID)
			if stage.Closes(outcome.Name) {
				recordChangeProposalEnd(&item, integration.ChangeProposalMerged)
			}
			// The own plan revision that a Stage published becomes the Work
			// Item's current plan (M7-Q68).
			if stage.Publishes() == definition.DocumentPlan {
				activation.PublishedRevision = evaluation.Published
			}
			engine.end(index, &definition.Declaration{Outcome: outcome.Name, Head: verified, EndsAttempt: outcome.EndsAttempt}, handoffEnding{})
		}
		// After an outcome that merged the Change Proposal, the Work Item is
		// closed once the outcome's actions ran (closing).
		ends := (evaluation.SubjectClosed || evaluation.Merged) && !closing(item)
		if ends {
			reason := reasonCancelled
			if evaluation.Merged {
				reason = reasonMerged
			}
			if _, err := coordinator.close(ctx, &item, engine.now, false, reason); err != nil {
				return err
			}
			if evaluation.Merged {
				coordinator.requestStateWrite(&item)
			}
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the checks poll of activation %s: %w", claimed.ID, err)
		}
		if ends {
			coordinator.config.Logger.InfoContext(ctx, "an Issue was closed or a Change Proposal merged; its Work Item ended after the poll of its evaluated Stage",
				"work_item", workItem, "attempt", attempt.Number, "activation", claimed.ID, "stage", activation.Stage, "state", string(item.Attempts[attempt.Number-1].State))
		}
		if evaluation.WaitingDiagnostic != "" {
			coordinator.config.Logger.WarnContext(ctx, "CI evidence mapping prevents evaluation; waiting for fresh verification",
				"work_item", workItem, "activation", activation.ID, "stage", activation.Stage,
				"head", evaluation.Head, "waiting_reason", evaluation.WaitingDiagnostic)
		}
		switch {
		case evaluation.Verdict != "":
			coordinator.logDecided(ctx, workItem, attempt.Number, *activation, evaluation)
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

// logDecided logs the outcome that the provider decided for an evaluated
// activation, and what the decision left undone (Evaluation.Warning).
func (coordinator *Coordinator) logDecided(ctx context.Context, workItem string, attempt int, activation repository.Activation, evaluation integration.Evaluation) {
	coordinator.config.Logger.InfoContext(ctx, "the coordinator decided the checks of a Work Item",
		"work_item", workItem, "attempt", attempt, "activation", activation.ID, "stage", activation.Stage,
		"verdict", evaluation.Verdict, "head", activation.Checks.Head, "failing_checks", evaluation.Failing)
	if evaluation.Warning != "" {
		coordinator.config.Logger.WarnContext(ctx, "the coordinator decided an evaluated Stage but left something undone",
			"work_item", workItem, "attempt", attempt, "activation", activation.ID, "stage", activation.Stage, "warning", evaluation.Warning)
	}
}

// approvedFor is the approved head (approvedHead) for an evaluation of the
// Stage of the snapshot, "" for a Stage that does not use it
// (definition.Stage.UsesApprovedHead), such as github_checks, whose polls so
// never read earlier Attempts' snapshots.
func (coordinator *Coordinator) approvedFor(ctx context.Context, item repository.WorkItem, snapshot definition.Definition, stage string) (string, error) {
	if evaluated, found := snapshot.Stage(stage); !found || !evaluated.UsesApprovedHead() {
		return "", nil
	}
	return coordinator.approvedHead(ctx, item)
}

// approvedHead is the Change Proposal head that the Work Item's latest
// review_approved declaration verified, in any of its Attempts, by the
// outcome kinds of each Attempt's Definition snapshot (M7-Q26), or "" when
// it has none, or when a later review declaration of another kind, such as
// review_changes_requested, superseded it. So a github_merge Stage that a
// resume or a human trigger starts in a new Attempt merges the head that
// was approved before.
func (coordinator *Coordinator) approvedHead(ctx context.Context, item repository.WorkItem) (string, error) {
	for attempt := len(item.Attempts) - 1; attempt >= 0; attempt-- {
		activations := item.Attempts[attempt].Activations
		var snapshot *definition.Definition
		for index := len(activations) - 1; index >= 0; index-- {
			activation := activations[index]
			if activation.State != repository.ActivationEnded || activation.Outcome == "" {
				continue
			}
			if snapshot == nil {
				restored, err := coordinator.restore(ctx, item.Attempts[attempt].Definition)
				if err != nil {
					return "", fmt.Errorf("read the Definition snapshot of Attempt %d: %w", item.Attempts[attempt].Number, err)
				}
				snapshot = &restored
			}
			stage, found := snapshot.Stage(activation.Stage)
			if !found {
				continue
			}
			outcome, defined := stageOutcome(stage, activation.Outcome)
			switch {
			case !defined:
			case outcome.Kind == definition.OutcomeKindReviewApproved:
				return activation.OutcomeHead, nil
			case outcome.Kind == definition.OutcomeKindReviewChangesRequested:
				return "", nil
			}
		}
	}
	return "", nil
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
