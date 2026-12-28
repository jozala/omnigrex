package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// checksRead is one read of the checks of a github_checks activation: the
// evaluation it leaves, which records what the read learned and restarts
// when its head or the head's base or test merge commit moved, with its
// state, the evaluation of the head's checks, and the reads that GitHub did
// not fully serve, which a timeout names. A read that can never succeed, or
// that found the Change Proposal changed, instead hands the activation off
// with handoff.
type checksRead struct {
	waitingDiagnostic string
	head              string
	started           time.Time
	state             ChecksState
	evaluation        Evaluation
	handoff           *integration.Handoff
	unavailable       []string
	// merged reports that the read ends the Work Item, whose Change Proposal
	// was merged (integration.Evaluation.Merged).
	merged bool
	// headRead reports that the read of the Pull Request succeeded, so
	// head is its live head, whatever other evidence was unavailable (V5
	// r3 N1).
	headRead bool
}

// Evaluate implements integration.Provider: it reads the checks of the
// Work Item's Change Proposal at its current head with the Developer App
// and evaluates them for the activation's github_checks Stage (Q10).
//
// It first verifies the Change Proposal as the legacy
// VerifyObservedChangeProposal did: the same Pull Request, open, not merged,
// with the base repository and the head and base branches that its
// association recorded at publication (decision D2). One that changed hands
// the activation off with cause CHANGE_PROPOSAL_CHANGED (decision D1), but a
// merged one ends the Work Item, unless the Workflow keeps it open (UI-Q30). It
// then reads the base branch's required checks for a required selection,
// frozen at their first fully available read, the test merge of the head
// verified against the association's branches, and the checks of the head
// and of that test merge. A head that moved restarts the evaluation on the
// new head, and so does a moved base or test merge commit of the head: the
// registration grace is anchored now and the deadline kept.
//
// A read that can never succeed, of a Stage that is no github_checks or
// github_merge Stage of the Definition snapshot, of a Work Item without a Change Proposal, or
// of a Subject, Change Proposal reference, or state that does not decode or
// records no refs, hands the activation off at once with cause
// CHECKS_UNREADABLE. A read that fails leaves the evaluation as it was,
// waiting for the next poll, and names what it could not read for a
// timeout.
//
// A Stage on the default branch reads the checks of the default branch's
// head instead (readDefaultBranchChecks, M7-Q66).
//
// A decided evaluation decides its Stage's outcome, with a bounded,
// sanitized summary of the checks (Q17, Q18). A deadline that passes
// decides timed_out, or, when the Stage defines none, hands the Attempt off
// with cause CHECKS_TIMED_OUT (Q12).
func (provider *Integration) Evaluate(ctx context.Context, request integration.EvaluationRequest) integration.Evaluation {
	stage, found := request.Definition.Stage(request.Stage)
	if found && stage.Kind() == StageKindMerge {
		return provider.evaluateMerge(ctx, request, stage)
	}
	if found && stage.Kind() == StageKindPublish {
		return provider.evaluatePublish(ctx, request, stage)
	}
	if !found || stage.Kind() != StageKindChecks {
		return integration.Evaluation{Head: request.Head, Started: request.Started, State: request.State, Handoff: &integration.Handoff{
			Cause: repository.HandoffChecksUnreadable, Detail: fmt.Sprintf("The Definition snapshot of the Attempt has no github_checks, github_merge, or repository_publish Stage %s.", request.Stage),
		}}
	}
	if request.Unread != 0 {
		return decide(stage, request, unread(request, unreadRead(request.Unread)), request.State)
	}
	read, failure := checksRead{}, error(nil)
	if OnDefaultBranch(stage) {
		read, failure = provider.readDefaultBranchChecks(ctx, request, stage)
	} else {
		read, failure = provider.readChecks(ctx, request, stage)
	}
	state := request.State
	if failure == nil && read.handoff == nil {
		state, failure = json.Marshal(read.state)
	}
	if failure != nil {
		what := "the checks"
		var failed unavailableRead
		if errors.As(failure, &failed) {
			what = failed.read
		}
		evaluation := decide(stage, request, unread(request, what), request.State)
		evaluation.Failure = failure
		return evaluation
	}
	return decide(stage, request, read, state)
}

