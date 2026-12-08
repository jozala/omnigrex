// Package github is the reusable GitHub capability provider group: Issue,
// Pull Request, review, thread, and CI reads, publication and Pull Request
// mutations, native review, comments, default-branch snapshots, publication
// signing, publication read targets, the GitHub collaboration channel, and
// provider-specific mutation reconciliation. Each tool is an mcp.Capability
// under the generic gateway's hook contract. It reaches publication, Change
// Proposal, and read-target state through registration-bound ports, whose
// owner-keyed PostgreSQL bindings belong to the platform.
package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/workspace"
)

var ErrInvalidProviderConfiguration = errors.New("invalid GitHub capability provider configuration")

// GitHubAPI contains only the GitHub operations exposed as first-iteration tools.
type GitHubAPI interface {
	GetIssue(context.Context, string, string, string, int) (githubapi.Issue, error)
	ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error)
	GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error)
	ListPullRequests(context.Context, string, string, string, githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error)
	ListPullRequestFiles(context.Context, string, string, string, int) ([]githubapi.PullRequestFile, error)
	ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error)
	ListReviewThreads(context.Context, string, string, string, int) ([]githubapi.ReviewThread, error)
	GetCheckRuns(context.Context, string, string, string, string) ([]githubapi.CheckRun, error)
	GetCheckRunDiagnostics(context.Context, string, string, string, int64, string, int64, string) (githubapi.CheckDiagnostics, error)
	ListWorkflowRunsForHead(context.Context, string, string, string, string, string, int64) (githubapi.CIRunList, error)
	GetWorkflowRun(context.Context, string, string, string, int64) (githubapi.CIRun, error)
	GetWorkflowRunDetail(context.Context, string, string, string, int64, int, string, int64, string) (githubapi.CIRunDetail, error)
	GetCIJob(context.Context, string, string, string, int64) (githubapi.CIJob, error)
	GetCIJobLogExcerpt(context.Context, string, string, string, githubapi.JobScope, string, int, int64) (githubapi.CILogExcerpt, error)
	SearchCIJobLogs(context.Context, string, string, string, githubapi.JobScope, string, int, string, int64) (githubapi.CILogSearchResult, error)
	OpenPullRequest(context.Context, string, string, string, githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error)
	CreateIssueComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error)
	CreatePullRequestComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error)
	SubmitReview(context.Context, string, string, string, int, githubapi.ReviewRequest) (githubapi.Review, error)
}

// RepositoryCredentials resolves short-lived credentials under the identity for the active Role.
type RepositoryCredentials interface {
	DeveloperCredential(context.Context, RepositoryScope) (string, error)
	ReviewerCredential(context.Context, RepositoryScope) (string, error)
}

// WorkspacePublisher is implemented by workspace.Lifecycle.
type WorkspacePublisher interface {
	Publish(context.Context, workspace.Publication) (workspace.PublicationResult, error)
}

type RequestReviewMutation struct {
	Scope       TurnScope
	OperationID string `json:"operation_id"`
	HeadSHA     string `json:"head_sha"`
	Summary     string `json:"summary"`
}

// WorkflowMutations performs orchestrator-owned mutations and returns credential-free durable JSON objects.
type WorkflowMutations interface {
	RequestReview(context.Context, RequestReviewMutation) (json.RawMessage, error)
}

type HandoffReader interface {
	GetReviewHandoff(context.Context, string, int64, int64, string) (*ReviewHandoff, error)
}

// LedgerWorkflowMutations returns workflow intents that become durable with the gateway's mutation completion.
// Phase 8 consumes these terminal mutation results when it settles the Agent Turn.
type LedgerWorkflowMutations struct{}

func (LedgerWorkflowMutations) RequestReview(_ context.Context, request RequestReviewMutation) (json.RawMessage, error) {
	if request.Scope.PullRequest == nil || request.OperationID == "" || request.HeadSHA == "" || strings.TrimSpace(request.Summary) == "" {
		return nil, mcp.ErrInvalidInvocation
	}
	return json.Marshal(struct {
		Outcome           string `json:"outcome"`
		PullRequestID     int64  `json:"pull_request_id"`
		PullRequestNumber int64  `json:"pull_request_number"`
		HeadSHA           string `json:"head_sha"`
	}{"REVIEW_REQUESTED", request.Scope.PullRequest.ID, request.Scope.PullRequest.Number, request.HeadSHA})
}

var _ WorkflowMutations = LedgerWorkflowMutations{}

type ProviderConfig struct {
	// ClarificationPublisher optionally replaces GitHub comment publication
	// for the clarification channel.
	ClarificationPublisher collaboration.Publisher
	Snapshots              SnapshotAcquirer
	Installer              execution.SnapshotInstaller
	GitHub                 GitHubAPI
	Credentials            RepositoryCredentials
	Publisher              WorkspacePublisher
	// Publications reads publication artifacts when recovery reconciles
	// publish_changes. It is required.
	Publications     PublicationReconciler
	Workflow         WorkflowMutations
	Handoffs         HandoffReader
	GitRemoteBaseURL string
	Policies         role.PolicyCatalog
	RoleCatalog      role.Catalog
}

// Provider implements the GitHub capability providers of a static gateway
// composition. It holds the per-Turn publication progress of its tools until
// the gateway releases each drained registration.
type Provider struct {
	clarificationPublisher collaboration.Publisher
	snapshots              SnapshotAcquirer
	installer              execution.SnapshotInstaller
	github                 GitHubAPI
	credentials            RepositoryCredentials
	publisher              WorkspacePublisher
	publications           PublicationReconciler
	workflow               WorkflowMutations
	handoffs               HandoffReader
	remoteBase             gitremote.BaseURL
	policies               role.PolicyCatalog
	roleCatalog            role.Catalog

	publicationMutex  sync.Mutex
	publicationLocks  map[publicationTurn]*sync.Mutex
	publishedHeads    map[publicationTurn]publicationHead
	plannedHeads      map[publicationPlan]string
	restoredMutations map[publicationTurn]map[string][sha256.Size]byte
}

type publicationTurn struct {
	assignmentID string
	turnID       string
	epoch        int64
}

type publicationPlan struct {
	turn        publicationTurn
	toolName    string
	operationID string
}

type publicationHead struct {
	head         string
	branchExists bool
	pullRequest  *PullRequestScope
}

var (
	_ mcp.TurnReleaser   = (*Provider)(nil)
	_ GitHubAPI          = (*githubapi.APIClient)(nil)
	_ WorkspacePublisher = (*workspace.Lifecycle)(nil)
)

