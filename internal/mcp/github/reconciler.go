package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/uuidtext"
	"github.com/jozala/omnigrex/internal/workspace"
)

// ErrMutationReconciliationDependency reports that an external read needed
// to reconcile a mutation failed; retrying may resolve it.
var ErrMutationReconciliationDependency = errors.New("mutation reconciliation dependency failed")

// PublicationReconciler is the read-only publication artifact seam used during recovery.
type PublicationReconciler interface {
	ReconcilePublication(context.Context, workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error)
}

var _ PublicationReconciler = (*workspace.Lifecycle)(nil)

// reconcileMutation finds the exact GitHub or Git artifact of one reserved
// GitHub tool mutation from durable reservation data, without repeating it.
func (reconciler *Provider) reconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	reconciliation, mutation, ok := recoveredInvocation(invocation.Scope, invocation.Ports, reservation)
	if !ok || !validReconciliation(reconciler.policies, reconciliation, mutation) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: reconciliation.WorkflowID, AgentParticipantID: reconciliation.Turn.AgentParticipantID, OperationID: mutation.ID,
	})
	if err != nil {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}

	switch mutation.ToolName {
	case mcp.ToolRefreshDefaultBranch:
		if mutation.State == mcp.MutationSucceeded {
			return reconcileSucceededDefaultBranch(reconciliation, mutation)
		}
		// Local installation has no externally discoverable receipt. A partial
		// ref or pack is not fresh observation evidence; never refetch or bind
		// an interrupted operation to a newer base during recovery.
		return unresolvedReconciliation(), nil
	case mcp.ToolPublishChanges:
		return reconciler.reconcilePublication(ctx, reconciliation, mutation)
	case mcp.ToolOpenPR:
		return reconciler.reconcileOpenPullRequest(ctx, reconciliation, mutation, marker)
	case mcp.ToolCommentOnIssue:
		return reconciler.reconcileComment(ctx, reconciliation, mutation, marker, false)
	case mcp.ToolCommentOnPullRequest:
		return reconciler.reconcileComment(ctx, reconciliation, mutation, marker, true)
	case mcp.ToolSubmitReview:
		return reconciler.reconcileReview(ctx, reconciliation, mutation, marker)
	case mcp.ToolRequestReview:
		return reconciler.reconcileRequestReview(ctx, reconciliation, mutation, marker)
	default:
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
}