// decide is the evaluation of a read of the checks that leaves the
// evaluation with state.
func decide(stage definition.Stage, request integration.EvaluationRequest, read checksRead, state json.RawMessage) integration.Evaluation {
	evaluation := integration.Evaluation{Head: read.head, Started: read.started, State: state, HeadRead: read.headRead, Handoff: read.handoff, Merged: read.merged}
	if read.handoff != nil || read.merged {
		return evaluation
	}
	verdict := read.evaluation.Verdict
	if verdict == Waiting {
		evaluation.WaitingDiagnostic = read.waitingDiagnostic
		evaluation.NextPoll = NextPoll(request.Now(), request.Deadline)
		return evaluation
	}
	evaluation.Verdict = string(verdict)
	evaluation.Failing = len(read.evaluation.Failing) + read.evaluation.Omitted
	if !slices.ContainsFunc(stage.Outcomes(), func(outcome definition.Outcome) bool { return outcome.Name == string(verdict) }) {
		detail := fmt.Sprintf("The selected checks did not finish within %s.", stage.Deadline())
		switch {
		case OnDefaultBranch(stage):
			// No Change Proposal shows the evaluated head, so the detail
			// names it with the failed and the unfinished checks.
			detail = checksSummary(stage, read.head, read)
		case len(read.unavailable) > 0:
			detail = fmt.Sprintf("The selected checks could not be read within %s: %s.", stage.Deadline(), unavailableReads(read.unavailable))
		}
		evaluation.Handoff = &integration.Handoff{Cause: repository.HandoffChecksTimedOut, Detail: detail}
		return evaluation
	}
	evaluation.Outcome = string(verdict)
	evaluation.Summary = checksSummary(stage, read.head, read)
	return evaluation
}