// nilDependency reports a missing dependency, including a typed nil such as an
// unset *workspace.Lifecycle.
func nilDependency(value any) bool {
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

// HandoffTools are the handoff tools the provider serves a Role:
// get_handoff, and the Developer's request_review. The configurable
// coordinator consumes no handoff, so the built-in Role Policy grants
// neither (Q4, Q5); a composition that consumes the handoffs they record
// grants them explicitly.
func HandoffTools(roleID role.ID) []string {
	switch roleID {
	case role.Developer:
		return []string{mcp.ToolGetHandoff, mcp.ToolRequestReview}
	case role.Reviewer:
		return []string{mcp.ToolGetHandoff}
	}
	return nil
}

// handoffPolicies is the built-in Role Policy with every Role's handoff
// tools: the policy of a composition that names none, under which the
// provider authorizes every tool it serves a built-in Role. A production
// composition names the built-in Role Policy itself.
func handoffPolicies() role.PolicyCatalog {
	builtin := role.BuiltinPolicyCatalog()
	policies := make([]role.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		policy.MCPTools = append(slices.Clone(policy.MCPTools), HandoffTools(id)...)
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		panic(fmt.Sprintf("handoff Role Policy: %v", err))
	}
	return catalog
}

// NewProvider composes the provider. A configuration without Policies
// authorizes the built-in Role Policy with the handoff tools.
func NewProvider(config ProviderConfig) (*Provider, error) {
	if nilDependency(config.GitHub) || nilDependency(config.Credentials) || nilDependency(config.Publisher) ||
		nilDependency(config.Publications) || nilDependency(config.Workflow) {
		return nil, ErrInvalidProviderConfiguration
	}
	if len(config.Policies.Roles()) == 0 {
		config.Policies = handoffPolicies()
	}
	if len(config.RoleCatalog.IDs()) == 0 {
		config.RoleCatalog = role.BuiltinCatalog()
	}
	remoteBase, err := gitremote.ParseBaseURL(config.GitRemoteBaseURL)
	if err != nil {
		return nil, ErrInvalidProviderConfiguration
	}
	return &Provider{
		snapshots: config.Snapshots, installer: config.Installer, github: config.GitHub, credentials: config.Credentials, publisher: config.Publisher, publications: config.Publications,
		workflow: config.Workflow, remoteBase: remoteBase, policies: config.Policies, roleCatalog: config.RoleCatalog,
		handoffs: config.Handoffs, clarificationPublisher: config.ClarificationPublisher,
		publicationLocks: make(map[publicationTurn]*sync.Mutex), publishedHeads: make(map[publicationTurn]publicationHead),
		plannedHeads:      make(map[publicationPlan]string),
		restoredMutations: make(map[publicationTurn]map[string][sha256.Size]byte),
	}, nil
}

// execute performs one tool operation with the operations bound from its
// registration ports. It never receives the bearer token or lease credentials.
func (provider *Provider) execute(ctx context.Context, invocation mcp.Invocation, bound boundOperations) (json.RawMessage, error) {
	// Apply observation context only to read execution, leaving the caller's
	// immutable authority and all mutation planning untouched.
	if bound.readTarget != nil {
		if invocation.Class != mcp.ReadTool || !publicationBoundRead(invocation.Name) {
			return nil, mcp.ErrInvalidInvocation
		}
		observed := TurnScopeOf(invocation.Scope).Scope
		observed.HeadSHA, observed.PullRequest = bound.readTarget.HeadSHA, bound.readTarget.PullRequest
		invocation.Scope = invocation.Scope.Clone()
		invocation.Scope.Context = observed
	}
	tool, err := provider.validateInvocation(invocation)
	if err != nil {
		return nil, err
	}
	scope := TurnScopeOf(invocation.Scope)
	if prScopedRead(tool.Name) && scope.PullRequest == nil {
		return json.RawMessage(`{"status":"no_pr_target"}`), nil
	}
	switch tool.Name {
	case mcp.ToolRefreshDefaultBranch:
		return provider.refreshDefaultBranch(ctx, invocation, bound.installFence)
	case mcp.ToolGetHandoff:
		if provider.handoffs == nil {
			return nil, mcp.ErrToolDependency
		}
		handoff, err := provider.handoffs.GetReviewHandoff(ctx, scope.WorkflowID, scope.Repository.ID, scope.PullRequest.ID, scope.HeadSHA)
		if err != nil {
			return nil, mcp.ErrToolDependency
		}
		return json.Marshal(handoff)
	case mcp.ToolGetCheckRuns:
		return provider.getCIEvidence(ctx, invocation)
	case mcp.ToolGetCheckRunDiagnostics:
		return provider.getCheckRunDiagnostics(ctx, invocation)
	case mcp.ToolListCIRuns:
		return provider.listCIRuns(ctx, invocation)
	case mcp.ToolGetCIRun:
		return provider.getCIRun(ctx, invocation)
	case mcp.ToolGetCIJobLogs:
		return provider.getCIJobLogs(ctx, invocation)
	case mcp.ToolSearchCIJobLogs:
		return provider.searchCIJobLogs(ctx, invocation)
	case mcp.ToolRequestReview:
		return provider.requestReview(ctx, invocation)
	}
	credential, err := provider.credential(ctx, tool.Name, scope.Role, scope.Repository)
	if err != nil {
		if tool.Class == mcp.ReadTool {
			var diagnostic githubReadError
			if errors.As(err, &diagnostic) {
				return nil, diagnostic
			}
			return nil, githubReadError{failure: readFailure{code: "credential_unavailable", stage: "credential_acquisition", reason: "credential_unavailable"}}
		}
		return nil, mcp.ErrToolDependency
	}
	owner := scope.Repository.Owner
	repository := scope.Repository.Name
	issueNumber := int(scope.Issue.Number)
	pullRequestNumber := 0
	if scope.PullRequest != nil {
		pullRequestNumber = int(scope.PullRequest.Number)
	}

	var result any
	switch tool.Name {
	case mcp.ToolGetIssue:
		issue, callErr := provider.github.GetIssue(ctx, credential, owner, repository, issueNumber)
		if callErr != nil {
			return nil, newGitHubReadError(callErr)
		}
		if issue.ID != scope.Issue.ID || int64(issue.Number) != scope.Issue.Number {
			field := "issue.id"
			if issue.ID == scope.Issue.ID {
				field = "issue.number"
			}
			return nil, githubReadError{precondition: true, failure: readFailure{
				code: "read_precondition_failed", stage: "scoped_identity_validation", reason: "identity_mismatch", field: field,
			}}
		}
		result = issue
	case mcp.ToolListIssueComments:
		comments, callErr := provider.github.ListIssueComments(ctx, credential, owner, repository, issueNumber)
		if callErr != nil {
			return nil, newGitHubReadError(callErr)
		}
		result = comments
	case mcp.ToolGetPullRequest:
		pullRequest, callErr := provider.github.GetPullRequest(ctx, credential, owner, repository, pullRequestNumber)
		if callErr != nil {
			return nil, newGitHubReadError(callErr)
		}
		if !matchesScopedPullRequest(pullRequest, scope) {
			return nil, mcp.ErrToolPrecondition
		}
		result = pullRequest
	case mcp.ToolListPullRequestReviews:
		if err := provider.verifyReadPullRequest(ctx, credential, scope); err != nil {
			return nil, err
		}
		reviews, callErr := provider.github.ListPullRequestReviews(ctx, credential, owner, repository, pullRequestNumber)
		if callErr != nil {
			return nil, newGitHubReadError(callErr)
		}
		result = map[string]any{"head_sha": scope.HeadSHA, "reviews": reviews}
	case mcp.ToolListReviewThreads:
		if err := provider.verifyReadPullRequest(ctx, credential, scope); err != nil {
			return nil, err
		}
		threads, callErr := provider.github.ListReviewThreads(ctx, credential, owner, repository, pullRequestNumber)
		if callErr != nil {
			return nil, newGitHubReadError(callErr)
		}
		result = map[string]any{"head_sha": scope.HeadSHA, "threads": threads}
	case mcp.ToolPublishChanges:
		return provider.publishChanges(ctx, invocation, credential, bound.recordProposedTip)
	case mcp.ToolOpenPR:
		return provider.openPullRequest(ctx, invocation, credential)
	case mcp.ToolCommentOnIssue:
		return provider.commentOnIssue(ctx, invocation, credential)
	case mcp.ToolCommentOnPullRequest:
		return provider.commentOnPullRequest(ctx, invocation, credential)
	case mcp.ToolSubmitReview:
		return provider.submitReview(ctx, invocation, credential)
	default:
		return nil, mcp.ErrInvalidInvocation
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, mcp.ErrToolDependency
	}
	return encoded, nil
}

// planMutation validates a mutation and plans the expected head of a
// publication from this Turn's publication progress.
func (provider *Provider) planMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	scope := TurnScopeOf(invocation.Scope)
	tool, err := provider.validateInvocation(invocation)
	if err != nil {
		return mcp.MutationMetadata{}, err
	}
	if tool.Class != mcp.MutationTool {
		return mcp.MutationMetadata{}, mcp.ErrInvalidInvocation
	}
	metadata := invocation.Mutation
	if tool.Name == mcp.ToolPublishChanges || tool.Name == mcp.ToolOpenPR || tool.Name == mcp.ToolRequestReview {
		turnKey := publicationTurnKey(scope)
		planKey := publicationPlan{turn: turnKey, toolName: invocation.Name, operationID: invocation.OperationID}
		provider.publicationMutex.Lock()
		head, exists := provider.plannedHeads[planKey]
		if !exists {
			head = scope.HeadSHA
			if progress, published := provider.publishedHeads[turnKey]; published {
				head = progress.head
			}
			provider.plannedHeads[planKey] = head
		}
		provider.publicationMutex.Unlock()
		metadata.ExpectedSHA = head
	}
	return metadata, nil
}

