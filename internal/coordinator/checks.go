package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/githubchecks"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// stageKindChecks is the Stage kind whose activations the coordinator
// decides from its own read of the Change Proposal's checks (Q10).
const stageKindChecks = "github_checks"

// checksOperation is the operation that records the outcome the coordinator
// decided for a github_checks activation.
func checksOperation(activation string) string { return "checks-" + activation }

// checksRead is one read of the checks of a github_checks activation: the
// Change Proposal head it found, or the activation's head when the head could
// not be read, and the evaluation of that head's checks.
type checksRead struct {
	head       string
	evaluation githubchecks.Evaluation
}

// runPoll polls the checks of the Work Item's active github_checks
// activation when its poll is due (Q10), and reports whether it did. The
// poll is a durable, leased job of the Work Item like an effect: a claim
// holds it while the coordinator reads GitHub outside any repository
// write, and only the claim's holder records the result. A failed read
// leaves the evaluation waiting until its deadline; a deadline that passes
// decides it.
func (coordinator *Coordinator) runPoll(ctx context.Context, workItem string) (bool, error) {
	item, claimed, found, err := coordinator.claimPoll(ctx, workItem)
	if err != nil || !found {
		return false, err
	}
	var read checksRead
	failure := coordinator.tryClaimed(ctx, "the checks poll of "+claimed.ID, claimed.Checks.ClaimedUntil, func(ctx context.Context) error {
		var err error
		read, err = coordinator.readChecks(ctx, item, claimed)
		return err
	})
	if failure != nil {
		coordinator.config.Logger.WarnContext(ctx, "a read of the checks of a Work Item failed; the next poll reads them again",
			"work_item", workItem, "activation", claimed.ID, "error", failure.Error())
		read = unread(claimed.Checks, coordinator.config.Now())
	}
	return true, coordinator.finishPoll(ctx, workItem, claimed, read)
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

// readChecks reads the checks of the Work Item's Change Proposal at its
// current head with the Developer App and evaluates them for the
// activation's Stage: the base branch's required checks for a required
// selection, the verified test merge of the head, and the checks of the
// head and of that test merge. A head that moved since the activation's
// evaluation started restarts the evaluation on the new head, with the
// registration grace anchored now and the deadline kept (Q10). A
// Change Proposal that is no longer the Work Item's, or that cannot be read,
// leaves the evaluation waiting.
func (coordinator *Coordinator) readChecks(ctx context.Context, item repository.WorkItem, activation repository.Activation) (checksRead, error) {
	checks := *activation.Checks
	now := coordinator.config.Now()
	waiting := unread(&checks, now)
	attempt, _ := item.ActiveAttempt()
	restored, err := coordinator.restore(ctx, attempt.Definition)
	if err != nil {
		return checksRead{}, err
	}
	stage, found := restored.Stage(activation.Stage)
	if !found || stage.Kind() != stageKindChecks {
		return checksRead{}, fmt.Errorf("the Definition snapshot of Work Item %s has no github_checks Stage %s", item.ID, activation.Stage)
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return checksRead{}, err
	}
	if len(item.ChangeProposal) == 0 {
		return waiting, nil
	}
	association, err := completestage.DecodePullRequest(item.ChangeProposal)
	if err != nil {
		return checksRead{}, err
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return checksRead{}, err
	}
	repository, github := reference.Repository, coordinator.config.GitHub
	pullRequest, err := coordinator.changeProposal(ctx, credential, repository, association.ID, association.Number)
	if errors.Is(err, errChangeProposalReplaced) {
		return waiting, nil
	}
	if err != nil {
		return checksRead{}, err
	}
	head := pullRequest.Head.SHA
	if head == "" {
		return waiting, nil
	}
	window := githubchecks.Window{Started: checks.Started, Deadline: checks.Deadline}
	if head != checks.Head {
		window.Started = restartedAt(now, checks.Deadline)
	}
	selection := stage.Checks()
	var evidence githubchecks.Evidence
	if selection.Required {
		evidence.Inventory = github.DiscoverRequiredCI(ctx, credential, repository.Owner, repository.Name, pullRequest.Base.Ref)
	}
	evidence.Mapping = github.VerifyCITarget(ctx, credential, repository.Owner, repository.Name, repository.ID, association.ID,
		int(association.Number), head, pullRequest.Head.Ref, pullRequest.Base.Ref)
	evidence.Observations = append(evidence.Observations, github.ObserveCI(ctx, credential, repository.Owner, repository.Name, head, repository.ID))
	if evidence.Mapping.State == "verified" && evidence.Mapping.TestMergeSHA != "" {
		evidence.Observations = append(evidence.Observations,
			github.ObserveCI(ctx, credential, repository.Owner, repository.Name, evidence.Mapping.TestMergeSHA, repository.ID))
	}
	return checksRead{head: head, evaluation: githubchecks.Evaluate(selection, evidence, window, coordinator.config.Now())}, nil
}

// unread is the read of checks whose evidence could not be read at now: it
// waits for the next poll, or times out once the deadline has passed.
func unread(checks *repository.ChecksEvaluation, now time.Time) checksRead {
	read := checksRead{head: checks.Head, evaluation: githubchecks.Evaluation{Verdict: githubchecks.Waiting}}
	if !now.Before(checks.Deadline) {
		read.evaluation.Verdict = githubchecks.TimedOut
	}
	return read
}

// restartedAt is when the evaluation of a moved head starts: now, but never
// after the activation's deadline.
func restartedAt(now, deadline time.Time) time.Time {
	if now.After(deadline) {
		return deadline
	}
	return now
}

// finishPoll records a read of the checks under the poll's claim: the head
// it evaluated, restarted when the head moved, and the next poll while the
// evaluation waits. A decided evaluation ends the activation with its
// outcome, whose actions run and whose events carry the evaluated head and
// a payload with the bounded, sanitized summary of the checks (Q17, Q18). A
// deadline that passes ends it with timed_out, or, when its Stage defines
// none, hands the Attempt off with cause CHECKS_TIMED_OUT (Q12). A claim that
// another drain took over after its lease records nothing.
func (coordinator *Coordinator) finishPoll(ctx context.Context, workItem string, claimed repository.Activation, read checksRead) error {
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
		stage, _ := restored.Stage(activation.Stage)
		now := coordinator.config.Now()
		checks := activation.Checks
		checks.ClaimedUntil = time.Time{}
		if read.head != checks.Head {
			checks.Head, checks.Started = read.head, restartedAt(now, checks.Deadline)
		}
		engine := &engine{item: &item, attempt: attempt.Number - 1, definition: restored, stepBudget: coordinator.config.StepBudget, now: now}
		verdict := read.evaluation.Verdict
		outcome, defined := checksOutcome(stage, verdict)
		switch {
		case verdict == githubchecks.Waiting:
			checks.NextPoll = githubchecks.NextPoll(now, checks.Deadline)
		case !defined:
			engine.handOff(repository.Handoff{
				Cause: repository.HandoffChecksTimedOut, Activation: activation.ID,
				Detail: fmt.Sprintf("The selected checks did not finish within %s.", stage.Deadline()),
			}, nil)
		default:
			activation.Outcome, activation.OutcomeHead = outcome.Name, checks.Head
			activation.OutcomeSummary = bounded(checksSummary(stage, checks.Head, read.evaluation), completestage.MaxSummaryLength)
			activation.OutcomeOperation = checksOperation(activation.ID)
			engine.end(index, &definition.Declaration{Outcome: outcome.Name, Head: checks.Head, EndsAttempt: outcome.EndsAttempt}, handoffEnding{})
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the checks poll of activation %s: %w", claimed.ID, err)
		}
		if verdict != githubchecks.Waiting {
			coordinator.config.Logger.InfoContext(ctx, "the coordinator decided the checks of a Work Item",
				"work_item", workItem, "attempt", attempt.Number, "activation", claimed.ID, "stage", activation.Stage,
				"verdict", string(verdict), "head", checks.Head, "failing_checks", len(read.evaluation.Failing))
		}
		coordinator.logChange(ctx, stored, item)
		return nil
	}
	return fmt.Errorf("record the checks poll of activation %s: %w", claimed.ID, repository.ErrStale)
}

