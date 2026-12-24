package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// The outcomes of a github_merge Stage (M7-Q25).
const (
	mergeOutcomeMerged     = "merged"
	mergeOutcomeConflicted = "conflicted"
)

// evaluateMerge evaluates an activation of the github_merge Stage stage
// (M7-Q25, Q26): with the Developer App, it merges the head that the
// Work Item's latest review_approved declaration verified, passing it to
// GitHub as the expected head, and deletes the head branch.
//
// It first verifies the Change Proposal as a github_checks evaluation does:
// a Pull Request that was replaced, closed, retargeted, or given another
// head branch, or whose head moved since the approval, hands off with cause
// CHANGE_PROPOSAL_CHANGED. A Pull Request that was merged at the approved
// head, as an earlier poll whose result was lost merged it, is merged, and one that
// was merged at another head ends the Work Item without an outcome
// (integration.Evaluation.Merged), unless the Workflow keeps it open. It
// then waits, polling, until GitHub has computed the Pull Request's
// mergeability; one that conflicts is conflicted, and so is one that the
// comparison of its base branch with the approved head finds behind a base
// branch that requires up-to-date branches. A comparison or policy read
// that can never succeed hands off with MERGE_REFUSED. Otherwise it merges.
//
// It reads the Work Item's Issue first. For an Issue that is closed, which
// the merge of a Change Proposal that references it closes, it merges
// nothing and ends the Work Item (integration.Evaluation.SubjectClosed):
// after merged, for a Pull Request already merged at the approved head,
// whose head branch it deletes, and otherwise, once no read is left to
// retry, without an outcome, so the Attempt is cancelled.
//
// A Work Item without a review_approved declaration, a merge that GitHub
// refused or for which it denied the Developer App permission, and a merge
// that can never be tried hand off with cause MERGE_REFUSED. A read or merge
// that failed for now waits for the next poll, and a deadline that passes
// while it waits hands off with cause MERGE_TIMED_OUT.
func (provider *Integration) evaluateMerge(ctx context.Context, request integration.EvaluationRequest, stage definition.Stage) integration.Evaluation {
	evaluation := mergeEvaluation{request: request, stage: stage}
	if request.Unread != 0 {
		unread := "the Change Proposal"
		if request.Unread == integration.UnreadDefinitionSnapshot {
			unread = unreadRead(request.Unread)
		}
		return evaluation.wait(unread, nil)
	}
	subject, err := inRepository(request.WorkItem)
	if err != nil {
		return evaluation.handOff(repository.HandoffMergeRefused, "The Work Item has no GitHub repository.")
	}
	target := subject.Repository
	credential, err := provider.credential(ctx, target)
	if err != nil {
		return evaluation.wait("the credential of the Developer App", err)
	}
	evaluation.closed, err = provider.issueClosed(ctx, credential, evaluation.request)
	if err != nil {
		return evaluation.wait(fmt.Sprintf("Issue #%d", subject.Issue.Number), err)
	}
	decided := provider.merge(ctx, evaluation, subject, credential)
	if !evaluation.closed && !decided.SubjectClosed {
		return decided
	}
	// The closed Issue ends the Work Item (Evaluation.SubjectClosed): after
	// merged, which its merge may have caused, or, once nothing is left to
	// wait for, without an outcome, so the Attempt is cancelled.
	switch {
	case decided.Outcome == mergeOutcomeMerged:
		decided.SubjectClosed = true
		return decided
	case !decided.NextPoll.IsZero():
		return decided
	}
	return integration.Evaluation{Head: decided.Head, Started: decided.Started, State: decided.State, HeadRead: decided.HeadRead, Failure: decided.Failure, SubjectClosed: true, Merged: decided.Merged}
}

// issueClosed reads whether the Linked Issue of the request's Work Item, if it
// has one, is closed, and not only waits for its reopening
// (EvaluationRequest.Reopened).
func (provider *Integration) issueClosed(ctx context.Context, credential string, request integration.EvaluationRequest) (bool, error) {
	if request.Reopened || !linked(request.WorkItem) {
		return false, nil
	}
	subject := request.WorkItem
	target := subject.Repository
	issue, err := provider.config.GitHub.GetIssue(ctx, credential, target.Owner, target.Name, int(subject.Issue.Number))
	if err == nil && issue.ID != subject.Issue.ID {
		err = fmt.Errorf("issue #%d is no longer the Issue %d", subject.Issue.Number, subject.Issue.ID)
	}
	return issue.State != "open", err
}