// readChecks reads the checks of the Work Item's Change Proposal for the
// activation of stage (Evaluate). A read that fails is an unavailableRead
// naming it.
func (provider *Integration) readChecks(ctx context.Context, request integration.EvaluationRequest, stage definition.Stage) (checksRead, error) {
	read := checksRead{head: request.Head, started: request.Started}
	handedOff := func(cause repository.HandoffCause, detail string) (checksRead, error) {
		read.handoff = &integration.Handoff{Cause: cause, Detail: detail}
		return read, nil
	}
	subject, err := inRepository(request.WorkItem)
	if err != nil {
		return handedOff(repository.HandoffChecksUnreadable, "The Work Item has no GitHub repository.")
	}
	if len(request.ChangeProposal) == 0 {
		return handedOff(repository.HandoffChecksUnreadable, "The Work Item has no Change Proposal whose checks to read.")
	}
	association, err := DecodePullRequest(request.ChangeProposal)
	if err != nil {
		return handedOff(repository.HandoffChecksUnreadable, "The Change Proposal of the Work Item is not a GitHub Pull Request.")
	}
	if association.HeadRef == "" || association.BaseRef == "" || association.BaseRepositoryID <= 0 {
		return handedOff(repository.HandoffChecksUnreadable, "The Change Proposal of the Work Item records no branches to verify it against.")
	}
	state, err := DecodeChecksState(request.State)
	if err != nil {
		return handedOff(repository.HandoffChecksUnreadable, "The checks state of the activation is not the GitHub provider's.")
	}
	now := request.Now()
	target, github := subject.Repository, provider.config.GitHub
	credential, err := provider.credential(ctx, target)
	if err != nil {
		return checksRead{}, unavailableRead{read: "the credential of the Developer App", err: err}
	}
	pullRequest, err := readPullRequest(ctx, github, credential, target, association)
	if err != nil {
		return checksRead{}, unavailableRead{read: fmt.Sprintf("Pull Request #%d", association.Number), err: err}
	}
	if pullRequest == nil {
		return handedOff(repository.HandoffChangeProposalChanged, fmt.Sprintf("Pull Request #%d was replaced by another Pull Request.", association.Number))
	}
	if pullRequest.Merged && request.Definition.ClosesOnMerge() {
		read.merged = true
		return read, nil
	}
	if changed := changedProposal(association, *pullRequest); changed != "" {
		return handedOff(repository.HandoffChangeProposalChanged, changed)
	}
	if pullRequest.Head.SHA == "" {
		return checksRead{}, unavailableRead{read: fmt.Sprintf("Pull Request #%d", association.Number), err: errors.New("the read has no head")}
	}
	if head := pullRequest.Head.SHA; head != read.head {
		read.head, read.started = head, restartedAt(now, request.Deadline)
		state.BaseSHA, state.TestMerge = "", ""
	}
	selection := Checks(stage)
	var evidence Evidence
	if selection.Required {
		if state.RequiredFrozen {
			evidence.Inventory = frozenInventory(state.Required)
		} else {
			evidence.Inventory = github.DiscoverRequiredCI(ctx, credential, target.Owner, target.Name, target.ID, association.BaseRef)
			if inventory := evidence.Inventory; inventory.Availability == githubapi.CIAvailable && len(inventory.Failures) == 0 && len(inventory.Unresolved) == 0 {
				state.RequiredFrozen, state.Required = true, requiredChecks(inventory)
			}
		}
	}
	evidence.Mapping = github.VerifyCITarget(ctx, credential, target.Owner, target.Name, target.ID, association.ID,
		int(association.Number), read.head, association.HeadRef, association.BaseRef)
	if mapping := evidence.Mapping; len(mapping.Failures) == 0 && (mapping.State == "verified" || mapping.State == "head_only") {
		if state.BaseSHA != "" && (mapping.BaseSHA != state.BaseSHA || mapping.TestMergeSHA != state.TestMerge) {
			read.started = restartedAt(now, request.Deadline)
		}
		state.BaseSHA, state.TestMerge = mapping.BaseSHA, mapping.TestMergeSHA
	}
	evidence.Observations = append(evidence.Observations, github.ObserveCI(ctx, credential, target.Owner, target.Name, read.head, target.ID))
	if evidence.Mapping.State == "verified" && evidence.Mapping.TestMergeSHA != "" {
		evidence.Observations = append(evidence.Observations,
			github.ObserveCI(ctx, credential, target.Owner, target.Name, evidence.Mapping.TestMergeSHA, target.ID))
	}
	window := Window{Started: read.started, Deadline: request.Deadline, Grace: Grace(stage)}
	diagnostic := mappingDiagnostic(evidence.Mapping)
	if diagnostic != state.WaitingDiagnostic {
		read.waitingDiagnostic = diagnostic
	}
	state.WaitingDiagnostic = diagnostic
	read.state, read.headRead = state, true
	read.evaluation = Evaluate(selection, evidence, window, request.Now())
	read.unavailable = unavailableEvidence(selection, association.BaseRef, evidence)
	return read, nil
}

