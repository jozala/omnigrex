package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/uuidtext"
	"github.com/jozala/omnigrex/internal/workspace"
)

var (
	ErrInvalidReconcilerConfiguration   = errors.New("invalid production mutation reconciler configuration")
	ErrInvalidMutationReconciliation    = errors.New("invalid mutation reconciliation")
	ErrMutationReconciliationDependency = errors.New("mutation reconciliation dependency failed")
)

// PublicationReconciler is the read-only publication artifact seam used during recovery.
type PublicationReconciler interface {
	ReconcilePublication(context.Context, workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error)
}

// MutationReconciliationDisposition classifies what durable external reads prove.
type MutationReconciliationDisposition string

const (
	ReconciliationFound            MutationReconciliationDisposition = "FOUND"
	ReconciliationDefinitelyFailed MutationReconciliationDisposition = "DEFINITELY_FAILED"
	ReconciliationUnresolved       MutationReconciliationDisposition = "UNRESOLVED"
)

// MutationReconciliationResult contains a terminal Store outcome when one was proved.
type MutationReconciliationResult struct {
	Disposition MutationReconciliationDisposition
	Outcome     store.RecoveredMutationOutcome
}

// MutationReconciler resolves one durable reservation without repeating its mutation request.
type MutationReconciler interface {
	Reconcile(context.Context, store.AgentTurnMutationReconciliationContext, store.MutationReservation) (MutationReconciliationResult, error)
}

type ProductionReconcilerConfig struct {
	ClarificationPublisher collaboration.Publisher
	Clarifications         ClarificationStore
	// ReportBlockedResult rebuilds the durable result of a persisted
	// report_blocked request. The application that owns the tool supplies it,
	// so live execution and recovery share one encoding.
	ReportBlockedResult func(json.RawMessage) (json.RawMessage, error)
	GitHub              GitHubAPI
	Credentials         RepositoryCredentials
	Publications        PublicationReconciler
	GitRemoteBaseURL    string
	Policies            role.PolicyCatalog
}

// ProductionReconciler finds exact GitHub and Git publication artifacts from durable reservation data.
type ProductionReconciler struct {
	clarificationPublisher collaboration.Publisher
	clarifications         ClarificationStore
	reportBlockedResult    func(json.RawMessage) (json.RawMessage, error)
	github                 GitHubAPI
	credentials            RepositoryCredentials
	publications           PublicationReconciler
	remoteBase             gitremote.BaseURL
	policies               role.PolicyCatalog
}

var (
	_ MutationReconciler    = (*ProductionReconciler)(nil)
	_ PublicationReconciler = (*workspace.Lifecycle)(nil)
)

func NewProductionReconciler(config ProductionReconcilerConfig) (*ProductionReconciler, error) {
	if interfaceNil(config.GitHub) || interfaceNil(config.Credentials) || interfaceNil(config.Publications) || config.ReportBlockedResult == nil {
		return nil, ErrInvalidReconcilerConfiguration
	}
	if len(config.Policies.Roles()) == 0 {
		config.Policies = role.BuiltinPolicyCatalog()
	}
	remoteBase, err := gitremote.ParseBaseURL(config.GitRemoteBaseURL)
	if err != nil {
		return nil, ErrInvalidReconcilerConfiguration
	}
	return &ProductionReconciler{clarificationPublisher: config.ClarificationPublisher, clarifications: config.Clarifications, reportBlockedResult: config.ReportBlockedResult, github: config.GitHub, credentials: config.Credentials, publications: config.Publications, remoteBase: remoteBase, policies: config.Policies}, nil
}