func (reconciler *Provider) reconcilePublication(ctx context.Context, reconciliation reconciliationScope, mutation recoveredMutation) (mcp.MutationReconciliation, error) {
	branch, ok := exactBranchResource(mutation.ExternalResourceID, reconciliation.Repository.ID)
	if !ok || mutation.ExternalService != "git" || !validRevision(mutation.ExpectedSHA) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	credential, err := reconciler.recoveryCredential(ctx, reconciliation.Role, mcp.ToolPublishChanges, reconciliation.Repository)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	expectedOldHead := ""
	if proposal := reconciliation.ChangeProposal; proposal != nil && proposal.HeadRef == branch && exactTurnExpectedHead(reconciliation, mutation) {
		expectedOldHead = mutation.ExpectedSHA
	}
	repositoryURL, err := reconciler.remoteBase.RepositoryURL(reconciliation.Repository.Owner, reconciliation.Repository.Name)
	if err != nil {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	observed, err := reconciler.publications.ReconcilePublication(ctx, workspace.PublicationReconciliation{
		AssignmentID:  reconciliation.Turn.AgentParticipantID,
		RepositoryURL: repositoryURL,
		Credential:    credential, BaseRevision: mutation.ExpectedSHA, ExpectedOldHead: expectedOldHead,
		ProposedRevision:   mutation.ProposedSHA,
		HistoryPublication: mutation.HistoryPublication,
		Branch:             branch, OperationID: mutation.ID,
	})
	if err != nil {
		return mcp.MutationReconciliation{}, dependencyError("reconcile publication")
	}
	switch observed.Outcome {
	case workspace.PublicationReconciliationFound:
		if !validRevision(observed.Head) || observed.Head == mutation.ExpectedSHA ||
			mutation.HistoryPublication && (mutation.ProposedSHA == "" || observed.Head != mutation.ProposedSHA) {
			return unresolvedReconciliation(), nil
		}
		result, err := json.Marshal(struct {
			Head    string `json:"head"`
			Branch  string `json:"branch"`
			Changed bool   `json:"changed"`
		}{observed.Head, branch, true})
		if err != nil {
			return mcp.MutationReconciliation{}, dependencyError("encode publication result")
		}
		return foundReconciliation(result), nil
	case workspace.PublicationReconciliationAbsent:
		if observed.Head != "" && observed.Head != mutation.ExpectedSHA {
			return unresolvedReconciliation(), nil
		}
		return unresolvedReconciliation(), nil
	case workspace.PublicationReconciliationUnknown:
		return unresolvedReconciliation(), nil
	default:
		return unresolvedReconciliation(), nil
	}
}

func (reconciler *Provider) reconcileOpenPullRequest(ctx context.Context, reconciliation reconciliationScope, mutation recoveredMutation, marker string) (mcp.MutationReconciliation, error) {
	branch, base, ok := exactOpenPullRequestResource(mutation.ExternalResourceID, reconciliation.Repository.ID)
	if !ok || mutation.ExternalService != "github" || !exactTurnExpectedHead(reconciliation, mutation) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	var request struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if !decodePersistedRequest(mutation.Request, &request) || strings.TrimSpace(request.Title) == "" {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	if proposal := reconciliation.ChangeProposal; proposal != nil &&
		(proposal.HeadRef != branch || proposal.BaseRef != base) {
		return unresolvedReconciliation(), nil
	}
	credential, err := reconciler.recoveryCredential(ctx, reconciliation.Role, mcp.ToolOpenPR, reconciliation.Repository)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	pullRequests, err := reconciler.github.ListPullRequests(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, githubapi.ListPullRequestsRequest{Head: branch, Base: base})
	if err != nil {
		return mcp.MutationReconciliation{}, dependencyError("list Pull Requests")
	}
	expectedBody := githubapi.JoinBodyParts(request.Body, fmt.Sprintf("Closes #%d", reconciliation.Issue.Number), marker)
	matches := make([]githubapi.PullRequest, 0, 1)
	conflict := false
	for _, pullRequest := range pullRequests {
		marked := hasExactOperationMarker(pullRequest.Body, reconciliation.WorkflowID, reconciliation.Turn.AgentParticipantID, mutation.ID)
		if !marked {
			continue
		}
		if pullRequest.Head.Ref != branch || pullRequest.Title != request.Title || pullRequest.Body != expectedBody ||
			pullRequest.Base.Ref != base || reconciliation.ChangeProposal != nil &&
			(pullRequest.ID != reconciliation.ChangeProposal.PullRequestID || int64(pullRequest.Number) != reconciliation.ChangeProposal.PullRequestNumber) {
			conflict = true
			continue
		}
		matches = append(matches, pullRequest)
	}
	if len(matches) == 1 && !conflict {
		matched := matches[0]
		matched.Head.SHA = mutation.ExpectedSHA
		result, err := encodePullRequestResult(matched, RepositoryScope{ID: reconciliation.Repository.ID, Owner: reconciliation.Repository.Owner, Name: reconciliation.Repository.Name})
		if err != nil {
			return unresolvedReconciliation(), nil
		}
		return foundReconciliation(result), nil
	}
	if len(matches) == 0 && !conflict {
		return unresolvedReconciliation(), nil
	}
	return unresolvedReconciliation(), nil
}

func (reconciler *Provider) reconcileComment(ctx context.Context, reconciliation reconciliationScope, mutation recoveredMutation, marker string, pullRequestComment bool) (mcp.MutationReconciliation, error) {
	var request struct {
		Body      string `json:"body"`
		Signature string `json:"signature"`
	}
	if mutation.ExternalService != "github" || !decodePersistedRequest(mutation.Request, &request) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	// Reconstruct the exact published body from the reservation. Reservations
	// without a persisted signature predate signatures and stay unsigned.
	expectedBody := githubapi.JoinBodyParts(request.Body, marker)
	if request.Signature != "" {
		expectedBody = githubapi.JoinBodyParts(githubapi.AppendSignature(request.Body, request.Signature), marker)
	}
	number := int(reconciliation.Issue.Number)
	expectedResourceID := reconciliation.Issue.ID
	if pullRequestComment {
		if reconciliation.ChangeProposal == nil || !exactTurnExpectedHead(reconciliation, mutation) {
			return unresolvedReconciliation(), nil
		}
		number = int(reconciliation.ChangeProposal.PullRequestNumber)
		expectedResourceID = reconciliation.ChangeProposal.PullRequestID
	}
	if !exactNumericResource(mutation.ExternalResourceID, reconciliation.Repository.ID, expectedResourceID) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	credential, err := reconciler.recoveryCredential(ctx, reconciliation.Role, mutation.ToolName, reconciliation.Repository)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	comments, err := reconciler.github.ListIssueComments(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, number)
	if err != nil {
		return mcp.MutationReconciliation{}, dependencyError("list comments")
	}
	matches := make([]githubapi.IssueComment, 0, 1)
	conflict := false
	for _, comment := range comments {
		if !hasExactOperationMarker(comment.Body, reconciliation.WorkflowID, reconciliation.Turn.AgentParticipantID, mutation.ID) {
			continue
		}
		if comment.Body != expectedBody {
			conflict = true
			continue
		}
		matches = append(matches, comment)
	}
	if len(matches) == 1 && !conflict {
		result, err := encodeCommentResult(matches[0])
		if err != nil {
			return unresolvedReconciliation(), nil
		}
		return foundReconciliation(result), nil
	}
	if len(matches) == 0 && !conflict {
		return unresolvedReconciliation(), nil
	}
	return unresolvedReconciliation(), nil
}

func (reconciler *Provider) reconcileReview(ctx context.Context, reconciliation reconciliationScope, mutation recoveredMutation, marker string) (mcp.MutationReconciliation, error) {
	if reconciliation.ChangeProposal == nil || mutation.ExternalService != "github" ||
		!exactNumericResource(mutation.ExternalResourceID, reconciliation.Repository.ID, reconciliation.ChangeProposal.PullRequestID) ||
		!exactTurnExpectedHead(reconciliation, mutation) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	var request struct {
		Event     githubapi.ReviewEvent   `json:"event"`
		Body      string                  `json:"body"`
		Signature string                  `json:"signature"`
		Comments  []reservedReviewComment `json:"comments"`
	}
	if !decodePersistedRequest(mutation.Request, &request) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	expectedState := "APPROVED"
	if request.Event == githubapi.ReviewRequestChanges {
		expectedState = "CHANGES_REQUESTED"
	} else if request.Event != githubapi.ReviewApprove {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	visibleBody := request.Body
	if request.Signature != "" {
		visibleBody = githubapi.AppendSignature(request.Body, request.Signature)
	}
	expectedBody, err := githubapi.EnsureMarker(visibleBody, githubapi.Marker{
		WorkflowID: reconciliation.WorkflowID, AgentParticipantID: reconciliation.Turn.AgentParticipantID, OperationID: mutation.ID,
	})
	if err != nil {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	credential, err := reconciler.recoveryCredential(ctx, reconciliation.Role, mcp.ToolSubmitReview, reconciliation.Repository)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	reviews, err := reconciler.github.ListPullRequestReviews(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, int(reconciliation.ChangeProposal.PullRequestNumber))
	if err != nil {
		return mcp.MutationReconciliation{}, dependencyError("list Pull Request reviews")
	}
	matches := make([]githubapi.Review, 0, 1)
	conflict := false
	for _, review := range reviews {
		if !hasExactOperationMarker(review.Body, reconciliation.WorkflowID, reconciliation.Turn.AgentParticipantID, mutation.ID) {
			continue
		}
		if review.Body != expectedBody {
			conflict = true
			continue
		}
		if review.CommitID != mutation.ExpectedSHA || review.State != expectedState || review.User.ID <= 0 ||
			reconciliation.ReviewerActorID != 0 && review.User.ID != reconciliation.ReviewerActorID {
			conflict = true
			continue
		}
		matches = append(matches, review)
	}
	if len(matches) == 1 && !conflict {
		if len(request.Comments) != 0 {
			verified, err := reconciler.verifyInlineComments(ctx, credential, reconciliation, request.Comments, request.Signature, matches[0].ID)
			if err != nil {
				return mcp.MutationReconciliation{}, dependencyError("list review threads")
			}
			if !verified {
				return unresolvedReconciliation(), nil
			}
		}
		result, err := encodeReviewResult(matches[0])
		if err != nil {
			return unresolvedReconciliation(), nil
		}
		return foundReconciliation(result), nil
	}
	if len(matches) == 0 && !conflict {
		return unresolvedReconciliation(), nil
	}
	return unresolvedReconciliation(), nil
}

// reservedReviewComment is one inline finding recorded in a review reservation.
type reservedReviewComment struct {
	Path      string               `json:"path"`
	Body      string               `json:"body"`
	Line      int                  `json:"line"`
	Side      githubapi.ReviewSide `json:"side"`
	StartLine int                  `json:"start_line"`
	StartSide githubapi.ReviewSide `json:"start_side"`
}

// verifyInlineComments confirms every reserved inline finding is present on
// the matched review with its exact reserved body, including the persisted
// signature footer (or the legacy unsigned body). A missing or changed inline
// comment leaves the mutation unresolved instead of accepting the review.
func (reconciler *Provider) verifyInlineComments(ctx context.Context, credential string, reconciliation reconciliationScope, reserved []reservedReviewComment, signature string, reviewID int64) (bool, error) {
	threads, err := reconciler.github.ListReviewThreads(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, int(reconciliation.ChangeProposal.PullRequestNumber))
	if err != nil {
		return false, err
	}
	published := make([]githubapi.ReviewComment, 0)
	for _, thread := range threads {
		for _, comment := range thread.Comments {
			if comment.PullRequestReviewID != nil && *comment.PullRequestReviewID == reviewID {
				published = append(published, comment)
			}
		}
	}
	used := make([]bool, len(published))
	for _, want := range reserved {
		expectedBody := want.Body
		if signature != "" {
			expectedBody = githubapi.AppendSignature(want.Body, signature)
		}
		matched := false
		for index, got := range published {
			if used[index] || !inlineCommentMatches(got, want, expectedBody) {
				continue
			}
			used[index] = true
			matched = true
			break
		}
		if !matched {
			return false, nil
		}
	}
	return true, nil
}

func inlineCommentMatches(got githubapi.ReviewComment, want reservedReviewComment, expectedBody string) bool {
	if got.Body != expectedBody || got.Path != want.Path || got.Side != string(want.Side) {
		return false
	}
	// GitHub nulls the current line once a thread is outdated while retaining
	// the durable original location, so fall back to it when appropriate.
	line := got.Line
	if line == nil {
		line = got.OriginalLine
	}
	if line == nil || *line != want.Line {
		return false
	}
	start := got.StartLine
	if start == nil {
		start = got.OriginalStartLine
	}
	if want.StartLine == 0 {
		return want.StartSide == "" && start == nil && got.StartSide == ""
	}
	return want.StartSide != "" && start != nil && *start == want.StartLine && got.StartSide == string(want.StartSide)
}

func (reconciler *Provider) reconcileRequestReview(ctx context.Context, reconciliation reconciliationScope, mutation recoveredMutation, marker string) (mcp.MutationReconciliation, error) {
	var request struct {
		Summary   string `json:"summary"`
		Signature string `json:"signature"`
	}
	if (mutation.ExternalService != "omnigrex" && mutation.ExternalService != "github") || !decodePersistedRequest(mutation.Request, &request) || strings.TrimSpace(request.Summary) == "" ||
		mutation.ExternalService == "github" && request.Signature == "" {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	branch, resourceOK := exactBranchResource(mutation.ExternalResourceID, reconciliation.Repository.ID)
	// A returning Developer may have published a newer head during this Turn.
	// Its server-reserved head and exact comment prove the new handoff; the
	// original Turn head is only the starting revision, not the publication tip.
	if !resourceOK || !validRevision(mutation.ExpectedSHA) || mutation.ExternalService == "omnigrex" && !exactTurnExpectedHead(reconciliation, mutation) {
		return unresolvedReconciliation(), nil
	}
	var pullRequestID, number int64
	if proposal := reconciliation.ChangeProposal; proposal != nil {
		if proposal.HeadRef != branch {
			return unresolvedReconciliation(), nil
		}
		pullRequestID, number = proposal.PullRequestID, proposal.PullRequestNumber
		if mutation.ExternalService == "omnigrex" {
			return foundReviewRequest(pullRequestID, number, mutation.ExpectedSHA)
		}
	}

	credential, err := reconciler.recoveryCredential(ctx, reconciliation.Role, mcp.ToolRequestReview, reconciliation.Repository)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	if pullRequestID == 0 {
		pullRequests, err := reconciler.github.ListPullRequests(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, githubapi.ListPullRequestsRequest{Head: branch})
		if err != nil {
			return mcp.MutationReconciliation{}, dependencyError("discover review Pull Request")
		}
		matches := make([]githubapi.PullRequest, 0, 1)
		for _, pullRequest := range pullRequests {
			if pullRequest.Head.Ref == branch &&
				hasAssignmentMarker(pullRequest.Body, reconciliation.WorkflowID, reconciliation.Turn.AgentParticipantID) &&
				strings.Contains(pullRequest.Body, fmt.Sprintf("Closes #%d", reconciliation.Issue.Number)) {
				matches = append(matches, pullRequest)
			}
		}
		if len(matches) != 1 {
			return unresolvedReconciliation(), nil
		}
		pullRequestID, number = matches[0].ID, int64(matches[0].Number)
	}
	if mutation.ExternalService == "github" {
		comments, err := reconciler.github.ListIssueComments(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, int(number))
		if err != nil {
			return mcp.MutationReconciliation{}, dependencyError("observe handoff publication")
		}
		expected := githubapi.JoinBodyParts(githubapi.AppendSignature(reviewHandoffBody(request.Summary, mutation.ExpectedSHA), request.Signature), marker)
		matches := 0
		for _, comment := range comments {
			if !hasExactOperationMarker(comment.Body, reconciliation.WorkflowID, reconciliation.Turn.AgentParticipantID, mutation.ID) {
				continue
			}
			if _, err := encodeCommentResult(comment); err != nil || comment.Body != expected {
				return unresolvedReconciliation(), nil
			}
			matches++
		}
		if matches != 1 {
			return unresolvedReconciliation(), nil
		}
	}
	return foundReviewRequest(pullRequestID, number, mutation.ExpectedSHA)
}

func foundReviewRequest(pullRequestID, pullRequestNumber int64, head string) (mcp.MutationReconciliation, error) {
	if pullRequestID <= 0 || pullRequestNumber <= 0 {
		return unresolvedReconciliation(), nil
	}
	result, err := json.Marshal(struct {
		Outcome           string `json:"outcome"`
		PullRequestID     int64  `json:"pull_request_id"`
		PullRequestNumber int64  `json:"pull_request_number"`
		HeadSHA           string `json:"head_sha"`
	}{"REVIEW_REQUESTED", pullRequestID, pullRequestNumber, head})
	if err != nil {
		return mcp.MutationReconciliation{}, dependencyError("encode review request result")
	}
	return foundReconciliation(result), nil
}

func encodePullRequestResult(pr githubapi.PullRequest, repository RepositoryScope) (json.RawMessage, error) {
	// Retain lifecycle observations; closed/merged artifacts prove a successful
	// operation but cannot establish an active settlement association.
	if pr.State != "open" && pr.State != "closed" ||
		pr.Head.Label != "" && pr.Head.Label != repository.Owner+":"+pr.Head.Ref ||
		pr.Base.Label != "" && pr.Base.Label != repository.Owner+":"+pr.Base.Ref {
		return nil, mcp.ErrInvalidMutationReconciliation
	}
	status := "OPEN"
	if pr.State == "closed" {
		status = "CLOSED"
	}
	if pr.Merged {
		status = "MERGED"
	}
	result := publication.OpenResult{Version: 1, PullRequestID: pr.ID, NodeID: pr.NodeID,
		Number: int64(pr.Number), HTMLURL: pr.HTMLURL, HeadSHA: pr.Head.SHA,
		RepositoryID: repository.ID, RepositoryOwner: repository.Owner, RepositoryName: repository.Name,
		BaseRef: pr.Base.Ref, BaseSHA: pr.Base.SHA, HeadRef: pr.Head.Ref, Status: status}
	if !result.Valid() {
		return nil, mcp.ErrInvalidMutationReconciliation
	}
	return json.Marshal(result)
}

func encodeReviewResult(review githubapi.Review) (json.RawMessage, error) {
	if review.ID <= 0 || review.NodeID == "" || review.User.ID <= 0 || review.HTMLURL == "" {
		return nil, mcp.ErrInvalidMutationReconciliation
	}
	return json.Marshal(struct {
		ReviewID int64  `json:"review_id"`
		NodeID   string `json:"node_id"`
		State    string `json:"state"`
		CommitID string `json:"commit_id"`
		ActorID  int64  `json:"actor_id"`
		HTMLURL  string `json:"html_url"`
	}{review.ID, review.NodeID, review.State, review.CommitID, review.User.ID, review.HTMLURL})
}

func (reconciler *Provider) recoveryCredential(ctx context.Context, roleID role.ID, tool string, repository RepositoryScope) (string, error) {
	policy, ok := reconciler.policies.Lookup(role.ID(roleID))
	var authority role.CredentialAuthority
	var granted bool
	if ok {
		authority, granted = policy.CredentialAuthorityForTool(tool)
	} else {
		authority, granted = retiredRoleRecoveryAuthority(role.ID(roleID), tool)
	}
	if !granted {
		return "", mcp.ErrInvalidMutationReconciliation
	}
	scope := RepositoryScope{ID: repository.ID, Owner: repository.Owner, Name: repository.Name}
	var credential string
	var err error
	switch authority {
	case role.OrchestratorAuthority:
		credential, err = reconciler.credentials.DeveloperCredential(ctx, scope)
	case role.ReviewerAuthority:
		credential, err = reconciler.credentials.ReviewerCredential(ctx, scope)
	default:
		return "", mcp.ErrInvalidMutationReconciliation
	}
	if err != nil || !safeCredential(credential) {
		return "", dependencyError("resolve repository credential")
	}
	return credential, nil
}

func validReconciliationScope(policies role.PolicyCatalog, reconciliation reconciliationScope, mutation recoveredMutation) bool {
	policy, knownRole := policies.Lookup(reconciliation.Role)
	_, granted := policy.CredentialAuthorityForTool(mutation.ToolName)
	if !knownRole {
		_, granted = retiredRoleRecoveryAuthority(role.ID(reconciliation.Role), mutation.ToolName)
	}
	valid := reconciliation.WorkflowID != "" && granted &&
		reconciliation.Repository.ID > 0 && validRepositoryPart(reconciliation.Repository.Owner) && validRepositoryPart(reconciliation.Repository.Name) &&
		reconciliation.Issue.ID > 0 && reconciliation.Issue.Number > 0 && reconciliation.Turn.ID != "" && reconciliation.Turn.AgentParticipantID != "" && reconciliation.Turn.ExecutionEpoch > 0 &&
		validArtifactOperationID(mutation.ID) && mutation.AgentTurnID == reconciliation.Turn.ID && mutation.ExecutionEpoch == reconciliation.Turn.ExecutionEpoch && mutation.InvocationNumber > 0 &&
		(mutation.State == mcp.MutationUnknown || mutation.State == mcp.MutationReconciling || mutation.State == mcp.MutationSucceeded) &&
		mutation.OperationID != "" && len(mutation.Request) != 0
	if !valid {
		return false
	}
	if reconciliation.ChangeProposal == nil {
		return reconciliation.Turn.ChangeProposalID == "" && reconciliation.Turn.ExpectedHeadSHA == ""
	}
	return reconciliation.Turn.ChangeProposalID == reconciliation.ChangeProposal.ID && validRevision(reconciliation.Turn.ExpectedHeadSHA)
}

// retiredRoleRecoveryAuthorities keep the credential authority of the tools a
// Role removed from the Policy catalog may still need recovered: the fenced
// mutation ledger proves their pre-deployment admission, and credential
// authority remains an operation invariant across Role Policy changes.
var retiredRoleRecoveryAuthorities = map[string]role.CredentialAuthority{
	mcp.ToolSubmitReview:         role.ReviewerAuthority,
	mcp.ToolRefreshDefaultBranch: role.OrchestratorAuthority,
	mcp.ToolPublishChanges:       role.OrchestratorAuthority,
	mcp.ToolOpenPR:               role.OrchestratorAuthority,
	mcp.ToolCommentOnIssue:       role.OrchestratorAuthority,
	mcp.ToolCommentOnPullRequest: role.OrchestratorAuthority,
	mcp.ToolRequestReview:        role.OrchestratorAuthority,
	mcp.ToolReportBlocked:        role.OrchestratorAuthority,
}

func retiredRoleRecoveryAuthority(roleID role.ID, tool string) (role.CredentialAuthority, bool) {
	if !role.ValidID(roleID) {
		return "", false
	}
	authority, ok := retiredRoleRecoveryAuthorities[tool]
	return authority, ok
}

// RecoveryGrant is the explicit tool grant that recovery rebuilds for a
// fenced Turn of roleID: the Role Policy grant, as registration compiles it,
// or for a Role no longer in the catalog the tools that the retired-Role
// recovery exception keeps. The gateway enforces it on every reconciliation.
func RecoveryGrant(policies role.PolicyCatalog, roleID role.ID) []string {
	if policy, ok := policies.Lookup(roleID); ok {
		return slices.Clone(policy.MCPTools)
	}
	if !role.ValidID(roleID) {
		return nil
	}
	return slices.Sorted(maps.Keys(retiredRoleRecoveryAuthorities))
}

func exactTurnExpectedHead(reconciliation reconciliationScope, mutation recoveredMutation) bool {
	return validRevision(mutation.ExpectedSHA) &&
		(reconciliation.Turn.ExpectedHeadSHA == "" || reconciliation.Turn.ExpectedHeadSHA == mutation.ExpectedSHA)
}

func decodePersistedRequest(raw json.RawMessage, target any) bool {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	return decoder.Decode(target) == nil && decoder.Decode(&struct{}{}) == io.EOF
}

func exactNumericResource(resource string, repositoryID, targetID int64) bool {
	prefix, suffix, ok := strings.Cut(resource, ":")
	if !ok || strings.Contains(suffix, ":") {
		return false
	}
	return prefix == strconv.FormatInt(repositoryID, 10) && suffix == strconv.FormatInt(targetID, 10)
}

func exactBranchResource(resource string, repositoryID int64) (string, bool) {
	prefix, branch, ok := strings.Cut(resource, ":")
	if !ok || prefix != strconv.FormatInt(repositoryID, 10) || !ValidBranchResourceName(branch) {
		return "", false
	}
	return branch, true
}

func exactOpenPullRequestResource(resource string, repositoryID int64) (string, string, bool) {
	prefix, refs, ok := strings.Cut(resource, ":")
	if !ok || prefix != strconv.FormatInt(repositoryID, 10) {
		return "", "", false
	}
	head, base, ok := strings.Cut(refs, ":")
	if !ok || !ValidBranchResourceName(head) || !ValidBranchResourceName(base) {
		return "", "", false
	}
	return head, base, true
}

// ValidBranchResourceName reports whether a branch name is safe as an external resource identity.
func ValidBranchResourceName(branch string) bool {
	if strings.TrimSpace(branch) != branch || branch == "" || strings.ContainsAny(branch, "~^:?*[\\\x00") {
		return false
	}
	for _, character := range branch {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return false
		}
	}
	return true
}

func hasExactOperationMarker(body, workflowID, assignmentID, operationID string) bool {
	wanted := githubapi.Marker{WorkflowID: workflowID, AgentParticipantID: assignmentID, OperationID: operationID}
	count := 0
	for _, marker := range githubapi.ParseMarkers(body) {
		if marker == wanted {
			count++
		}
	}
	return count == 1
}

func hasAssignmentMarker(body, workflowID, assignmentID string) bool {
	count := 0
	for _, marker := range githubapi.ParseMarkers(body) {
		if marker.WorkflowID == workflowID && marker.AgentParticipantID == assignmentID && validArtifactOperationID(marker.OperationID) {
			count++
		}
	}
	return count == 1
}

func validArtifactOperationID(value string) bool {
	return uuidtext.Valid(value)
}

func safeCredential(credential string) bool {
	if credential == "" {
		return false
	}
	for _, character := range credential {
		if character > unicode.MaxASCII || unicode.IsSpace(character) || unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func foundReconciliation(result json.RawMessage) mcp.MutationReconciliation {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: result}
}

func unresolvedReconciliation() mcp.MutationReconciliation {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}
}

func dependencyError(operation string) error {
	return fmt.Errorf("%w: %s", ErrMutationReconciliationDependency, operation)
}