// readDefaultBranchChecks reads the checks of the default branch's head for
// the activation of stage, a Stage on the default branch (M7-Q66): the head
// that the default branch had when the activation started, which its first
// successful read tells from the branch's current head and its activity
// since then (headAt), also when that read is a retry after a failed one,
// and which the evaluation keeps whatever lands on the default branch
// later, so it needs no Change Proposal. A required selection
// reads the checks that the default branch requires, frozen as for a Change
// Proposal, and a checks: all selection also reads the head's check suites
// (EvaluateAll, M7-Q75). There is no test merge, so the head's own checks
// alone decide. The head is no Change Proposal's, so the read never reports
// one (checksRead.headRead), and a read that fails before the head is known
// leaves it unread. A read that fails is an unavailableRead naming it.
func (provider *Integration) readDefaultBranchChecks(ctx context.Context, request integration.EvaluationRequest, stage definition.Stage) (checksRead, error) {
	read := checksRead{head: request.Head, started: request.Started}
	subject, err := inRepository(request.WorkItem)
	if err != nil {
		read.handoff = &integration.Handoff{Cause: repository.HandoffChecksUnreadable, Detail: "The Work Item has no GitHub repository."}
		return read, nil
	}
	state, err := DecodeChecksState(request.State)
	if err != nil {
		read.handoff = &integration.Handoff{Cause: repository.HandoffChecksUnreadable, Detail: "The checks state of the activation is not the GitHub provider's."}
		return read, nil
	}
	target, github := subject.Repository, provider.config.GitHub
	credential, err := provider.credential(ctx, target)
	if err != nil {
		return checksRead{}, unavailableRead{read: "the credential of the Developer App", err: err}
	}
	if read.head == "" {
		branch, err := github.ResolveDefaultBranch(ctx, credential, target.Owner, target.Name)
		if err != nil {
			return checksRead{}, unavailableRead{read: "the head of the default branch", err: err}
		}
		activities, err := github.ListBranchActivity(ctx, credential, target.Owner, target.Name, target.ID, branch.Name, read.started)
		if err == nil {
			read.head, err = headAt(branch, activities, read.started)
		}
		if err != nil {
			return checksRead{}, unavailableRead{read: "the activity of the default branch " + Sanitize(branch.Name), err: err}
		}
		state.Branch = branch.Name
	}
	selection := Checks(stage)
	evidence := Evidence{Mapping: githubapi.CITargetMapping{RepositoryID: target.ID, ReviewedHead: read.head, State: "head_only"}}
	if selection.Required {
		if state.RequiredFrozen {
			evidence.Inventory = frozenInventory(state.Required)
		} else {
			evidence.Inventory = github.DiscoverRequiredCI(ctx, credential, target.Owner, target.Name, target.ID, state.Branch)
			if inventory := evidence.Inventory; inventory.Availability == githubapi.CIAvailable && len(inventory.Failures) == 0 && len(inventory.Unresolved) == 0 {
				state.RequiredFrozen, state.Required = true, requiredChecks(inventory)
			}
		}
	}
	observed := github.ObserveCI(ctx, credential, target.Owner, target.Name, read.head, target.ID)
	evidence.Observations = []githubapi.CIObservation{observed}
	window := Window{Started: read.started, Deadline: request.Deadline, Grace: Grace(stage)}
	read.state = state
	read.unavailable = unavailableEvidence(selection, state.Branch, evidence)
	if !selection.All {
		read.evaluation = Evaluate(selection, evidence, window, request.Now())
		return read, nil
	}
	suites, err := github.GetCheckSuites(ctx, credential, target.Owner, target.Name, target.ID, read.head)
	if err != nil {
		read.unavailable = append(read.unavailable, "the check suites of "+Sanitize(read.head))
	}
	read.evaluation = EvaluateAll(observed, suites, err == nil, window, request.Now())
	return read, nil
}