// merge is the evaluation of evaluateMerge once it read the Issue. For a
// closed Issue, it merges nothing: it decides merged only for a Pull
// Request already merged at the approved head, deleting its head branch.
// It reads the Issue again right before it merges, and merges nothing for
// an Issue that closed since (Evaluation.SubjectClosed).
func (provider *Integration) merge(ctx context.Context, evaluation mergeEvaluation, subject integration.WorkItemReference, credential string) integration.Evaluation {
	request, stage, target := evaluation.request, evaluation.stage, subject.Repository
	if request.Approved == "" {
		return evaluation.handOff(repository.HandoffMergeRefused,
			fmt.Sprintf("The Work Item has no review_approved declaration that a later review declaration did not supersede, so the Stage %s has no approved head to merge.", stage.Name()))
	}
	if len(request.ChangeProposal) == 0 {
		return evaluation.handOff(repository.HandoffChangeProposalChanged, "The Work Item has no Change Proposal to merge.")
	}
	association, err := DecodePullRequest(request.ChangeProposal)
	if err != nil {
		return evaluation.handOff(repository.HandoffMergeRefused, "The Change Proposal of the Work Item is not a GitHub Pull Request.")
	}
	if association.HeadRef == "" || association.BaseRef == "" || association.BaseRepositoryID <= 0 {
		return evaluation.handOff(repository.HandoffMergeRefused, "The Change Proposal of the Work Item records no branches to verify it against.")
	}
	github := provider.config.GitHub
	number := fmt.Sprintf("Pull Request #%d", association.Number)
	pullRequest, err := readPullRequest(ctx, github, credential, target, association)
	if err != nil {
		return evaluation.wait(number, err)
	}
	if pullRequest == nil {
		return evaluation.handOff(repository.HandoffChangeProposalChanged, fmt.Sprintf("%s was replaced by another Pull Request.", number))
	}
	approved, head := request.Approved, pullRequest.Head.SHA
	// A merge whose result an earlier poll lost left the Pull Request
	// merged at the approved head, as the Change Proposal it still is.
	unmerged := *pullRequest
	unmerged.Merged, unmerged.State = false, "open"
	if pullRequest.Merged && head == approved && changedProposal(association, unmerged) == "" {
		return provider.deleteMerged(ctx, evaluation.at(approved), credential, target, association, false)
	}
	if pullRequest.Merged && request.Definition.ClosesOnMerge() {
		ended := evaluation.base()
		ended.Merged = true
		return ended
	}
	if changed := changedProposal(association, *pullRequest); changed != "" {
		return evaluation.handOff(repository.HandoffChangeProposalChanged, changed)
	}
	if head != approved {
		return evaluation.handOff(repository.HandoffChangeProposalChanged,
			fmt.Sprintf("The head of %s moved from %s, which the Reviewer approved, to %s.", number, approved, Sanitize(head)))
	}
	evaluation = evaluation.at(approved)
	if evaluation.closed {
		return evaluation.base()
	}
	switch {
	case pullRequest.Mergeable == nil:
		return evaluation.wait("", nil)
	case !*pullRequest.Mergeable:
		return evaluation.decide(mergeOutcomeConflicted, fmt.Sprintf("%s at %s conflicts with %s: merge %s into %s and resolve the conflicts.",
			number, approved, Sanitize(association.BaseRef), Sanitize(association.BaseRef), Sanitize(association.HeadRef)))
	}
	// Behind is decided from the base branch and the approved head
	// themselves, whatever mergeable_state says: GitHub may report blocked,
	// or merge past a strict policy that a bypass covers. A behind head on a
	// base that requires up-to-date branches is conflicted. A comparison or
	// policy read that failed for now waits for the next poll, and one that
	// can never succeed hands off with MERGE_REFUSED (M7-Q25).
	base := Sanitize(association.BaseRef)
	behind, err := github.CommitsBehind(ctx, credential, target.Owner, target.Name, association.BaseRef, approved)
	switch {
	case err != nil && retryable(err):
		return evaluation.wait(fmt.Sprintf("the comparison of %s with %s", number, base), err)
	case err != nil:
		return evaluation.handOff(repository.HandoffMergeRefused,
			fmt.Sprintf("The comparison of %s at %s with %s, which tells whether it is behind, can never be read: %s", number, approved, base, refusal(err)))
	}
	if behind > 0 {
		inventory := github.DiscoverRequiredCI(ctx, credential, target.Owner, target.Name, target.ID, association.BaseRef)
		// A read that found the requirement decides, whatever another
		// read of the policy failed with.
		if inventory.UpToDate {
			return evaluation.decide(mergeOutcomeConflicted, behindSummary(number, approved, association))
		}
		failures := make([]error, 0, len(inventory.Failures))
		for _, failure := range inventory.Failures {
			failures = append(failures, failure.Err)
		}
		// A read that failed for now may yet find the requirement, so the
		// policy is unreadable for good only when no failure may pass.
		passing := slices.ContainsFunc(failures, func(err error) bool { return err == nil || retryable(err) })
		switch {
		case len(failures) > 0 && !passing:
			return evaluation.handOff(repository.HandoffMergeRefused,
				fmt.Sprintf("%s at %s is behind %s, whose branch policy can never be read, so whether it requires branches to be up to date is unknown: %s",
					number, approved, base, refusal(failures[0])))
		case len(failures) > 0:
			// A deadline names a refusal for good beside the failure for
			// now that kept the Stage waiting.
			detail := fmt.Sprintf("The Change Proposal could not be merged within %s: the read of the branch policy of %s was unavailable", evaluation.stage.Deadline(), base)
			for index, failure := range inventory.Failures {
				if err := failures[index]; err != nil && !retryable(err) {
					detail += fmt.Sprintf("; %s to the read of %s", refusal(err), policyRead(failure.Operation))
				}
			}
			return evaluation.waitOr(detail+".", errors.Join(failures...))
		}
	}
	closed, err := provider.issueClosed(ctx, credential, evaluation.request)
	if err != nil {
		return evaluation.wait(fmt.Sprintf("Issue #%d", subject.Issue.Number), err)
	}
	if closed {
		ended := evaluation.base()
		ended.SubjectClosed = true
		return ended
	}
	method := Merge(stage).Method
	if _, err := github.MergePullRequest(ctx, credential, target.Owner, target.Name, int(association.Number), approved, method); err != nil {
		return evaluation.refused(number, association, err)
	}
	return provider.deleteMerged(ctx, evaluation, credential, target, association, true)
}