// restoreMutationReplay validates durable ancestor evidence and restores only exact-turn derived publication state.
func (provider *Provider) restoreMutationReplay(_ context.Context, invocation mcp.Invocation, source PublicationRecord) error {
	scope := TurnScopeOf(invocation.Scope)
	if invocation.Name == mcp.ToolRefreshDefaultBranch {
		return mcp.ErrToolPrecondition
	}
	tool, err := provider.validateMutationReplay(invocation, source)
	if err != nil {
		return err
	}
	if tool.Name != mcp.ToolPublishChanges && tool.Name != mcp.ToolOpenPR && tool.Name != mcp.ToolRequestReview {
		return nil
	}

	turnKey := publicationTurnKey(scope)
	lock := provider.publicationLock(turnKey)
	lock.Lock()
	defer lock.Unlock()

	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	fingerprint := mutationReplayFingerprint(source)
	if restored := provider.restoredMutations[turnKey]; restored != nil {
		if previous, ok := restored[source.ID]; ok {
			if previous != fingerprint {
				return mcp.ErrToolPrecondition
			}
			return nil
		}
	}

	progress, exists := provider.publishedHeads[turnKey]
	if !exists {
		progress = publicationHead{head: scope.HeadSHA, branchExists: scope.PullRequest != nil || scope.BranchExists}
	}
	currentHead := progress.head
	if scope.PullRequest != nil {
		if progress.pullRequest != nil && *progress.pullRequest != *scope.PullRequest {
			return mcp.ErrToolPrecondition
		}
		if progress.pullRequest == nil {
			pullRequest := *scope.PullRequest
			progress.pullRequest = &pullRequest
		}
		progress.branchExists = true
	}
	if exists && progress.head != source.Metadata.ExpectedSHA && !scope.RecoveredPublication {
		return mcp.ErrToolPrecondition
	}

	switch tool.Name {
	case mcp.ToolPublishChanges:
		var result struct {
			Head    string `json:"head"`
			Branch  string `json:"branch"`
			Changed *bool  `json:"changed"`
		}
		if !decodeExactResult(source.Result, &result) || result.Changed == nil || !validRevision(result.Head) || result.Branch != scope.Branch ||
			source.HistoryPublication && *result.Changed && source.ProposedSHA == "" ||
			source.ProposedSHA != "" && (!*result.Changed || result.Head != source.ProposedSHA) ||
			*result.Changed && result.Head == source.Metadata.ExpectedSHA || !*result.Changed && result.Head != source.Metadata.ExpectedSHA {
			return mcp.ErrToolPrecondition
		}
		progress.head = result.Head
		progress.branchExists = progress.branchExists || *result.Changed || result.Head != scope.HeadSHA
	case mcp.ToolOpenPR:
		pullRequest, head, ok := restoredPullRequest(source.Result, source.Metadata.ExpectedSHA, scope)
		if !ok {
			return mcp.ErrToolPrecondition
		}
		if !sameOrMissingPullRequest(progress.pullRequest, pullRequest) {
			return mcp.ErrToolPrecondition
		}
		progress.head = head
		progress.branchExists = true
		if progress.pullRequest == nil {
			progress.pullRequest = pullRequest
		}
	case mcp.ToolRequestReview:
		var result struct {
			Outcome           string `json:"outcome"`
			PullRequestID     int64  `json:"pull_request_id"`
			PullRequestNumber int64  `json:"pull_request_number"`
			HeadSHA           string `json:"head_sha"`
		}
		if !decodeExactResult(source.Result, &result) {
			return mcp.ErrToolPrecondition
		}
		pullRequest := &PullRequestScope{ID: result.PullRequestID, Number: result.PullRequestNumber}
		if result.Outcome != "REVIEW_REQUESTED" || pullRequest.ID <= 0 || pullRequest.Number <= 0 ||
			result.HeadSHA != source.Metadata.ExpectedSHA || !sameOrMissingPullRequest(progress.pullRequest, pullRequest) {
			return mcp.ErrToolPrecondition
		}
		progress.head = result.HeadSHA
		progress.branchExists = true
		if progress.pullRequest == nil {
			progress.pullRequest = pullRequest
		}
	}
	if scope.RecoveredPublication {
		// The source result is historical evidence within the verified
		// publication. Replaying it cannot move the new Turn's authority back
		// from its bound head (or from a later publish in this Turn).
		progress.head = currentHead
	}

	provider.publishedHeads[turnKey] = progress
	if provider.restoredMutations[turnKey] == nil {
		provider.restoredMutations[turnKey] = make(map[string][sha256.Size]byte)
	}
	provider.restoredMutations[turnKey][source.ID] = fingerprint
	provider.plannedHeads[publicationPlan{turn: turnKey, toolName: source.ToolName, operationID: source.OperationID}] = source.Metadata.ExpectedSHA
	return nil
}

// ReleaseTurn retires mutation planning and publication state after the gateway drains the registration.
func (provider *Provider) ReleaseTurn(scope mcp.ToolScope) {
	turnKey := publicationTurnKey(TurnScopeOf(scope))
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	delete(provider.publicationLocks, turnKey)
	delete(provider.publishedHeads, turnKey)
	delete(provider.restoredMutations, turnKey)
	for planKey := range provider.plannedHeads {
		if planKey.turn == turnKey {
			delete(provider.plannedHeads, planKey)
		}
	}
}