func (reconciler *ProductionReconciler) Reconcile(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (MutationReconciliationResult, error) {
	if !reconciler.validReconciliationScope(reconciliation, mutation) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	callerOperationID, err := mcp.OperationIDArgument(mutation.Request)
	if err != nil || callerOperationID != mutation.OperationID {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: reconciliation.WorkflowID, AgentParticipantID: reconciliation.Turn.AgentParticipantID, OperationID: mutation.ID,
	})
	if err != nil {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}

	switch mutation.ToolName {
	case mcp.ToolRefreshDefaultBranch:
		if mutation.State == store.MutationSucceeded {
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
	case mcp.ToolAssessHumanInput:
		return reconciler.reconcileHumanInputAssessment(ctx, reconciliation, mutation)
	case mcp.ToolResolveClarification:
		return reconciler.reconcileClarificationResolution(ctx, reconciliation, mutation)
	case mcp.ToolCompletePlanning:
		return reconciler.reconcilePlanningCompletion(ctx, reconciliation, mutation)
	case mcp.ToolPublishPlanCheckpoint:
		return reconciler.reconcilePlanningCheckpoint(ctx, reconciliation, mutation)
	case mcp.ToolRequestClarification:
		return reconciler.reconcileClarification(ctx, reconciliation, mutation, marker)
	case mcp.ToolCommentOnIssue:
		return reconciler.reconcileComment(ctx, reconciliation, mutation, marker, false)
	case mcp.ToolCommentOnPullRequest:
		return reconciler.reconcileComment(ctx, reconciliation, mutation, marker, true)
	case mcp.ToolSubmitReview:
		return reconciler.reconcileReview(ctx, reconciliation, mutation, marker)
	case mcp.ToolRequestReview:
		return reconciler.reconcileRequestReview(ctx, reconciliation, mutation, marker)
	case mcp.ToolReportBlocked:
		return reconciler.reconcileReportBlocked(reconciliation, mutation)
	default:
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
}

func (reconciler *ProductionReconciler) reconcilePublication(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (MutationReconciliationResult, error) {
	branch, ok := exactBranchResource(mutation.ExternalResourceID, reconciliation.Repository.ID)
	if !ok || mutation.ExternalService != "git" || !validRevision(mutation.ExpectedSHA) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	credential, err := reconciler.credentialForTool(ctx, reconciliation.Role, mcp.ToolPublishChanges, reconciliation.Repository)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	expectedOldHead := ""
	if proposal := reconciliation.ChangeProposal; proposal != nil && proposal.HeadRef == branch && exactTurnExpectedHead(reconciliation, mutation) {
		expectedOldHead = mutation.ExpectedSHA
	}
	repositoryURL, err := reconciler.remoteBase.RepositoryURL(reconciliation.Repository.Owner, reconciliation.Repository.Name)
	if err != nil {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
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
		return MutationReconciliationResult{}, dependencyError("reconcile publication")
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
			return MutationReconciliationResult{}, dependencyError("encode publication result")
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

func (reconciler *ProductionReconciler) reconcileOpenPullRequest(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation, marker string) (MutationReconciliationResult, error) {
	branch, base, ok := exactOpenPullRequestResource(mutation.ExternalResourceID, reconciliation.Repository.ID)
	if !ok || mutation.ExternalService != "github" || !exactTurnExpectedHead(reconciliation, mutation) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	var request struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if !decodePersistedRequest(mutation.Request, &request) || strings.TrimSpace(request.Title) == "" {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	if proposal := reconciliation.ChangeProposal; proposal != nil &&
		(proposal.HeadRef != branch || proposal.BaseRef != base) {
		return unresolvedReconciliation(), nil
	}
	credential, err := reconciler.credentialForTool(ctx, reconciliation.Role, mcp.ToolOpenPR, reconciliation.Repository)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	pullRequests, err := reconciler.github.ListPullRequests(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, githubapi.ListPullRequestsRequest{Head: branch, Base: base})
	if err != nil {
		return MutationReconciliationResult{}, dependencyError("list Pull Requests")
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
		result, err := encodePullRequestResult(matched, mcp.RepositoryScope{ID: reconciliation.Repository.ID, Owner: reconciliation.Repository.Owner, Name: reconciliation.Repository.Name})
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

func (reconciler *ProductionReconciler) reconcileComment(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation, marker string, pullRequestComment bool) (MutationReconciliationResult, error) {
	var request struct {
		Body      string `json:"body"`
		Signature string `json:"signature"`
	}
	if mutation.ExternalService != "github" || !decodePersistedRequest(mutation.Request, &request) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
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
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	credential, err := reconciler.credentialForTool(ctx, reconciliation.Role, mutation.ToolName, reconciliation.Repository)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	comments, err := reconciler.github.ListIssueComments(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, number)
	if err != nil {
		return MutationReconciliationResult{}, dependencyError("list comments")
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

func (reconciler *ProductionReconciler) reconcileReview(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation, marker string) (MutationReconciliationResult, error) {
	if reconciliation.ChangeProposal == nil || mutation.ExternalService != "github" ||
		!exactNumericResource(mutation.ExternalResourceID, reconciliation.Repository.ID, reconciliation.ChangeProposal.PullRequestID) ||
		!exactTurnExpectedHead(reconciliation, mutation) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	var request struct {
		Event     githubapi.ReviewEvent   `json:"event"`
		Body      string                  `json:"body"`
		Signature string                  `json:"signature"`
		Comments  []reservedReviewComment `json:"comments"`
	}
	if !decodePersistedRequest(mutation.Request, &request) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	expectedState := "APPROVED"
	if request.Event == githubapi.ReviewRequestChanges {
		expectedState = "CHANGES_REQUESTED"
	} else if request.Event != githubapi.ReviewApprove {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	visibleBody := request.Body
	if request.Signature != "" {
		visibleBody = githubapi.AppendSignature(request.Body, request.Signature)
	}
	expectedBody, err := githubapi.EnsureMarker(visibleBody, githubapi.Marker{
		WorkflowID: reconciliation.WorkflowID, AgentParticipantID: reconciliation.Turn.AgentParticipantID, OperationID: mutation.ID,
	})
	if err != nil {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	credential, err := reconciler.credentialForTool(ctx, reconciliation.Role, mcp.ToolSubmitReview, reconciliation.Repository)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	reviews, err := reconciler.github.ListPullRequestReviews(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, int(reconciliation.ChangeProposal.PullRequestNumber))
	if err != nil {
		return MutationReconciliationResult{}, dependencyError("list Pull Request reviews")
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
				return MutationReconciliationResult{}, dependencyError("list review threads")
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
func (reconciler *ProductionReconciler) verifyInlineComments(ctx context.Context, credential string, reconciliation store.AgentTurnMutationReconciliationContext, reserved []reservedReviewComment, signature string, reviewID int64) (bool, error) {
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

func (reconciler *ProductionReconciler) reconcileRequestReview(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation, marker string) (MutationReconciliationResult, error) {
	var request struct {
		Summary   string `json:"summary"`
		Signature string `json:"signature"`
	}
	if (mutation.ExternalService != "omnigrex" && mutation.ExternalService != "github") || !decodePersistedRequest(mutation.Request, &request) || strings.TrimSpace(request.Summary) == "" ||
		mutation.ExternalService == "github" && request.Signature == "" {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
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

	credential, err := reconciler.credentialForTool(ctx, reconciliation.Role, mcp.ToolRequestReview, reconciliation.Repository)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	if pullRequestID == 0 {
		pullRequests, err := reconciler.github.ListPullRequests(ctx, credential, reconciliation.Repository.Owner, reconciliation.Repository.Name, githubapi.ListPullRequestsRequest{Head: branch})
		if err != nil {
			return MutationReconciliationResult{}, dependencyError("discover review Pull Request")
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
			return MutationReconciliationResult{}, dependencyError("observe handoff publication")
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

func (reconciler *ProductionReconciler) reconcileReportBlocked(reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (MutationReconciliationResult, error) {
	if mutation.ExternalService != "omnigrex" || mutation.ExternalResourceID != reconciliation.WorkflowID || mutation.ExpectedSHA != "" {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	var request json.RawMessage
	if !decodePersistedRequest(mutation.Request, &request) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	result, err := reconciler.reportBlockedResult(request)
	if err != nil {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	return foundReconciliation(result), nil
}

func foundReviewRequest(pullRequestID, pullRequestNumber int64, head string) (MutationReconciliationResult, error) {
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
		return MutationReconciliationResult{}, dependencyError("encode review request result")
	}
	return foundReconciliation(result), nil
}

func encodePullRequestResult(pr githubapi.PullRequest, repository mcp.RepositoryScope) (json.RawMessage, error) {
	// Retain lifecycle observations; closed/merged artifacts prove a successful
	// operation but cannot establish an active settlement association.
	if pr.State != "open" && pr.State != "closed" ||
		pr.Head.Label != "" && pr.Head.Label != repository.Owner+":"+pr.Head.Ref ||
		pr.Base.Label != "" && pr.Base.Label != repository.Owner+":"+pr.Base.Ref {
		return nil, ErrInvalidMutationReconciliation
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
		return nil, ErrInvalidMutationReconciliation
	}
	return json.Marshal(result)
}

func encodeReviewResult(review githubapi.Review) (json.RawMessage, error) {
	if review.ID <= 0 || review.NodeID == "" || review.User.ID <= 0 || review.HTMLURL == "" {
		return nil, ErrInvalidMutationReconciliation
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

func (reconciler *ProductionReconciler) credentialForTool(ctx context.Context, roleID role.ID, tool string, repository store.AgentTurnRepository) (string, error) {
	policy, ok := reconciler.policies.Lookup(role.ID(roleID))
	var authority role.CredentialAuthority
	var granted bool
	if ok {
		authority, granted = policy.CredentialAuthorityForTool(tool)
	} else {
		authority, granted = retiredRoleRecoveryAuthority(role.ID(roleID), tool)
	}
	if !granted {
		return "", ErrInvalidMutationReconciliation
	}
	scope := mcp.RepositoryScope{ID: repository.ID, Owner: repository.Owner, Name: repository.Name}
	var credential string
	var err error
	switch authority {
	case role.OrchestratorAuthority:
		credential, err = reconciler.credentials.DeveloperCredential(ctx, scope)
	case role.ReviewerAuthority:
		credential, err = reconciler.credentials.ReviewerCredential(ctx, scope)
	default:
		return "", ErrInvalidMutationReconciliation
	}
	if err != nil || !safeCredential(credential) {
		return "", dependencyError("resolve repository credential")
	}
	return credential, nil
}

func (reconciler *ProductionReconciler) validReconciliationScope(reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) bool {
	policy, knownRole := reconciler.policies.Lookup(role.ID(reconciliation.Role))
	_, granted := policy.CredentialAuthorityForTool(mutation.ToolName)
	if !knownRole {
		_, granted = retiredRoleRecoveryAuthority(role.ID(reconciliation.Role), mutation.ToolName)
	}
	valid := reconciliation.WorkflowID != "" && granted &&
		reconciliation.Repository.ID > 0 && validRepositoryPart(reconciliation.Repository.Owner) && validRepositoryPart(reconciliation.Repository.Name) &&
		reconciliation.Issue.ID > 0 && reconciliation.Issue.Number > 0 && reconciliation.Turn.ID != "" && reconciliation.Turn.AgentParticipantID != "" && reconciliation.Turn.ExecutionEpoch > 0 &&
		validArtifactOperationID(mutation.ID) && mutation.AgentTurnID == reconciliation.Turn.ID && mutation.ExecutionEpoch == reconciliation.Turn.ExecutionEpoch && mutation.InvocationNumber > 0 &&
		(mutation.State == store.MutationUnknown || mutation.State == store.MutationReconciling || mutation.State == store.MutationSucceeded) &&
		mutation.OperationID != "" && len(mutation.Request) != 0
	if !valid {
		return false
	}
	if reconciliation.ChangeProposal == nil {
		return reconciliation.Turn.ChangeProposalID == "" && reconciliation.Turn.ExpectedHeadSHA == ""
	}
	return reconciliation.Turn.ChangeProposalID == reconciliation.ChangeProposal.ID && validRevision(reconciliation.Turn.ExpectedHeadSHA)
}

func retiredRoleRecoveryAuthority(roleID role.ID, tool string) (role.CredentialAuthority, bool) {
	// The fenced mutation ledger proves pre-deployment admission when its Role no longer exists.
	// Credential authority remains an operation invariant across Role Policy changes.
	if !role.ValidID(roleID) {
		return "", false
	}
	switch tool {
	case mcp.ToolSubmitReview:
		return role.ReviewerAuthority, true
	case mcp.ToolRefreshDefaultBranch, mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolCommentOnIssue, mcp.ToolCommentOnPullRequest, mcp.ToolRequestReview, mcp.ToolReportBlocked:
		return role.OrchestratorAuthority, true
	default:
		return "", false
	}
}

func exactTurnExpectedHead(reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) bool {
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

func foundReconciliation(result json.RawMessage) MutationReconciliationResult {
	return MutationReconciliationResult{Disposition: ReconciliationFound, Outcome: store.RecoveredMutationOutcome{State: store.MutationSucceeded, Result: result}}
}

func unresolvedReconciliation() MutationReconciliationResult {
	return MutationReconciliationResult{Disposition: ReconciliationUnresolved}
}

func dependencyError(operation string) error {
	return fmt.Errorf("%w: %s", ErrMutationReconciliationDependency, operation)
}

func interfaceNil(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

func (reconciler *ProductionReconciler) reconcileClarification(ctx context.Context, scope store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation, marker string) (MutationReconciliationResult, error) {
	if reconciler.clarifications == nil {
		return unresolvedReconciliation(), nil
	}
	var args struct {
		Introduction string                   `json:"introduction"`
		Questions    []collaboration.Question `json:"questions"`
	}
	if json.Unmarshal(mutation.Request, &args) != nil {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	if ledger, ok := reconciler.clarifications.(interface {
		GetRequestRejection(context.Context, string, string, string, int64, string) (*collaboration.RequestValidationError, error)
	}); ok {
		rejection, err := ledger.GetRequestRejection(ctx, scope.WorkflowID, scope.Turn.AgentParticipantID, mutation.AgentTurnID, mutation.ExecutionEpoch, mutation.ID)
		if err != nil {
			return unresolvedReconciliation(), err
		}
		if rejection != nil {
			raw, err := collaboration.RequestRejectionResult(rejection)
			if err != nil {
				return unresolvedReconciliation(), err
			}
			return foundReconciliation(raw), nil
		}
	}
	if len(args.Questions) == 0 {
		pending, err := reconciler.clarifications.HasPendingHumanInput(ctx, scope.WorkflowID, scope.Turn.AgentParticipantID)
		if err != nil {
			return unresolvedReconciliation(), err
		}
		if !pending {
			if ledger, ok := reconciler.clarifications.(interface {
				IsAwaitingPlanConfirmation(context.Context, string, string) (bool, error)
			}); ok {
				pending, err = ledger.IsAwaitingPlanConfirmation(ctx, scope.WorkflowID, scope.Turn.AgentParticipantID)
			}
		}
		if err != nil || !pending {
			return unresolvedReconciliation(), err
		}
		raw, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": ""})
		return foundReconciliation(raw), nil
	}
	if ledger, ok := reconciler.clarifications.(interface {
		ReconcileClarificationNonPublication(context.Context, string, string, string) (bool, error)
	}); ok {
		absent, err := ledger.ReconcileClarificationNonPublication(ctx, scope.WorkflowID, mutation.AgentTurnID, mutation.ID)
		if err != nil {
			return unresolvedReconciliation(), err
		}
		if absent {
			return MutationReconciliationResult{Disposition: ReconciliationDefinitelyFailed, Outcome: store.RecoveredMutationOutcome{State: store.MutationFailed, LastError: "Recovery proved clarification was not published before the stopped and fenced Turn; a fresh operation may retry."}}, nil
		}
	}
	round, err := reconciler.clarifications.GetClarificationRound(ctx, scope.WorkflowID, "R"+mutation.ID)
	if err != nil {
		return unresolvedReconciliation(), nil
	}
	if round.ParticipantID != scope.Turn.AgentParticipantID || round.TurnID != mutation.AgentTurnID || !reflect.DeepEqual(round.Questions, args.Questions) || round.Introduction != args.Introduction {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	var request struct {
		Signature string `json:"signature"`
	}
	if json.Unmarshal(mutation.Request, &request) != nil {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	publisher, err := reconciler.clarificationDelivery(scope, mutation)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	operation := collaboration.Publication{WorkflowID: scope.WorkflowID, Publisher: publisher, Confirm: func(ctx context.Context, id string, source collaboration.Source) error {
		return reconciler.clarifications.ConfirmClarificationPublication(ctx, scope.WorkflowID, id, source)
	}}
	found, err := operation.Reconcile(ctx, round, request.Signature)
	if err != nil || !found {
		return unresolvedReconciliation(), err
	}
	raw, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": round.ID, "reference": round.Reference})
	return foundReconciliation(raw), nil
}

func (reconciler *ProductionReconciler) reconcileClarificationResolution(ctx context.Context, scope store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (MutationReconciliationResult, error) {
	if reconciler.clarifications == nil || mutation.ExternalService != "omnigrex" || mutation.ExternalResourceID != scope.WorkflowID {
		return unresolvedReconciliation(), nil
	}
	var request struct {
		RoundID     string                     `json:"round_id"`
		Resolutions []collaboration.Resolution `json:"resolutions"`
	}
	if json.Unmarshal(mutation.Request, &request) != nil || len(request.Resolutions) == 0 {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	if ledger, ok := reconciler.clarifications.(interface {
		GetResolutionRejection(context.Context, string, string, string) (*collaboration.ResolutionValidationError, error)
	}); ok {
		rejection, err := ledger.GetResolutionRejection(ctx, scope.WorkflowID, scope.Turn.AgentParticipantID, mutation.ID)
		if err != nil {
			return unresolvedReconciliation(), err
		}
		if rejection != nil {
			raw, err := collaboration.ResolutionRejectionResult(rejection)
			if err != nil {
				return unresolvedReconciliation(), err
			}
			return foundReconciliation(raw), nil
		}
	}
	round, err := reconciler.clarifications.GetClarificationRound(ctx, scope.WorkflowID, request.RoundID)
	if err != nil || round.ID != request.RoundID || round.ParticipantID != scope.Turn.AgentParticipantID {
		return unresolvedReconciliation(), nil
	}
	// Legacy unattributed or content-identical historical entries cannot prove
	// this reservation's effect, including after cancellation before application.
	if !round.HasResolutionEffect(mutation.ID, request.Resolutions) {
		return unresolvedReconciliation(), nil
	}
	raw, _ := json.Marshal(map[string]any{"round_id": request.RoundID, "recorded": true})
	return foundReconciliation(raw), nil
}