// deleteMerged deletes the head branch of the merged Change Proposal and
// decides merged. A deletion that failed for now waits for the next poll,
// which finds the Pull Request merged and deletes the branch again; once the
// deadline has passed, or for a deletion that GitHub refused, merged is
// decided with the branch kept, which its summary says.
func (provider *Integration) deleteMerged(ctx context.Context, evaluation mergeEvaluation, credential string, target Repository, association PullRequest, merged bool) integration.Evaluation {
	branch := Sanitize(association.HeadRef)
	// A Pull Request found merged, by a human or by a merge whose result
	// an earlier poll lost, was merged by a method that is not known here.
	what := fmt.Sprintf("Pull Request #%d was merged at %s into %s", association.Number, evaluation.head, Sanitize(association.BaseRef))
	if merged {
		what = fmt.Sprintf("Merged Pull Request #%d at %s into %s by %s", association.Number, evaluation.head, Sanitize(association.BaseRef), Merge(evaluation.stage).Method)
	}
	summary := fmt.Sprintf("%s and its head branch %s was deleted.", what, branch)
	err := provider.config.GitHub.DeleteBranch(ctx, credential, target.Owner, target.Name, association.HeadRef)
	switch {
	case err == nil || githubapi.BranchMissing(err):
	case retryable(err) && evaluation.request.Now().Before(evaluation.request.Deadline):
		return evaluation.wait("", fmt.Errorf("delete the head branch %s: %w", branch, err))
	default:
		summary = fmt.Sprintf("%s; its head branch %s could not be deleted.", what, branch)
		decided := evaluation.decide(mergeOutcomeMerged, summary)
		decided.Warning = fmt.Sprintf("GitHub refused to delete the head branch %s of the merged Pull Request #%d: %v", branch, association.Number, err)
		return decided
	}
	return evaluation.decide(mergeOutcomeMerged, summary)
}

