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
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// checksOperation is the operation that records the outcome the coordinator
// decided for a github_checks activation.
func checksOperation(activation string) string { return "checks-" + activation }

// checksRead is one read of the checks of a github_checks activation: the
// evaluation state it leaves, which records what the read learned and
// restarts the evaluation when its head or the head's base or test merge
// commit moved, the evaluation of the head's checks, and the reads that
// GitHub did not fully serve, which a timeout names. A read that can never
// succeed, or that found the Change Proposal changed, instead hands the
// activation off with handoff, whose activation finishPoll names.
type checksRead struct {
	checks      repository.ChecksEvaluation
	evaluation  githubchecks.Evaluation
	handoff     *repository.Handoff
	unavailable []string
	// headRead reports that the read of the Pull Request succeeded, so
	// checks.Head is its live head, whatever other evidence was
	// unavailable (V5 r3 N1).
	headRead bool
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
		read = unread(*claimed.Checks, coordinator.config.Now())
		var failed unavailableRead
		if errors.As(failure, &failed) {
			read.unavailable = []string{failed.read}
		} else {
			read.unavailable = []string{"the checks"}
		}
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
// activation's Stage (Q10).
//
// It first verifies the Change Proposal as the legacy
// VerifyObservedChangeProposal did: the same Pull Request, open, not merged,
// with the base repository and the head and base branches that its
// association recorded at publication (decision D2). One that changed hands
// the activation off with cause CHANGE_PROPOSAL_CHANGED (decision D1). It
// then reads the base branch's required checks for a required selection,
// frozen at their first fully available read, the test merge of the head
// verified against the association's branches, and the checks of the head
// and of that test merge. A head that
// moved restarts the evaluation on the new head, and so does a moved base
// or test merge commit of the head: the registration grace is anchored now
// and the deadline kept.
//
// A read that can never succeed, of a Stage missing from the Definition
// snapshot, of a Work Item without a Change Proposal, or of a Subject or
// Change Proposal reference that does not decode or records no refs, hands
// the activation off at once with cause CHECKS_UNREADABLE. A read that
// fails returns an unavailableRead naming it, so the evaluation waits for
// the next poll; the evidence that a read found unavailable is named in the
// read.
func (coordinator *Coordinator) readChecks(ctx context.Context, item repository.WorkItem, activation repository.Activation) (checksRead, error) {
	checks := *activation.Checks
	now := coordinator.config.Now()
	attempt, _ := item.ActiveAttempt()
	restored, err := coordinator.restore(ctx, attempt.Definition)
	if err != nil {
		return checksRead{}, unavailableRead{read: "the Definition snapshot of the Attempt", err: err}
	}
	stage, found := restored.Stage(activation.Stage)
	if !found || stage.Kind() != githubprovider.StageKindChecks {
		return handedOff(checks, repository.HandoffChecksUnreadable,
			fmt.Sprintf("The Definition snapshot of the Attempt has no github_checks Stage %s.", activation.Stage)), nil
	}
	reference, err := githubprovider.DecodeSubject(item.Subject)
	if err != nil {
		return handedOff(checks, repository.HandoffChecksUnreadable, "The Subject of the Work Item is not a GitHub Issue."), nil
	}
	if len(item.ChangeProposal) == 0 {
		return handedOff(checks, repository.HandoffChecksUnreadable, "The Work Item has no Change Proposal whose checks to read."), nil
	}
	association, err := completestage.DecodePullRequest(item.ChangeProposal)
	if err != nil {
		return handedOff(checks, repository.HandoffChecksUnreadable, "The Change Proposal of the Work Item is not a GitHub Pull Request."), nil
	}
	if association.HeadRef == "" || association.BaseRef == "" || association.BaseRepositoryID <= 0 {
		return handedOff(checks, repository.HandoffChecksUnreadable, "The Change Proposal of the Work Item records no branches to verify it against."), nil
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return checksRead{}, unavailableRead{read: "the credential of the Developer App", err: err}
	}
	target, github := reference.Repository, coordinator.reads.GitHub
	pullRequest, err := coordinator.changeProposal(ctx, credential, target, association.ID, association.Number)
	if errors.Is(err, errChangeProposalReplaced) {
		return handedOff(checks, repository.HandoffChangeProposalChanged, fmt.Sprintf("Pull Request #%d was replaced by another Pull Request.", association.Number)), nil
	}
	if err != nil {
		return checksRead{}, unavailableRead{read: fmt.Sprintf("Pull Request #%d", association.Number), err: err}
	}
	if changed := changedProposal(association, pullRequest); changed != "" {
		return handedOff(checks, repository.HandoffChangeProposalChanged, changed), nil
	}
	if pullRequest.Head.SHA == "" {
		return checksRead{}, unavailableRead{read: fmt.Sprintf("Pull Request #%d", association.Number), err: errors.New("the read has no head")}
	}
	if head := pullRequest.Head.SHA; head != checks.Head {
		checks.Head, checks.Started = head, restartedAt(now, checks.Deadline)
		checks.BaseSHA, checks.TestMerge = "", ""
	}
	selection := githubprovider.Checks(stage)
	var evidence githubchecks.Evidence
	if selection.Required {
		if checks.RequiredFrozen {
			evidence.Inventory = frozenInventory(checks.Required)
		} else {
			evidence.Inventory = github.DiscoverRequiredCI(ctx, credential, target.Owner, target.Name, association.BaseRef)
			if inventory := evidence.Inventory; inventory.Availability == githubapi.CIAvailable && len(inventory.Failures) == 0 && len(inventory.Unresolved) == 0 {
				checks.RequiredFrozen, checks.Required = true, requiredChecks(inventory)
			}
		}
	}
	evidence.Mapping = github.VerifyCITarget(ctx, credential, target.Owner, target.Name, target.ID, association.ID,
		int(association.Number), checks.Head, association.HeadRef, association.BaseRef)
	if mapping := evidence.Mapping; len(mapping.Failures) == 0 && (mapping.State == "verified" || mapping.State == "head_only") {
		if checks.BaseSHA != "" && (mapping.BaseSHA != checks.BaseSHA || mapping.TestMergeSHA != checks.TestMerge) {
			checks.Started = restartedAt(now, checks.Deadline)
		}
		checks.BaseSHA, checks.TestMerge = mapping.BaseSHA, mapping.TestMergeSHA
	}
	evidence.Observations = append(evidence.Observations, github.ObserveCI(ctx, credential, target.Owner, target.Name, checks.Head, target.ID))
	if evidence.Mapping.State == "verified" && evidence.Mapping.TestMergeSHA != "" {
		evidence.Observations = append(evidence.Observations,
			github.ObserveCI(ctx, credential, target.Owner, target.Name, evidence.Mapping.TestMergeSHA, target.ID))
	}
	window := githubchecks.Window{Started: checks.Started, Deadline: checks.Deadline}
	return checksRead{
		checks: checks, evaluation: githubchecks.Evaluate(selection, evidence, window, coordinator.config.Now()),
		unavailable: unavailableEvidence(selection, association.BaseRef, evidence), headRead: true,
	}, nil
}

// unavailableRead is a read of the checks that failed: read names what
// could not be read.
type unavailableRead struct {
	read string
	err  error
}

func (failure unavailableRead) Error() string {
	return "read " + failure.read + ": " + failure.err.Error()
}
func (failure unavailableRead) Unwrap() error { return failure.err }

// unavailableEvidence names the evidence of a read that GitHub did not
// fully serve: the required checks of the base branch, the test merge
// mapping, and the check runs or commit statuses of a commit, only of a
// source that the selection reads.
func unavailableEvidence(selection githubprovider.CheckSelection, baseRef string, evidence githubchecks.Evidence) []string {
	read := map[string]bool{"repository": true, "checks": selection.Required, "statuses": selection.Required}
	for _, selector := range selection.Checks {
		switch githubchecks.SelectedSource(selector) {
		case githubprovider.CheckSourceRun:
			read["checks"] = true
		case githubprovider.CheckSourceStatus:
			read["statuses"] = true
		default:
			read["checks"], read["statuses"] = true, true
		}
	}
	var unavailable []string
	if inventory := evidence.Inventory; selection.Required &&
		(inventory.Availability != githubapi.CIAvailable || len(inventory.Failures) > 0 || len(inventory.Unresolved) > 0) {
		unavailable = append(unavailable, "the required checks of "+githubchecks.Sanitize(baseRef))
	}
	if len(evidence.Mapping.Failures) > 0 {
		unavailable = append(unavailable, "the test merge of "+githubchecks.Sanitize(evidence.Mapping.ReviewedHead))
	}
	for _, observed := range evidence.Observations {
		sources := map[string]string{"checks": "the check runs of ", "statuses": "the commit statuses of ", "repository": "the checks of "}
		for _, failure := range observed.Failures {
			if source, known := sources[failure.Operation]; known && read[failure.Operation] {
				unavailable = append(unavailable, source+githubchecks.Sanitize(observed.HeadSHA))
				delete(sources, failure.Operation)
			}
		}
		if observed.Availability == githubapi.CIUnavailable && len(observed.Failures) == 0 {
			unavailable = append(unavailable, "the checks of "+githubchecks.Sanitize(observed.HeadSHA))
		}
	}
	return unavailable
}

// changedProposal describes how a read Pull Request is no longer the open
// Change Proposal that its association recorded at publication, with its
// base repository and branches, or returns "" when it still is (legacy
// VerifyObservedChangeProposal). The branch names, which an author chose,
// are sanitized.
func changedProposal(association completestage.PullRequest, pullRequest githubapi.PullRequest) string {
	base := pullRequest.Base.Repository
	switch {
	case base == nil || base.ID != association.BaseRepositoryID:
		return fmt.Sprintf("Pull Request #%d no longer targets the repository of the Work Item.", pullRequest.Number)
	case pullRequest.Merged:
		return fmt.Sprintf("Pull Request #%d was merged.", pullRequest.Number)
	case pullRequest.State != "open":
		return fmt.Sprintf("Pull Request #%d was closed.", pullRequest.Number)
	case pullRequest.Head.Ref != association.HeadRef:
		return fmt.Sprintf("The head branch of Pull Request #%d changed from %s to %s.",
			pullRequest.Number, githubchecks.Sanitize(association.HeadRef), githubchecks.Sanitize(pullRequest.Head.Ref))
	case pullRequest.Base.Ref != association.BaseRef:
		return fmt.Sprintf("Pull Request #%d was retargeted from %s to %s.",
			pullRequest.Number, githubchecks.Sanitize(association.BaseRef), githubchecks.Sanitize(pullRequest.Base.Ref))
	}
	return ""
}

// handedOff is a read that hands the activation off with cause and detail,
// leaving its evaluation state as it was.
func handedOff(checks repository.ChecksEvaluation, cause repository.HandoffCause, detail string) checksRead {
	return checksRead{checks: checks, handoff: &repository.Handoff{Cause: cause, Detail: detail}}
}

// frozenInventory is the inventory of the required checks an evaluation
// froze.
func frozenInventory(required []repository.RequiredCheck) githubapi.CIInventory {
	inventory := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	for _, check := range required {
		inventory.Requirements = append(inventory.Requirements, githubapi.CIRequirement{
			Context: check.Context, AppID: check.AppID, Source: check.Source, RulesetID: check.RulesetID, SourceType: check.SourceType,
		})
	}
	return inventory
}

// requiredChecks are the required checks of a fully available inventory, as
// an evaluation freezes them: never nil, so none required is frozen too.
func requiredChecks(inventory githubapi.CIInventory) []repository.RequiredCheck {
	required := make([]repository.RequiredCheck, 0, len(inventory.Requirements))
	for _, requirement := range inventory.Requirements {
		required = append(required, repository.RequiredCheck{
			Context: requirement.Context, Source: requirement.Source, SourceType: requirement.SourceType,
			AppID: requirement.AppID, RulesetID: requirement.RulesetID,
		})
	}
	return required
}

// unread is the read of checks whose evidence could not be read at now: it
// waits for the next poll, or times out once the deadline has passed.
func unread(checks repository.ChecksEvaluation, now time.Time) checksRead {
	read := checksRead{checks: checks, evaluation: githubchecks.Evaluation{Verdict: githubchecks.Waiting}}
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

// finishPoll records a read of the checks under the poll's claim: the
// evaluation state it leaves, and the next poll while the evaluation waits.
// A read that hands the activation off moves the Attempt to Human Handoff
// with its cause (Q12). A decided evaluation ends the activation with its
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
		*checks = read.checks
		checks.Required = slices.Clone(read.checks.Required)
		checks.ClaimedUntil = time.Time{}
		// The poll's own read of the Pull Request is the live head against
		// which an outcome that dequeues checks a queued request's revision
		// (Q15, V5 r1 D1, V5 r2 E3): whenever that read succeeded, also when
		// other evidence was unavailable; a poll whose read of the Pull
		// Request failed checks none (V5 r3 N1).
		head := ""
		if read.headRead {
			head = checks.Head
		}
		engine := &engine{item: &item, attempt: attempt.Number - 1, definition: restored, stepBudget: coordinator.config.StepBudget, now: now, head: head}
		verdict := read.evaluation.Verdict
		outcome, defined := checksOutcome(stage, verdict)
		switch {
		case read.handoff != nil:
			handoff := *read.handoff
			handoff.Activation = activation.ID
			engine.handOff(handoff, nil)
		case verdict == githubchecks.Waiting:
			checks.NextPoll = githubchecks.NextPoll(now, checks.Deadline)
		case !defined:
			detail := fmt.Sprintf("The selected checks did not finish within %s.", githubprovider.Deadline(stage))
			if len(read.unavailable) > 0 {
				detail = fmt.Sprintf("The selected checks could not be read within %s: %s.", githubprovider.Deadline(stage), unavailableReads(read.unavailable))
			}
			engine.handOff(repository.Handoff{Cause: repository.HandoffChecksTimedOut, Activation: activation.ID, Detail: detail}, nil)
		default:
			activation.Outcome, activation.OutcomeHead = outcome.Name, checks.Head
			activation.OutcomeSummary = checksSummary(stage, checks.Head, read)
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
		switch {
		case read.handoff != nil:
			coordinator.config.Logger.WarnContext(ctx, "the coordinator stopped reading the checks of a Work Item",
				"work_item", workItem, "attempt", attempt.Number, "activation", claimed.ID, "stage", activation.Stage,
				"cause", string(read.handoff.Cause))
		case verdict != githubchecks.Waiting:
			coordinator.config.Logger.InfoContext(ctx, "the coordinator decided the checks of a Work Item",
				"work_item", workItem, "attempt", attempt.Number, "activation", claimed.ID, "stage", activation.Stage,
				"verdict", string(verdict), "head", checks.Head, "failing_checks", len(read.evaluation.Failing)+read.evaluation.Omitted)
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
// the outcome carry, at most completestage.MaxSummaryLength bytes: reported
// text, never parsed as a command or trigger (Q18). A failure lists the
// failing selected checks only, each value sanitized, as many whole entries
// as the bound allows, never cutting a link, and says how many failing
// checks it omitted; a pass names no check.
func checksSummary(stage definition.Stage, head string, read checksRead) string {
	evaluation := read.evaluation
	switch evaluation.Verdict {
	case githubchecks.Passed:
		if evaluation.AllSuccessful {
			return fmt.Sprintf("Every selected check succeeded on %s.", head)
		}
		return fmt.Sprintf("The selected checks passed on %s, some as neutral or skipped, or the base branch requires none.", head)
	case githubchecks.TimedOut:
		if len(read.unavailable) > 0 {
			return bounded(fmt.Sprintf("The selected checks could not be read within %s on %s: %s.", githubprovider.Deadline(stage), head, unavailableReads(read.unavailable)),
				completestage.MaxSummaryLength)
		}
		return fmt.Sprintf("The selected checks did not finish within %s on %s.", githubprovider.Deadline(stage), head)
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, "Selected checks failed on %s.", head)
	omitted, total := evaluation.Omitted, len(evaluation.Failing)+evaluation.Omitted
	for position, failing := range evaluation.Failing {
		entry := fmt.Sprintf(" Selected %s %s #%d on %s: %s.", failing.Name, failing.Source, failing.ID, failing.Commit, failing.Conclusion)
		if failing.URL != "" {
			entry += " Details: " + failing.URL
		}
		// Room is kept for the sentence that counts the omitted checks
		// unless this is the last entry and none is omitted.
		reserved := 0
		if position < len(evaluation.Failing)-1 || omitted > 0 {
			reserved = len(omittedChecks(total))
		}
		if summary.Len()+len(entry)+reserved > completestage.MaxSummaryLength {
			omitted += len(evaluation.Failing) - position
			break
		}
		summary.WriteString(entry)
	}
	if omitted > 0 {
		summary.WriteString(omittedChecks(omitted))
	}
	return summary.String()
}

// unavailableReads is the clause of a timeout that names the reads GitHub
// did not serve.
func unavailableReads(reads []string) string {
	return "the read of " + strings.Join(reads, " and of ") + " was unavailable"
}

// omittedChecks is the sentence of a failure summary that counts the failing
// checks it omitted.
func omittedChecks(omitted int) string {
	return fmt.Sprintf(" %d more failing selected checks omitted; read them with the CI tools.", omitted)
}

// CIObserver reads the checks of a Change Proposal for a github_checks
// Stage: the required checks of a branch, the check runs and commit statuses
// of a commit, and the verified test merge of a Pull Request head.
type CIObserver interface {
	DiscoverRequiredCI(ctx context.Context, credential, owner, repository, branch string) githubapi.CIInventory
	ObserveCI(ctx context.Context, credential, owner, repository, head string, repositoryID int64) githubapi.CIObservation
	VerifyCITarget(ctx context.Context, credential, owner, repository string, repositoryID, pullRequestID int64, number int, head, headRef, baseRef string) githubapi.CITargetMapping
}
