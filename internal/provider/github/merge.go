package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

// mergeableBehind is GitHub's mergeable_state of a Pull Request whose head
// branch is behind its base branch.
const mergeableBehind = "behind"

// evaluateMerge evaluates an activation of the github_merge Stage stage
// (M7-Q25, Q26): with the Developer App, it merges the head that the
// Attempt's latest review_approved declaration verified, passing it to
// GitHub as the expected head, and deletes the head branch.
//
// It first verifies the Change Proposal as a github_checks evaluation does:
// a Pull Request that was replaced, closed, retargeted, or given another
// head branch, or whose head moved since the approval, hands off with cause
// CHANGE_PROPOSAL_CHANGED. A Pull Request that was merged at the approved
// head, as an earlier poll whose result was lost merged it, is merged. It
// then waits, polling, until GitHub has computed the Pull Request's
// mergeability; one that conflicts, or that is behind a base branch that
// requires up-to-date branches, is conflicted. Otherwise it merges.
//
// An Attempt without a review_approved declaration, a merge that GitHub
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
	if request.Approved == "" {
		return evaluation.handOff(repository.HandoffMergeRefused,
			fmt.Sprintf("The Attempt has no review_approved declaration whose approved head the Stage %s would merge.", stage.Name()))
	}
	subject, err := DecodeSubject(request.WorkItem.Subject)
	if err != nil {
		return evaluation.handOff(repository.HandoffMergeRefused, "The Subject of the Work Item is not a GitHub Issue.")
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
	target, github := subject.Repository, provider.config.GitHub
	credential, err := provider.credential(ctx, target)
	if err != nil {
		return evaluation.wait("the credential of the Developer App", err)
	}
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
		return provider.deleteMerged(ctx, evaluation.at(approved), credential, target, association)
	}
	if changed := changedProposal(association, *pullRequest); changed != "" {
		return evaluation.handOff(repository.HandoffChangeProposalChanged, changed)
	}
	if head != approved {
		return evaluation.handOff(repository.HandoffChangeProposalChanged,
			fmt.Sprintf("The head of %s moved from %s, which the Reviewer approved, to %s.", number, approved, Sanitize(head)))
	}
	evaluation = evaluation.at(approved)
	switch {
	case pullRequest.Mergeable == nil:
		return evaluation.wait("", nil)
	case !*pullRequest.Mergeable:
		return evaluation.decide(mergeOutcomeConflicted, fmt.Sprintf("%s at %s conflicts with %s: merge %s into %s and resolve the conflicts.",
			number, approved, Sanitize(association.BaseRef), Sanitize(association.BaseRef), Sanitize(association.HeadRef)))
	case pullRequest.MergeableState == mergeableBehind:
		inventory := github.DiscoverRequiredCI(ctx, credential, target.Owner, target.Name, association.BaseRef)
		if len(inventory.Failures) > 0 {
			return evaluation.wait("the branch protection of "+Sanitize(association.BaseRef), errors.New("the read of the branch protection was unavailable"))
		}
		if inventory.UpToDate {
			return evaluation.decide(mergeOutcomeConflicted, fmt.Sprintf("%s at %s is behind %s, which requires branches to be up to date before merging: merge %s into %s.",
				number, approved, Sanitize(association.BaseRef), Sanitize(association.BaseRef), Sanitize(association.HeadRef)))
		}
	}
	method := Merge(stage).Method
	if _, err := github.MergePullRequest(ctx, credential, target.Owner, target.Name, int(association.Number), approved, method); err != nil {
		return evaluation.refused(number, err)
	}
	return provider.deleteMerged(ctx, evaluation, credential, target, association)
}

// deleteMerged deletes the head branch of the merged Change Proposal and
// decides merged. A deletion that failed for now waits for the next poll,
// which finds the Pull Request merged and deletes the branch again; once the
// deadline has passed, or for a deletion that GitHub refused, merged is
// decided with the branch kept, which its summary says.
func (provider *Integration) deleteMerged(ctx context.Context, evaluation mergeEvaluation, credential string, target Repository, association PullRequest) integration.Evaluation {
	branch := Sanitize(association.HeadRef)
	summary := fmt.Sprintf("Merged Pull Request #%d at %s into %s by %s and deleted its head branch %s.",
		association.Number, evaluation.head, Sanitize(association.BaseRef), Merge(evaluation.stage).Method, branch)
	err := provider.config.GitHub.DeleteBranch(ctx, credential, target.Owner, target.Name, association.HeadRef)
	switch {
	case err == nil || githubapi.BranchMissing(err):
	case retryable(err) && evaluation.request.Now().Before(evaluation.request.Deadline):
		return evaluation.wait("", fmt.Errorf("delete the head branch %s: %w", branch, err))
	default:
		summary = fmt.Sprintf("Merged Pull Request #%d at %s into %s by %s; its head branch %s could not be deleted.",
			association.Number, evaluation.head, Sanitize(association.BaseRef), Merge(evaluation.stage).Method, branch)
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
	case errors.As(err, &apiError):
		return apiError.StatusCode >= http.StatusInternalServerError
	}
	return !githubapi.ExtractSafeErrorMetadata(err).Permanent
}

// mergeEvaluation builds the evaluation of a github_merge activation: on
// the head the activation recorded until a read verified the approved head.
type mergeEvaluation struct {
	request  integration.EvaluationRequest
	stage    definition.Stage
	head     string
	headRead bool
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
	request := evaluation.request
	if !request.Now().Before(request.Deadline) {
		detail := fmt.Sprintf("GitHub did not compute whether the Change Proposal can merge within %s.", evaluation.stage.Deadline())
		if unavailable != "" {
			detail = fmt.Sprintf("The Change Proposal could not be merged within %s: the read of %s was unavailable.", evaluation.stage.Deadline(), unavailable)
		}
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
// cause MERGE_REFUSED and GitHub's message; a base branch that moved during
// the merge, or any failure for now, waits for the next poll, which finds
// the Pull Request merged if the merge happened after all.
func (evaluation mergeEvaluation) refused(number string, err error) integration.Evaluation {
	var permission *githubapi.PermissionError
	var apiError *githubapi.APIError
	switch {
	case errors.As(err, &permission) && permission.APIError != nil && permission.StatusCode == http.StatusForbidden:
		return evaluation.handOff(repository.HandoffMergeRefused,
			fmt.Sprintf("GitHub denied the Developer App permission to merge %s: %s", number, Sanitize(permission.Message)))
	case retryable(err), errors.As(err, &apiError) && apiError.StatusCode == http.StatusMethodNotAllowed &&
		strings.Contains(strings.ToLower(apiError.Message), "base branch was modified"):
		return evaluation.wait("the merge of "+number, err)
	case errors.As(err, &apiError) && apiError.StatusCode == http.StatusConflict:
		return evaluation.handOff(repository.HandoffChangeProposalChanged,
			fmt.Sprintf("GitHub refused to merge %s at %s, which the Reviewer approved: its head moved.", number, evaluation.head))
	case errors.As(err, &apiError):
		return evaluation.handOff(repository.HandoffMergeRefused, fmt.Sprintf("GitHub refused to merge %s: %s", number, Sanitize(apiError.Message)))
	}
	return evaluation.handOff(repository.HandoffMergeRefused, fmt.Sprintf("GitHub refused to merge %s.", number))
}