// retryable reports a GitHub failure that a later try may not meet: a
// rejected credential, which a new one may cure, a transient failure, a
// rate limit, or a response that did not decode, but no other answer of
// GitHub's to the request and no failure that lasts, such as an invalid
// request or an App that is not installed.
func retryable(err error) bool {
	var permission *githubapi.PermissionError
	var apiError *githubapi.APIError
	switch {
	case errors.As(err, &permission):
		return permission.APIError != nil && permission.StatusCode == http.StatusUnauthorized
	case githubapi.ExtractSafeErrorMetadata(err).Transient:
		return true
	case errors.As(err, &apiError):
		return false
	}
	return !githubapi.ExtractSafeErrorMetadata(err).Permanent
}

// policyRead names the read of a branch policy that operation, as
// DiscoverRequiredCI reports it, made.
func policyRead(operation string) string {
	switch operation {
	case "classic":
		return "its classic protection"
	case "effective_rules":
		return "its rulesets"
	}
	return "its policy"
}

// refusal describes a failure for a Handoff detail: GitHub's status and
// sanitized message when GitHub answered, and otherwise the failure's
// sanitized text, such as of a configuration that cannot be used.
func refusal(err error) string {
	var permission *githubapi.PermissionError
	var rateLimit *githubapi.RateLimitError
	var apiError *githubapi.APIError
	switch {
	case errors.As(err, &permission) && permission.APIError != nil:
		apiError = permission.APIError
	case errors.As(err, &rateLimit) && rateLimit.APIError != nil:
		apiError = rateLimit.APIError
	case errors.As(err, &apiError):
	default:
		return Sanitize(err.Error())
	}
	return fmt.Sprintf("GitHub answered HTTP %d %s", apiError.StatusCode, Sanitize(apiError.Message))
}

// mergeRaces are the messages of GitHub's 405 refusals of a merge that a
// later read may explain: the Pull Request became unmergeable after the
// read that found it mergeable, its base branch moved during the merge, or
// another merge of it is in progress and may land. A refusal that persists,
// such as "not mergeable" while mergeable keeps reading true, polls until
// the deadline hands off with MERGE_TIMED_OUT.
var mergeRaces = []string{"not mergeable", "base branch was modified", "merge already in progress"}

// raced reports a 405 refusal of a merge that a later read may explain
// (mergeRaces): the next poll reads the mergeability again and decides
// conflicted, or merges.
func raced(apiError *githubapi.APIError) bool {
	return refusedWith(apiError, mergeRaces...)
}

// outOfDate reports GitHub's 405 refusal of a merge whose head is behind a
// base branch that requires up-to-date branches: GitHub's own statement,
// whatever mergeable_state it reported, such as blocked for a base with
// another unmet requirement.
func outOfDate(apiError *githubapi.APIError) bool {
	return refusedWith(apiError, "head branch is out of date")
}

// refusedWith reports a 405 refusal of a merge whose message contains one
// of messages, compared without case.
func refusedWith(apiError *githubapi.APIError, messages ...string) bool {
	message := strings.ToLower(apiError.Message)
	return apiError.StatusCode == http.StatusMethodNotAllowed &&
		slices.ContainsFunc(messages, func(race string) bool { return strings.Contains(message, race) })
}

// behindSummary is the summary of conflicted for the Pull Request number at
// head, behind a base branch that requires up-to-date branches.
func behindSummary(number, head string, association PullRequest) string {
	return fmt.Sprintf("%s at %s is behind %s, which requires branches to be up to date before merging: merge %s into %s.",
		number, head, Sanitize(association.BaseRef), Sanitize(association.BaseRef), Sanitize(association.HeadRef))
}

// mergeEvaluation builds the evaluation of a github_merge activation: on
// the head the activation recorded until a read verified the approved head.
type mergeEvaluation struct {
	request  integration.EvaluationRequest
	stage    definition.Stage
	head     string
	headRead bool
	// closed marks an evaluation that read the Work Item's Issue closed.
	closed bool
}

// at is the evaluation once a read found the Pull Request at the approved
// head.
func (evaluation mergeEvaluation) at(head string) mergeEvaluation {
	evaluation.head, evaluation.headRead = head, true
	return evaluation
}