// headAt is the head that a branch had at started, from its current head
// and its activity newest first back to its newest change at or before
// started (githubapi.APIClient.ListBranchActivity): the head that its
// newest change at or before started left, which is the head before its
// oldest change after started. The activity must chain from the current
// head back, each change starting from the head that the next older one
// left, or GitHub has not recorded every change yet, and the read is
// retried. A branch without any recorded change keeps its current head
// only when that head was committed at or before started: a head committed
// later, or at a time GitHub did not report, may have landed after started
// without GitHub having recorded it yet, so the read is retried. GitHub
// records the time of a change to the second, so a change in the same
// second as started counts as before it.
func headAt(current githubapi.DefaultBranch, activities []githubapi.BranchActivity, started time.Time) (string, error) {
	if len(activities) == 0 {
		if current.CommittedAt.IsZero() || current.CommittedAt.After(started) {
			return "", fmt.Errorf("the branch records no change, and its head %s was committed after the activation started or at an unknown time: GitHub may not have recorded its change yet", current.CommitSHA)
		}
		return current.CommitSHA, nil
	}
	head := current.CommitSHA
	for _, activity := range activities {
		if activity.After != head {
			return "", fmt.Errorf("the activity of the branch does not lead to its head %s: GitHub may not have recorded every change yet", head)
		}
		if !activity.Timestamp.After(started) {
			return head, nil
		}
		head = activity.Before
	}
	if strings.Trim(head, "0") == "" {
		return "", errors.New("the branch did not exist when the activation started")
	}
	return head, nil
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

// unread is the read of checks whose evidence could not be read, of what
// it names: the evaluation stays as it was and waits for the next poll, or
// times out once the deadline has passed.
func unread(request integration.EvaluationRequest, what string) checksRead {
	read := checksRead{head: request.Head, started: request.Started, evaluation: Evaluation{Verdict: Waiting}, unavailable: []string{what}}
	if !request.Now().Before(request.Deadline) {
		read.evaluation.Verdict = TimedOut
	}
	return read
}

// unreadRead names, in the provider's words, what the core could not read
// for a poll (integration.EvaluationRequest.Unread).
func unreadRead(reason integration.Unread) string {
	if reason == integration.UnreadDefinitionSnapshot {
		return "the Definition snapshot of the Attempt"
	}
	return "the checks"
}

// unavailableEvidence names the evidence of a read that GitHub did not
// fully serve: the required checks of the base branch, the test merge
// mapping, and the check runs or commit statuses of a commit, only of a
// source that the selection reads.
func unavailableEvidence(selection CheckSelection, baseRef string, evidence Evidence) []string {
	read := map[string]bool{"repository": true, "checks": selection.Required || selection.All, "statuses": selection.Required || selection.All}
	for _, selector := range selection.Checks {
		switch SelectedSource(selector) {
		case CheckSourceRun:
			read["checks"] = true
		case CheckSourceStatus:
			read["statuses"] = true
		default:
			read["checks"], read["statuses"] = true, true
		}
	}
	var unavailable []string
	if inventory := evidence.Inventory; selection.Required &&
		(inventory.Availability != githubapi.CIAvailable || len(inventory.Failures) > 0 || len(inventory.Unresolved) > 0) {
		unavailable = append(unavailable, "the required checks of "+Sanitize(baseRef))
	}
	if diagnostic := mappingDiagnostic(evidence.Mapping); diagnostic != "" {
		unavailable = append(unavailable, diagnostic)
	}
	for _, observed := range evidence.Observations {
		sources := map[string]string{"checks": "the check runs of ", "statuses": "the commit statuses of ", "repository": "the checks of "}
		for _, failure := range observed.Failures {
			if source, known := sources[failure.Operation]; known && read[failure.Operation] {
				unavailable = append(unavailable, source+Sanitize(observed.HeadSHA))
				delete(sources, failure.Operation)
			}
		}
		if observed.Availability == githubapi.CIUnavailable && len(observed.Failures) == 0 {
			unavailable = append(unavailable, "the checks of "+Sanitize(observed.HeadSHA))
		}
	}
	return unavailable
}

// changedProposal describes how a read Pull Request is no longer the open
// Change Proposal that its association recorded at publication, with its
// base repository and branches, or returns "" when it still is (legacy
// VerifyObservedChangeProposal). The branch names, which an author chose,
// are sanitized.
func changedProposal(association PullRequest, pullRequest githubapi.PullRequest) string {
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
			pullRequest.Number, Sanitize(association.HeadRef), Sanitize(pullRequest.Head.Ref))
	case pullRequest.Base.Ref != association.BaseRef:
		return fmt.Sprintf("Pull Request #%d was retargeted from %s to %s.",
			pullRequest.Number, Sanitize(association.BaseRef), Sanitize(pullRequest.Base.Ref))
	}
	return ""
}

// frozenInventory is the inventory of the required checks an evaluation
// froze.
func frozenInventory(required []RequiredCheck) githubapi.CIInventory {
	inventory := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	for _, check := range required {
		inventory.Requirements = append(inventory.Requirements, githubapi.CIRequirement{
			Context: check.Context, AppID: check.AppID, Source: check.Source, RulesetID: check.RulesetID, SourceType: check.SourceType,
		})
	}
	return inventory
}