func (provider *Provider) requestReview(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	scope := TurnScopeOf(invocation.Scope)
	var arguments struct {
		Summary string `json:"summary"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if strings.TrimSpace(arguments.Summary) == "" || !markerFree(arguments.Summary) {
		return nil, mcp.ErrInvalidInvocation
	}
	effectiveScope := scope
	if effectiveScope.PullRequest == nil {
		effectiveScope.PullRequest = provider.currentPullRequest(scope)
	}
	if effectiveScope.PullRequest == nil {
		return nil, mutationFailure{code: "pull_request_context_missing", message: "Pull Request context is missing for this turn"}
	}
	credential, err := provider.credential(ctx, mcp.ToolRequestReview, scope.Role, scope.Repository)
	if err != nil {
		return nil, mutationFailure{code: "github_observation_unavailable", message: "could not verify the Pull Request head"}
	}
	pullRequest, err := provider.github.GetPullRequest(ctx, credential, effectiveScope.Repository.Owner, effectiveScope.Repository.Name,
		int(effectiveScope.PullRequest.Number))
	if err != nil {
		return nil, githubObservationFailure(err)
	}
	head := provider.currentPublishedHead(scope)
	if pullRequest.ID != effectiveScope.PullRequest.ID || int64(pullRequest.Number) != effectiveScope.PullRequest.Number ||
		pullRequest.State != "open" || pullRequest.Head.Ref != effectiveScope.Branch || pullRequest.Head.SHA != head ||
		pullRequest.Base.Ref != effectiveScope.DefaultBranch {
		return nil, mutationFailure{code: FailurePullRequestHeadMismatch, message: "Pull Request head or identity changed during this turn"}
	}
	result, err := provider.workflow.RequestReview(ctx, RequestReviewMutation{
		Scope: effectiveScope, OperationID: invocation.OperationID,
		HeadSHA: head, Summary: arguments.Summary,
	})
	result, err = canonicalWorkflowResult(result, err)
	if err != nil {
		return nil, err
	}
	footer, err := provider.reservedFooter(scope, invocation.Arguments)
	if err != nil {
		return nil, err
	}
	marker, err := operationMarker(invocation)
	if err != nil {
		return nil, err
	}
	body := githubapi.AppendSignature(reviewHandoffBody(arguments.Summary, head), footer)
	if err := checkSignedBodyLength(body, marker); err != nil {
		return nil, err
	}
	comment, err := provider.github.CreatePullRequestComment(ctx, credential, effectiveScope.Repository.Owner, effectiveScope.Repository.Name,
		int(effectiveScope.PullRequest.Number), githubapi.CommentRequest{Body: body, Marker: marker})
	if err != nil {
		return nil, classifyGitHubMutationError(err)
	}
	if comment.ID <= 0 || comment.NodeID == "" || comment.HTMLURL == "" || comment.Body != githubapi.JoinBodyParts(body, marker) {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	return result, nil
}

// Keep this format stable for reconciliation of persisted review handoffs.
func reviewHandoffBody(summary, head string) string {
	return fmt.Sprintf("## Review handoff\n\nHead: `%s`\n\n%s", head, summary)
}

func canonicalWorkflowResult(result json.RawMessage, err error) (json.RawMessage, error) {
	if err != nil {
		if mcp.IsOutcomeUnknown(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, mcp.OutcomeUnknown(mcp.ErrToolDependency)
		}
		return nil, mcp.ErrToolDependency
	}
	canonical, canonicalErr := mcp.CanonicalJSON(result)
	if canonicalErr != nil {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(canonical, &object) != nil || len(object) == 0 {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	return canonical, nil
}

func (provider *Provider) openPullRequest(ctx context.Context, invocation mcp.Invocation, credential string) (json.RawMessage, error) {
	scope := TurnScopeOf(invocation.Scope)
	if provider.currentPullRequest(scope) != nil {
		return nil, mutationFailure{code: "pull_request_already_bound", message: "Pull Request is already bound to this turn"}
	}
	var arguments struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if !markerFree(arguments.Body) {
		return nil, mcp.ErrInvalidInvocation
	}
	marker, err := operationMarker(invocation)
	if err != nil {
		return nil, err
	}
	expectedHead := provider.currentPublishedHead(scope)
	pullRequest, err := provider.github.OpenPullRequest(ctx, credential, scope.Repository.Owner, scope.Repository.Name, githubapi.OpenPullRequestRequest{
		Title: arguments.Title, Body: arguments.Body, Head: scope.Branch, Base: scope.DefaultBranch,
		IssueNumber: int(scope.Issue.Number), Marker: marker,
	})
	if err != nil {
		return nil, classifyGitHubMutationError(err)
	}
	if pullRequest.ID <= 0 || pullRequest.NodeID == "" || pullRequest.Number <= 0 || pullRequest.Head.Ref != scope.Branch ||
		pullRequest.Head.SHA != expectedHead || pullRequest.Base.Ref != scope.DefaultBranch || pullRequest.HTMLURL == "" {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	result, err := encodePullRequestResult(pullRequest, scope.Repository)
	if err != nil {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	provider.recordOpenedPullRequest(scope, pullRequest)
	return result, nil
}

func (provider *Provider) commentOnIssue(ctx context.Context, invocation mcp.Invocation, credential string) (json.RawMessage, error) {
	return provider.createIssueComment(ctx, invocation, credential, false)
}

func (provider *Provider) commentOnPullRequest(ctx context.Context, invocation mcp.Invocation, credential string) (json.RawMessage, error) {
	if TurnScopeOf(invocation.Scope).PullRequest == nil {
		return nil, mcp.ErrInvalidInvocation
	}
	return provider.createIssueComment(ctx, invocation, credential, true)
}

// createIssueComment publishes one signed comment to the scoped Issue or,
// for pullRequest, to the scoped Pull Request conversation. Both surfaces
// share footer selection, marker creation, signing, and length checks so
// they cannot drift apart.
func (provider *Provider) createIssueComment(ctx context.Context, invocation mcp.Invocation, credential string, pullRequest bool) (json.RawMessage, error) {
	scope := TurnScopeOf(invocation.Scope)
	var arguments struct {
		Body string `json:"body"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if !markerFree(arguments.Body) {
		return nil, mcp.ErrInvalidInvocation
	}
	footer, err := provider.reservedFooter(scope, invocation.Arguments)
	if err != nil {
		return nil, err
	}
	marker, err := operationMarker(invocation)
	if err != nil {
		return nil, err
	}
	signed := githubapi.AppendSignature(arguments.Body, footer)
	if err := checkSignedBodyLength(signed, marker); err != nil {
		return nil, err
	}
	number := int(scope.Issue.Number)
	if pullRequest {
		number = int(scope.PullRequest.Number)
	}
	var comment githubapi.IssueComment
	if pullRequest {
		comment, err = provider.github.CreatePullRequestComment(ctx, credential, scope.Repository.Owner, scope.Repository.Name,
			number, githubapi.CommentRequest{Body: signed, Marker: marker})
	} else {
		comment, err = provider.github.CreateIssueComment(ctx, credential, scope.Repository.Owner, scope.Repository.Name,
			number, githubapi.CommentRequest{Body: signed, Marker: marker})
	}
	if err != nil {
		return nil, classifyGitHubMutationError(err)
	}
	return encodeCommentResult(comment)
}

func (provider *Provider) submitReview(ctx context.Context, invocation mcp.Invocation, credential string) (json.RawMessage, error) {
	scope := TurnScopeOf(invocation.Scope)
	policy, ok := provider.policies.Lookup(scope.Role)
	authority, granted := policy.CredentialAuthorityForTool(mcp.ToolSubmitReview)
	if !ok || !granted || authority != role.ReviewerAuthority || scope.PullRequest == nil {
		return nil, mcp.ErrToolNotAuthorized
	}
	history, ok := invocation.Ports.(ReviewHistoryPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	alreadySubmitted, err := history.HasPriorSuccessfulReview(ctx)
	if err != nil {
		return nil, mcp.ErrToolDependency
	}
	if alreadySubmitted {
		return nil, mcp.ErrToolPrecondition
	}
	var arguments struct {
		Event    githubapi.ReviewEvent    `json:"event"`
		Body     string                   `json:"body"`
		Comments []reviewCommentArguments `json:"comments"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil ||
		(arguments.Event != githubapi.ReviewApprove && arguments.Event != githubapi.ReviewRequestChanges) {
		return nil, mcp.ErrInvalidInvocation
	}
	if arguments.Event == githubapi.ReviewRequestChanges && strings.TrimSpace(arguments.Body) == "" && len(arguments.Comments) == 0 {
		return nil, mcp.ErrInvalidInvocation
	}
	if !markerFree(arguments.Body) {
		return nil, mcp.ErrInvalidInvocation
	}
	for _, comment := range arguments.Comments {
		if !markerFree(comment.Body) {
			return nil, mcp.ErrInvalidInvocation
		}
	}
	footer, err := provider.reservedFooter(scope, invocation.Arguments)
	if err != nil {
		return nil, err
	}
	current, err := provider.github.GetPullRequest(ctx, credential, scope.Repository.Owner, scope.Repository.Name,
		int(scope.PullRequest.Number))
	if err != nil {
		return nil, mcp.ErrToolDependency
	}
	if !matchesScopedPullRequest(current, scope) {
		return nil, mcp.ErrToolPrecondition
	}
	files, err := provider.github.ListPullRequestFiles(ctx, credential, scope.Repository.Owner, scope.Repository.Name,
		int(scope.PullRequest.Number))
	if err != nil {
		return nil, mcp.ErrToolDependency
	}
	if !reviewCommentsMatchFiles(arguments.Comments, files) {
		return nil, mcp.ErrToolPrecondition
	}
	signedBody := githubapi.AppendSignature(arguments.Body, footer)
	reviewBody, err := githubapi.EnsureMarker(signedBody, githubapi.Marker{
		WorkflowID: scope.WorkflowID, AgentParticipantID: invocation.Scope.AgentParticipantID, OperationID: invocation.OperationID,
	})
	if err != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if err := githubapi.CheckFinalBodyLength(reviewBody); err != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	comments := make([]githubapi.ReviewCommentRequest, len(arguments.Comments))
	for index, comment := range arguments.Comments {
		signedComment := githubapi.AppendSignature(comment.Body, footer)
		if err := checkSignedBodyLength(signedComment, ""); err != nil {
			return nil, err
		}
		comments[index] = githubapi.ReviewCommentRequest{
			Path: comment.Path, Body: signedComment, Line: comment.Line, Side: comment.Side,
			StartLine: comment.StartLine, StartSide: comment.StartSide,
		}
	}
	review, err := provider.github.SubmitReview(ctx, credential, scope.Repository.Owner, scope.Repository.Name,
		int(scope.PullRequest.Number), githubapi.ReviewRequest{
			Body: reviewBody, CommitID: scope.HeadSHA, Event: arguments.Event, Comments: comments,
		})
	if err != nil {
		return nil, classifyGitHubMutationError(err)
	}
	expectedState := "APPROVED"
	if arguments.Event == githubapi.ReviewRequestChanges {
		expectedState = "CHANGES_REQUESTED"
	}
	if review.ID <= 0 || review.NodeID == "" || review.User.ID <= 0 || review.CommitID != scope.HeadSHA || review.State != expectedState || review.HTMLURL == "" {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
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

type reviewDiffHunk struct {
	leftStart, leftCount   int
	rightStart, rightCount int
	leftLines, rightLines  map[int]struct{}
}

type reviewCommentArguments struct {
	Path      string               `json:"path"`
	Body      string               `json:"body"`
	Line      int                  `json:"line"`
	Side      githubapi.ReviewSide `json:"side"`
	StartLine int                  `json:"start_line"`
	StartSide githubapi.ReviewSide `json:"start_side"`
}

func reviewCommentsMatchFiles(comments []reviewCommentArguments, files []githubapi.PullRequestFile) bool {
	patches := make(map[string]*string, len(files))
	duplicates := make(map[string]bool)
	for _, file := range files {
		if _, exists := patches[file.Filename]; exists {
			duplicates[file.Filename] = true
		}
		patches[file.Filename] = file.Patch
	}
	parsed := make(map[string][]reviewDiffHunk)
	for _, comment := range comments {
		patch, exists := patches[comment.Path]
		if !exists || duplicates[comment.Path] || patch == nil {
			return false
		}
		hunks, parsedAlready := parsed[comment.Path]
		if !parsedAlready {
			var valid bool
			hunks, valid = parseReviewDiffHunks(*patch)
			if !valid {
				return false
			}
			parsed[comment.Path] = hunks
		}
		startLine := comment.Line
		if comment.StartLine == 0 {
			if comment.StartSide != "" {
				return false
			}
		} else {
			if comment.StartSide != comment.Side || comment.StartLine >= comment.Line {
				return false
			}
			startLine = comment.StartLine
		}
		if !reviewRangeInHunk(hunks, comment.Side, startLine, comment.Line) {
			return false
		}
	}
	return true
}

func reviewRangeInHunk(hunks []reviewDiffHunk, side githubapi.ReviewSide, start, end int) bool {
	if start <= 0 || end < start {
		return false
	}
	for _, hunk := range hunks {
		lines := hunk.rightLines
		if side == githubapi.ReviewSideLeft {
			lines = hunk.leftLines
		} else if side != githubapi.ReviewSideRight {
			return false
		}
		valid := true
		for line := start; line <= end; line++ {
			if _, exists := lines[line]; !exists {
				valid = false
				break
			}
		}
		if valid {
			return true
		}
	}
	return false
}

func parseReviewDiffHunks(patch string) ([]reviewDiffHunk, bool) {
	var hunks []reviewDiffHunk
	var current reviewDiffHunk
	leftLines, rightLines := 0, 0
	inHunk, changed, previousBody := false, false, false
	finishHunk := func() bool {
		if !inHunk || leftLines != current.leftCount || rightLines != current.rightCount || !changed {
			return false
		}
		hunks = append(hunks, current)
		return true
	}
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "@@") {
			if inHunk && !finishHunk() {
				return nil, false
			}
			var valid bool
			current, valid = parseReviewDiffHunkHeader(line)
			if !valid {
				return nil, false
			}
			current.leftLines = make(map[int]struct{})
			current.rightLines = make(map[int]struct{})
			leftLines, rightLines = 0, 0
			inHunk, changed, previousBody = true, false, false
			continue
		}
		if !inHunk {
			return nil, false
		}
		if line == `\ No newline at end of file` {
			if !previousBody {
				return nil, false
			}
			previousBody = false
			continue
		}
		if line == "" {
			return nil, false
		}
		switch line[0] {
		case ' ':
			leftLines++
			rightLines++
			current.rightLines[current.rightStart+rightLines-1] = struct{}{}
		case '-':
			leftLines++
			current.leftLines[current.leftStart+leftLines-1] = struct{}{}
			changed = true
		case '+':
			rightLines++
			current.rightLines[current.rightStart+rightLines-1] = struct{}{}
			changed = true
		default:
			return nil, false
		}
		if leftLines > current.leftCount || rightLines > current.rightCount {
			return nil, false
		}
		previousBody = true
	}
	if !finishHunk() {
		return nil, false
	}
	return hunks, true
}

func parseReviewDiffHunkHeader(header string) (reviewDiffHunk, bool) {
	if !strings.HasPrefix(header, "@@ -") {
		return reviewDiffHunk{}, false
	}
	left, remainder, found := strings.Cut(strings.TrimPrefix(header, "@@ -"), " +")
	if !found {
		return reviewDiffHunk{}, false
	}
	right, suffix, found := strings.Cut(remainder, " @@")
	if !found || suffix != "" && !strings.HasPrefix(suffix, " ") {
		return reviewDiffHunk{}, false
	}
	leftStart, leftCount, leftValid := parseReviewDiffRange(left)
	rightStart, rightCount, rightValid := parseReviewDiffRange(right)
	return reviewDiffHunk{leftStart: leftStart, leftCount: leftCount, rightStart: rightStart, rightCount: rightCount}, leftValid && rightValid
}

func parseReviewDiffRange(value string) (int, int, bool) {
	startValue, countValue, hasCount := strings.Cut(value, ",")
	if !validReviewDiffDecimal(startValue) || hasCount && !validReviewDiffDecimal(countValue) {
		return 0, 0, false
	}
	start, err := strconv.Atoi(startValue)
	if err != nil {
		return 0, 0, false
	}
	count := 1
	if hasCount {
		count, err = strconv.Atoi(countValue)
		if err != nil {
			return 0, 0, false
		}
	}
	return start, count, start > 0 || start == 0 && count == 0
}

func validReviewDiffDecimal(value string) bool {
	if value == "" || len(value) > 1 && value[0] == '0' {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func operationMarker(invocation mcp.Invocation) (string, error) {
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: TurnScopeOf(invocation.Scope).WorkflowID, AgentParticipantID: invocation.Scope.AgentParticipantID, OperationID: invocation.OperationID,
	})
	if err != nil {
		return "", mcp.ErrInvalidInvocation
	}
	return marker, nil
}

func markerFree(body string) bool {
	inspection := githubapi.InspectMarkers(body)
	return !inspection.Untrusted && len(inspection.Markers) == 0
}

// stripReservedSignatureArgument removes the server-owned signature footer
// before public input validation. Agent input cannot carry the field (the
// public schema rejects it at the gateway); only gateway-persisted
// reservations reach the backend with it present. Identity comparison shares
// the single canonical interpretation of WithoutReservationSignature.
func stripReservedSignatureArgument(invocation mcp.Invocation) json.RawMessage {
	if !signedPublicationTool(invocation.Name) {
		return invocation.Arguments
	}
	stripped := WithoutReservationSignature(invocation.Name, invocation.Arguments)
	if len(stripped) == 0 {
		return invocation.Arguments
	}
	return stripped
}

// reservedFooter returns the footer to publish. A reservation-persisted
// footer is authoritative: it is the exact value recovery reconciles
// against, including an explicitly empty footer for legacy unsigned
// reservations reused across turns. Without one (direct calls only), it is
// derived from the validated scope identity, rejecting a missing name.
func (provider *Provider) reservedFooter(scope TurnScope, args json.RawMessage) (string, error) {
	var object map[string]json.RawMessage
	if json.Unmarshal(args, &object) == nil {
		if raw, ok := object["signature"]; ok {
			var footer string
			if json.Unmarshal(raw, &footer) != nil {
				return "", mcp.ErrInvalidInvocation
			}
			return footer, nil
		}
	}
	if scope.AgentProfileName == "" {
		return "", mcp.ErrInvalidInvocation
	}
	return githubapi.RenderSignature(scope.AgentProfileName, provider.displayName(scope)), nil
}

func (provider *Provider) displayName(scope TurnScope) string {
	if scope.RoleDisplayName != "" {
		return scope.RoleDisplayName
	}
	if metadata, ok := provider.roleCatalog.Lookup(role.ID(scope.Role)); ok && metadata.DisplayName != "" {
		return metadata.DisplayName
	}
	return string(scope.Role)
}

func checkSignedBodyLength(signedBody, marker string) error {
	if err := githubapi.CheckPostedBodyLength(signedBody, marker); err != nil {
		return mcp.ErrInvalidInvocation
	}
	return nil
}

func encodeCommentResult(comment githubapi.IssueComment) (json.RawMessage, error) {
	if comment.ID <= 0 || comment.NodeID == "" || comment.HTMLURL == "" {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	return json.Marshal(struct {
		CommentID int64  `json:"comment_id"`
		NodeID    string `json:"node_id"`
		HTMLURL   string `json:"html_url"`
	}{comment.ID, comment.NodeID, comment.HTMLURL})
}

func classifyGitHubMutationError(err error) error {
	if mcp.IsOutcomeUnknown(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, githubapi.ErrInvalidAPIResponse) {
		return mcp.OutcomeUnknown(mcp.ErrToolDependency)
	}
	var transient *githubapi.TransientError
	var transport net.Error
	if errors.As(err, &transient) || errors.As(err, &transport) {
		return mcp.OutcomeUnknown(mcp.ErrToolDependency)
	}
	return githubMutationFailure(err)
}

func (provider *Provider) currentPublishedHead(scope TurnScope) string {
	turnKey := publicationTurnKey(scope)
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	if progress, ok := provider.publishedHeads[turnKey]; ok {
		return progress.head
	}
	return scope.HeadSHA
}

func (provider *Provider) currentPullRequest(scope TurnScope) *PullRequestScope {
	turnKey := publicationTurnKey(scope)
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	progress, ok := provider.publishedHeads[turnKey]
	if !ok || progress.pullRequest == nil {
		return nil
	}
	pullRequest := *progress.pullRequest
	return &pullRequest
}

func (provider *Provider) recordOpenedPullRequest(scope TurnScope, pullRequest githubapi.PullRequest) {
	turnKey := publicationTurnKey(scope)
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	progress, ok := provider.publishedHeads[turnKey]
	if !ok {
		progress = publicationHead{head: scope.HeadSHA}
	}
	progress.head = pullRequest.Head.SHA
	progress.branchExists = true
	progress.pullRequest = &PullRequestScope{ID: pullRequest.ID, Number: int64(pullRequest.Number)}
	provider.publishedHeads[turnKey] = progress
}

func publicationTurnKey(scope TurnScope) publicationTurn {
	return publicationTurn{assignmentID: scope.AgentParticipantID, turnID: scope.AgentTurnID, epoch: scope.ExecutionEpoch}
}

func (provider *Provider) publishChanges(ctx context.Context, invocation mcp.Invocation, credential string, recordProposedTip func(context.Context, string) error) (json.RawMessage, error) {
	scope := TurnScopeOf(invocation.Scope)
	turnKey := publicationTurnKey(scope)
	lock := provider.publicationLock(turnKey)
	lock.Lock()
	defer lock.Unlock()

	provider.publicationMutex.Lock()
	progress, exists := provider.publishedHeads[turnKey]
	provider.publicationMutex.Unlock()
	if !exists {
		progress = publicationHead{head: scope.HeadSHA, branchExists: scope.PullRequest != nil || scope.BranchExists}
	}
	expectedOldHead := ""
	if progress.branchExists {
		expectedOldHead = progress.head
	}
	repositoryURL, err := provider.remoteBase.RepositoryURL(scope.Repository.Owner, scope.Repository.Name)
	if err != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	result, err := provider.publisher.Publish(ctx, workspace.Publication{
		AssignmentID:  invocation.Scope.AgentParticipantID,
		RepositoryURL: repositoryURL,
		Credential:    credential, BaseRevision: progress.head, ExpectedOldHead: expectedOldHead,
		Branch: scope.Branch, DefaultBranch: scope.DefaultBranch,
		RecordProposedTip: recordProposedTip,
		Capture: execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: execution.Key{
			RuntimeProfileName: invocation.Scope.RuntimeProfileName, RuntimeProfileVersion: invocation.Scope.RuntimeProfileVersion,
			AssignmentID: invocation.Scope.AgentParticipantID, AgentSessionID: invocation.Scope.AgentSessionID,
			AgentTurnID: invocation.Scope.AgentTurnID, ExecutionEpoch: invocation.Scope.ExecutionEpoch,
		}, Seed: scope.HeadSHA}, OperationID: invocation.OperationID, Purpose: execution.PublicationCapture},
	})
	if err != nil {
		if errors.Is(err, workspace.ErrPushRejected) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, mcp.OutcomeUnknown(mcp.ErrToolDependency)
		}
		if errors.Is(err, workspace.ErrUnexpectedHead) {
			return nil, publicationHeadFailure(err)
		}
		if errors.Is(err, workspace.ErrTreeMismatch) {
			return nil, mutationFailure{code: "publication_tree_mismatch", message: "workspace and publication trees differ"}
		}
		if errors.Is(err, workspace.ErrUncommittedWorkspace) {
			return nil, mutationFailure{code: "publication_uncommitted_workspace", message: "commit staged, unstaged, and untracked changes before publishing"}
		}
		if errors.Is(err, workspace.ErrInvalidPublicationHistory) {
			return nil, mutationFailure{code: "publication_invalid_history", message: "commit history must descend from the scoped head and merge only the verified default branch"}
		}
		return nil, mutationFailure{code: "publication_dependency_failed", message: "publication could not be prepared"}
	}
	if !validRevision(result.Head) || result.Changed && result.Head == progress.head || !result.Changed && result.Head != progress.head {
		return nil, mcp.OutcomeUnknown(mcp.ErrToolPrecondition)
	}
	progress.head = result.Head
	progress.branchExists = progress.branchExists || result.Changed
	provider.publicationMutex.Lock()
	provider.publishedHeads[turnKey] = progress
	provider.publicationMutex.Unlock()
	return json.Marshal(struct {
		Head    string `json:"head"`
		Branch  string `json:"branch"`
		Changed bool   `json:"changed"`
	}{Head: result.Head, Branch: scope.Branch, Changed: result.Changed})
}

func (provider *Provider) publicationLock(turnKey publicationTurn) *sync.Mutex {
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	lock := provider.publicationLocks[turnKey]
	if lock == nil {
		lock = &sync.Mutex{}
		provider.publicationLocks[turnKey] = lock
	}
	return lock
}

func (provider *Provider) validateMutationReplay(invocation mcp.Invocation, source PublicationRecord) (mcp.ToolDefinition, error) {
	tool, err := provider.validateInvocation(invocation)
	if err != nil || tool.Class != mcp.MutationTool || source.State != mcp.MutationSucceeded ||
		source.ID == "" || invocation.OperationID != source.ID || source.Provenance.AgentTurnID == "" ||
		source.Provenance.AgentTurnID == invocation.Scope.AgentTurnID || source.Provenance.ExecutionEpoch <= 0 ||
		source.ToolName != invocation.Name || !mcp.ValidOperationID(source.OperationID) {
		return mcp.ToolDefinition{}, mcp.ErrInvalidInvocation
	}
	operationID, err := mcp.OperationIDArgument(invocation.Arguments)
	if err != nil || operationID != source.OperationID {
		return mcp.ToolDefinition{}, mcp.ErrInvalidInvocation
	}
	request, err := mcp.CanonicalJSON(source.Arguments)
	if err != nil || !bytes.Equal(request, source.Arguments) || !bytes.Equal(request, invocation.Arguments) {
		return mcp.ToolDefinition{}, mcp.ErrInvalidInvocation
	}
	result, err := mcp.CanonicalJSON(source.Result)
	var object map[string]json.RawMessage
	if err != nil || json.Unmarshal(result, &object) != nil || len(object) == 0 {
		return mcp.ToolDefinition{}, mcp.ErrToolPrecondition
	}
	expected := replayMetadataForScope(invocation.Name, TurnScopeOf(invocation.Scope))
	if invocation.Name == mcp.ToolRequestReview && source.Metadata.ExternalService == "omnigrex" {
		// Completed pre-publication handoffs remain historical internal intents.
		expected.ExternalService = "omnigrex"
	}
	if invocation.Mutation != source.Metadata || source.Metadata.ExternalService != expected.ExternalService ||
		source.Metadata.ExternalResourceID != expected.ExternalResourceID {
		return mcp.ToolDefinition{}, mcp.ErrToolPrecondition
	}
	publicationMutation := invocation.Name == mcp.ToolPublishChanges || invocation.Name == mcp.ToolOpenPR || invocation.Name == mcp.ToolRequestReview
	if publicationMutation {
		if !validRevision(source.Metadata.ExpectedSHA) {
			return mcp.ToolDefinition{}, mcp.ErrToolPrecondition
		}
	} else if source.Metadata.ExpectedSHA != expected.ExpectedSHA {
		return mcp.ToolDefinition{}, mcp.ErrToolPrecondition
	}
	return tool, nil
}

func mutationReplayFingerprint(source PublicationRecord) [sha256.Size]byte {
	result, _ := mcp.CanonicalJSON(source.Result)
	encoded, _ := json.Marshal(struct {
		AgentTurnID        string          `json:"agent_turn_id"`
		ExecutionEpoch     int64           `json:"execution_epoch"`
		OperationID        string          `json:"operation_id"`
		ToolName           string          `json:"tool_name"`
		Request            json.RawMessage `json:"request"`
		ExternalService    string          `json:"external_service"`
		ExternalResourceID string          `json:"external_resource_id"`
		ExpectedSHA        string          `json:"expected_sha"`
		ProposedSHA        string          `json:"proposed_sha"`
		Result             json.RawMessage `json:"result"`
	}{source.Provenance.AgentTurnID, source.Provenance.ExecutionEpoch, source.OperationID, source.ToolName, source.Arguments,
		source.Metadata.ExternalService, source.Metadata.ExternalResourceID, source.Metadata.ExpectedSHA, source.ProposedSHA, result})
	return sha256.Sum256(encoded)
}

func replayMetadataForScope(tool string, scope TurnScope) mcp.MutationMetadata {
	metadata := mcp.MutationMetadata{ExternalService: "github"}
	switch tool {
	case mcp.ToolPublishChanges:
		metadata.ExternalService = "git"
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s", scope.Repository.ID, scope.Branch)
		metadata.ExpectedSHA = scope.HeadSHA
	case mcp.ToolOpenPR:
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s:%s", scope.Repository.ID, scope.Branch, scope.DefaultBranch)
		metadata.ExpectedSHA = scope.HeadSHA
	case mcp.ToolRequestReview:
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s", scope.Repository.ID, scope.Branch)
		metadata.ExpectedSHA = scope.HeadSHA
	case mcp.ToolSubmitReview, mcp.ToolCommentOnPullRequest:
		if scope.PullRequest != nil {
			metadata.ExternalResourceID = fmt.Sprintf("%d:%d", scope.Repository.ID, scope.PullRequest.ID)
		}
		metadata.ExpectedSHA = scope.HeadSHA
	case mcp.ToolCommentOnIssue:
		metadata.ExternalResourceID = fmt.Sprintf("%d:%d", scope.Repository.ID, scope.Issue.ID)
	}
	return metadata
}

func restoredPullRequest(raw json.RawMessage, expectedHead string, scope TurnScope) (*PullRequestScope, string, bool) {
	result, err := publication.DecodeOpenResult(raw)
	if err != nil || result.HeadSHA != expectedHead || result.RepositoryID != scope.Repository.ID || result.RepositoryOwner != scope.Repository.Owner || result.RepositoryName != scope.Repository.Name || result.HeadRef != scope.Branch || result.BaseRef != scope.DefaultBranch {
		return nil, "", false
	}
	return &PullRequestScope{ID: result.PullRequestID, Number: result.Number}, result.HeadSHA, true
}

func sameOrMissingPullRequest(current, restored *PullRequestScope) bool {
	return current == nil || restored != nil && *current == *restored
}

func decodeExactResult(raw json.RawMessage, destination any) bool {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(destination) == nil && decoder.Decode(&struct{}{}) == io.EOF
}

func (provider *Provider) validateInvocation(invocation mcp.Invocation) (mcp.ToolDefinition, error) {
	tool, found := definition(invocation.Name)
	if !found {
		return mcp.ToolDefinition{}, mcp.ErrToolNotAuthorized
	}
	if err := provider.ValidateInvocation(invocation, tool); err != nil {
		return mcp.ToolDefinition{}, err
	}
	return tool, nil
}

// ValidateInvocation applies the provider's Role Policy and GitHub scope
// validation to one invocation of tool. A tool of another group that observes
// GitHub through Observe validates its invocations with it first.
func (provider *Provider) ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error {
	scope := TurnScopeOf(invocation.Scope)
	policy, policyFound := provider.policies.Lookup(scope.Role)
	if tool.Name != invocation.Name || !policyFound || tool.Class != invocation.Class || !slices.Contains(policy.MCPTools, invocation.Name) {
		return mcp.ErrToolNotAuthorized
	}
	// The signature footer is server-owned: the gateway persists it in the
	// reservation after validating agent input, so it is kept out of the
	// public tool schema and stripped before input validation. Publication
	// below uses the reservation value verbatim.
	if mcp.ValidateArguments(stripReservedSignatureArgument(invocation), tool.InputSchema) != nil || !validToolScope(policy, scope) {
		return mcp.ErrInvalidInvocation
	}
	if !scopeAllowsBackendTool(scope, invocation.Name) {
		return mcp.ErrToolPrecondition
	}
	if tool.Class == mcp.MutationTool {
		if _, err := mcp.OperationIDArgument(invocation.Arguments); err != nil || !mcp.ValidOperationID(invocation.OperationID) {
			return mcp.ErrInvalidInvocation
		}
	} else if invocation.OperationID != "" {
		return mcp.ErrInvalidInvocation
	}
	return nil
}

func validToolScope(policy role.Policy, scope TurnScope) bool {
	valid := scope.WorkflowID != "" && scope.AgentParticipantID != "" && scope.AgentSessionID != "" && scope.AgentTurnID != "" &&
		scope.ExecutionEpoch > 0 && policy.Role == scope.Role &&
		scope.Repository.ID > 0 && validRepositoryPart(scope.Repository.Owner) && validRepositoryPart(scope.Repository.Name) &&
		scope.Issue.ID > 0 && scope.Issue.Number > 0 && scope.Issue.Number <= int64(^uint(0)>>1) &&
		ValidBranchResourceName(scope.Branch) && ValidBranchResourceName(scope.DefaultBranch) && validRevision(scope.HeadSHA) && !scope.TurnCreatedAt.IsZero()
	if !valid || scope.PullRequest != nil && (scope.PullRequest.ID <= 0 || scope.PullRequest.Number <= 0 || scope.PullRequest.Number > int64(^uint(0)>>1)) {
		return false
	}
	return !policy.RequiresChangeProposal || scope.PullRequest != nil
}

func validRepositoryPart(value string) bool {
	return strings.TrimSpace(value) == value && value != "" && !strings.ContainsAny(value, "/\\")
}

func validRevision(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			lower := character | 0x20
			if lower < 'a' || lower > 'f' {
				return false
			}
		}
	}
	return true
}

func scopeAllowsBackendTool(scope TurnScope, tool string) bool {
	switch tool {
	case mcp.ToolSubmitReview, mcp.ToolCommentOnPullRequest:
		return scope.PullRequest != nil && scope.PullRequest.ID > 0 && scope.PullRequest.Number > 0 && scope.PullRequest.Number <= int64(^uint(0)>>1)
	case mcp.ToolOpenPR:
		return scope.PullRequest == nil
	default:
		return true
	}
}

func matchesScopedPullRequest(pullRequest githubapi.PullRequest, scope TurnScope) bool {
	return scope.PullRequest != nil && pullRequest.ID == scope.PullRequest.ID && int64(pullRequest.Number) == scope.PullRequest.Number &&
		pullRequest.Head.SHA == scope.HeadSHA && pullRequest.Head.Ref == scope.Branch && pullRequest.Base.Ref == scope.DefaultBranch
}

func (provider *Provider) credential(ctx context.Context, tool string, roleID role.ID, repository RepositoryScope) (string, error) {
	var credential string
	var err error
	policy, ok := provider.policies.Lookup(roleID)
	if !ok {
		return "", mcp.ErrToolDependency
	}
	authority, granted := policy.CredentialAuthorityForTool(tool)
	if !granted {
		return "", mcp.ErrToolDependency
	}
	if authority == role.ReviewerAuthority {
		credential, err = provider.credentials.ReviewerCredential(ctx, repository)
	} else {
		credential, err = provider.credentials.DeveloperCredential(ctx, repository)
	}
	if err != nil || credential == "" {
		if reason := githubapi.CancellationReason(err); reason != "" {
			return "", githubReadError{failure: readFailure{code: reason, stage: "credential_acquisition", reason: reason}}
		}
		return "", mcp.ErrToolDependency
	}
	for _, character := range credential {
		if character > unicode.MaxASCII || unicode.IsSpace(character) || unicode.IsControl(character) {
			return "", mcp.ErrToolDependency
		}
	}
	return credential, nil
}

func (provider *Provider) String() string {
	return fmt.Sprintf("GitHub capability provider for %s", provider.remoteBase.String())
}

func (provider *Provider) GoString() string {
	return "github.Provider{dependencies:<redacted>}"
}

// PR collection reads reject unrelated external pushes rather than silently
// returning collaboration state for an unqualified head.
func (provider *Provider) verifyReadPullRequest(ctx context.Context, credential string, scope TurnScope) error {
	pr, err := provider.github.GetPullRequest(ctx, credential, scope.Repository.Owner, scope.Repository.Name, int(scope.PullRequest.Number))
	if err != nil {
		return newGitHubReadError(err)
	}
	if !matchesScopedPullRequest(pr, scope) {
		return mcp.ErrToolPrecondition
	}
	return nil
}