// base is the evaluation that the activation records.
func (evaluation mergeEvaluation) base() integration.Evaluation {
	head := evaluation.request.Head
	if evaluation.headRead {
		head = evaluation.head
	}
	return integration.Evaluation{Head: head, Started: evaluation.request.Started, State: evaluation.request.State, HeadRead: evaluation.headRead}
}

// handOff hands the Attempt off with cause.
func (evaluation mergeEvaluation) handOff(cause repository.HandoffCause, detail string) integration.Evaluation {
	decided := evaluation.base()
	decided.Handoff = &integration.Handoff{Cause: cause, Detail: detail}
	return decided
}

// decide decides outcome with summary.
func (evaluation mergeEvaluation) decide(outcome, summary string) integration.Evaluation {
	decided := evaluation.base()
	decided.Verdict, decided.Outcome, decided.Summary = outcome, outcome, bounded(summary, definition.MaxSummaryLength)
	return decided
}

// wait waits for the next poll after a poll that decided nothing, because
// GitHub has not yet computed the mergeability or because the read of what
// unavailable names failed with failure; once the deadline has passed, it
// hands off with cause MERGE_TIMED_OUT.
func (evaluation mergeEvaluation) wait(unavailable string, failure error) integration.Evaluation {
	detail := fmt.Sprintf("GitHub did not compute whether the Change Proposal can merge within %s.", evaluation.stage.Deadline())
	if unavailable != "" {
		detail = fmt.Sprintf("The Change Proposal could not be merged within %s: the read of %s was unavailable.", evaluation.stage.Deadline(), unavailable)
	}
	return evaluation.waitOr(detail, failure)
}

// waitOr waits for the next poll, or, once the deadline has passed, hands
// off with cause MERGE_TIMED_OUT and detail.
func (evaluation mergeEvaluation) waitOr(detail string, failure error) integration.Evaluation {
	request := evaluation.request
	if !request.Now().Before(request.Deadline) {
		decided := evaluation.handOff(repository.HandoffMergeTimedOut, detail)
		decided.Failure = failure
		return decided
	}
	waiting := evaluation.base()
	waiting.NextPoll, waiting.Failure = NextPoll(request.Now(), request.Deadline), failure
	return waiting
}

// refused is the evaluation of a merge of the Pull Request number that
// GitHub did not perform: a head that moved since the read hands off with
// cause CHANGE_PROPOSAL_CHANGED; a denied permission or a refusal, with
// cause MERGE_REFUSED and GitHub's message. A refusal because the head is
// behind a base that requires up-to-date branches decides conflicted
// (outOfDate). A refusal that a later read may
// explain (raced), such as a conflict or a head behind its base that arose
// after the read, or any failure for now, waits for the next poll, which
// decides conflicted, merges, or finds the Pull Request merged if the merge
// happened after all.
func (evaluation mergeEvaluation) refused(number string, association PullRequest, err error) integration.Evaluation {
	var permission *githubapi.PermissionError
	var apiError *githubapi.APIError
	switch {
	case errors.As(err, &permission) && permission.APIError != nil && permission.StatusCode == http.StatusForbidden:
		return evaluation.handOff(repository.HandoffMergeRefused,
			fmt.Sprintf("GitHub denied the Developer App permission to merge %s: %s", number, Sanitize(permission.Message)))
	case retryable(err):
		return evaluation.wait("the merge of "+number, err)
	case errors.As(err, &apiError) && raced(apiError):
		return evaluation.waitOr(fmt.Sprintf("The Change Proposal could not be merged within %s: GitHub kept refusing the merge of %s (%s).",
			evaluation.stage.Deadline(), number, Sanitize(apiError.Message)), err)
	case errors.As(err, &apiError) && outOfDate(apiError):
		return evaluation.decide(mergeOutcomeConflicted, behindSummary(number, evaluation.head, association))
	case errors.As(err, &apiError) && apiError.StatusCode == http.StatusConflict:
		return evaluation.handOff(repository.HandoffChangeProposalChanged,
			fmt.Sprintf("GitHub refused to merge %s at %s, which the Reviewer approved: its head moved.", number, evaluation.head))
	case errors.As(err, &apiError):
		return evaluation.handOff(repository.HandoffMergeRefused, fmt.Sprintf("GitHub refused to merge %s: %s", number, Sanitize(apiError.Message)))
	}
	return evaluation.handOff(repository.HandoffMergeRefused, fmt.Sprintf("%s could not be merged: %s", number, refusal(err)))
}