// requiredChecks are the required checks of a fully available inventory, as
// an evaluation freezes them.
func requiredChecks(inventory githubapi.CIInventory) []RequiredCheck {
	required := make([]RequiredCheck, 0, len(inventory.Requirements))
	for _, requirement := range inventory.Requirements {
		required = append(required, RequiredCheck{
			Context: requirement.Context, Source: requirement.Source, SourceType: requirement.SourceType,
			AppID: requirement.AppID, RulesetID: requirement.RulesetID,
		})
	}
	return required
}

// restartedAt is when the evaluation of a moved head starts: now, but never
// after the activation's deadline.
func restartedAt(now, deadline time.Time) time.Time {
	if now.After(deadline) {
		return deadline
	}
	return now
}

// checksSummary is the summary of a decided evaluation that the events of
// the outcome carry, at most definition.MaxSummaryLength bytes: reported
// text, never parsed as a command or trigger (Q18). A failure lists the
// failing selected checks only, each value sanitized, as many whole entries
// as the bound allows, never cutting a link, and says how many failing
// checks it omitted; a pass names no check. A timeout of every check of the
// default branch's head lists alike the checks that already failed and
// those still unfinished (M7-Q66, Q76). A summary of a Stage on the default
// branch names the default branch's head it evaluated (M7-Q66).
func checksSummary(stage definition.Stage, head string, read checksRead) string {
	evaluation := read.evaluation
	all := Checks(stage).All
	if OnDefaultBranch(stage) {
		head = "the default branch's head " + head
		if read.head == "" {
			head = "the default branch, whose head could not be read"
		}
	}
	checks := "The selected checks"
	if all {
		checks = "The checks"
	}
	failed := make([]string, 0, len(evaluation.Failing))
	for _, failing := range evaluation.Failing {
		failed = append(failed, failedEntry(all, failing))
	}
	switch evaluation.Verdict {
	case Passed:
		switch {
		case evaluation.AllSuccessful:
			return fmt.Sprintf("Every selected check succeeded on %s.", head)
		case all:
			return fmt.Sprintf("Every check passed on %s, some as neutral or skipped, or it has none.", head)
		}
		return fmt.Sprintf("The selected checks passed on %s, some as neutral or skipped, or the base branch requires none.", head)
	case TimedOut:
		lead := fmt.Sprintf("%s did not finish within %s on %s.", checks, stage.Deadline(), head)
		if len(read.unavailable) > 0 {
			lead = fmt.Sprintf("%s could not be read within %s on %s: %s.", checks, stage.Deadline(), head, unavailableReads(read.unavailable))
		}
		entries := failed
		for _, unfinished := range evaluation.Unfinished {
			entries = append(entries, " Unfinished: "+unfinished+".")
		}
		return listed(lead, entries, evaluation.Omitted, func(omitted int) string {
			return fmt.Sprintf(" %d more failed or unfinished checks omitted; read them with the CI tools.", omitted)
		})
	}
	if all {
		return listed(fmt.Sprintf("Checks failed on %s.", head), failed, evaluation.Omitted, func(omitted int) string {
			return fmt.Sprintf(" %d more failed checks omitted; read them with the CI tools.", omitted)
		})
	}
	return listed(fmt.Sprintf("Selected checks failed on %s.", head), failed, evaluation.Omitted, omittedChecks)
}

// failedEntry is the entry of a summary that names a failed check, with its
// link, if any: a selected check, or for every check of the default
// branch's head (all) a check run, commit status, or check suite.
func failedEntry(all bool, failing FailingCheck) string {
	var entry string
	switch {
	case !all:
		entry = fmt.Sprintf(" Selected %s %s #%d on %s: %s.", failing.Name, failing.Source, failing.ID, failing.Commit, failing.Conclusion)
	case failing.Source == CheckSourceRun:
		entry = fmt.Sprintf(" Check run %s #%d on %s: %s.", failing.Name, failing.ID, failing.Commit, failing.Conclusion)
	case failing.Source == CheckSourceStatus:
		entry = fmt.Sprintf(" Commit status %s #%d on %s: %s.", failing.Name, failing.ID, failing.Commit, failing.Conclusion)
	default:
		entry = fmt.Sprintf(" Check suite #%d of %s on %s: %s.", failing.ID, failing.Name, failing.Commit, failing.Conclusion)
	}
	if failing.URL != "" {
		entry += " Details: " + failing.URL
	}
	return entry
}