// checksOutcome returns the Stage's outcome of a decided verdict, if the
// Stage defines it: passed and failed always, timed_out optionally.
func checksOutcome(stage definition.Stage, verdict githubchecks.Verdict) (definition.Outcome, bool) {
	index := slices.IndexFunc(stage.Outcomes(), func(outcome definition.Outcome) bool { return outcome.Name == string(verdict) })
	if index < 0 {
		return definition.Outcome{}, false
	}
	return stage.Outcomes()[index], true
}

// checksSummary is the summary of a decided evaluation that the events of
// the outcome carry: reported text, never parsed as a command or trigger
// (Q18). A failure lists the failing selected checks only, at most
// githubchecks.MaxFailingChecks, each value sanitized; a pass names no
// check.
func checksSummary(stage definition.Stage, head string, evaluation githubchecks.Evaluation) string {
	switch evaluation.Verdict {
	case githubchecks.Passed:
		if evaluation.AllSuccessful {
			return fmt.Sprintf("Every selected check succeeded on %s.", head)
		}
		return fmt.Sprintf("The selected checks passed on %s, some as neutral or skipped, or the base branch requires none.", head)
	case githubchecks.TimedOut:
		return fmt.Sprintf("The selected checks did not finish within %s on %s.", stage.Deadline(), head)
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, "Selected checks failed on %s.", head)
	for _, failing := range evaluation.Failing {
		fmt.Fprintf(&summary, " Selected %s %s #%d on %s: %s.", failing.Name, failing.Source, failing.ID, failing.Commit, failing.Conclusion)
		if failing.URL != "" {
			fmt.Fprintf(&summary, " Details: %s", failing.URL)
		}
	}
	return summary.String()
}

// CIObserver reads the checks of a Change Proposal for a github_checks
// Stage: the required checks of a branch, the check runs and commit statuses
// of a commit, and the verified test merge of a Pull Request head.
type CIObserver interface {
	DiscoverRequiredCI(ctx context.Context, credential, owner, repository, branch string) githubapi.CIInventory
	ObserveCI(ctx context.Context, credential, owner, repository, head string, repositoryID int64) githubapi.CIObservation
	VerifyCITarget(ctx context.Context, credential, owner, repository string, repositoryID, pullRequestID int64, number int, head, headRef, baseRef string) githubapi.CITargetMapping
}