// listed is lead followed by as many whole entries as
// definition.MaxSummaryLength allows, and then, when any entry, or omitted
// more beyond them, did not fit, the sentence of omission that counts them.
func listed(lead string, entries []string, omitted int, omission func(omitted int) string) string {
	total := len(entries) + omitted
	var summary strings.Builder
	if total > 0 {
		summary.WriteString(bounded(lead, definition.MaxSummaryLength-len(omission(total))))
	} else {
		summary.WriteString(bounded(lead, definition.MaxSummaryLength))
	}
	for position, entry := range entries {
		// Room is kept for the sentence that counts the omitted entries
		// unless this is the last entry and none is omitted.
		reserved := 0
		if position < len(entries)-1 || omitted > 0 {
			reserved = len(omission(total))
		}
		if summary.Len()+len(entry)+reserved > definition.MaxSummaryLength {
			omitted += len(entries) - position
			break
		}
		summary.WriteString(entry)
	}
	if omitted > 0 {
		summary.WriteString(omission(omitted))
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

// bounded cuts text to at most limit runes, marking the cut with "...".
func bounded(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-3]) + "..."
	}
	return text
}

// mappingDiagnostic renders only approved structured reasons and validated
// commit identifiers, never error bodies or arbitrary provider response text.
// The fallback also explains unusable mappings from older adapters.
func mappingDiagnostic(mapping githubapi.CITargetMapping) string {
	if len(mapping.Failures) == 0 && (mapping.State == "verified" || mapping.State == "head_only") {
		return ""
	}
	state := "unknown"
	switch mapping.State {
	case "verified", "head_only", "unavailable", "stale", "conflicting":
		state = mapping.State
	}
	code, description := "mapping_unverified", "test-merge provenance could not be verified"
	reasons := map[string]string{
		"insufficient_permissions": "test-merge verification lacks read permissions",
		"rate_limited":             "test-merge verification is rate limited",
		"transient":                "test-merge verification read is temporarily unavailable",
		"inaccessible":             "test-merge verification resource is inaccessible",
		"inconsistent_response":    "test-merge verification response is inconsistent",
		"merge_parents_mismatch":   "test-merge commit identity or ordered parents do not match",
		"base_ancestry_mismatch":   "test-merge base is not an ancestor of the current base tip",
		"ancestry_unavailable":     "test-merge base ancestry proof is unavailable",
		"ancestry_malformed":       "test-merge base ancestry evidence is malformed",
		"mapping_changed":          "PR or base mapping changed during verification",
		"pull_request_not_open":    "PR is no longer open and unmerged",
		"mergeability_pending":     "PR mergeability is pending",
		"test_merge_unavailable":   "PR test merge is not available",
	}
	for _, failure := range mapping.Failures {
		if failure.Operation == "test_merge_mapping" {
			if reason, known := reasons[failure.Code]; known {
				code, description = failure.Code, reason
				break
			}
		}
	}
	diagnostic := fmt.Sprintf("CI mapping %s/%s: %s", state, code, description)
	for _, commit := range []struct{ name, sha string }{
		{"head", mapping.ReviewedHead}, {"base", mapping.BaseSHA},
		{"test_merge", mapping.TestMergeSHA}, {"test_merge_base", mapping.TestMergeBaseSHA},
	} {
		if len(commit.sha) == 40 && strings.Trim(commit.sha, "0123456789abcdefABCDEF") == "" {
			diagnostic += " " + commit.name + "=" + commit.sha
		}
	}
	return diagnostic
}
