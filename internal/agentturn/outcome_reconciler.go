package agentturn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

var (
	ErrInvalidOutcomeReconciler         = errors.New("invalid Agent Turn outcome reconciler")
	ErrInvalidOutcomeReconciliation     = errors.New("invalid Agent Turn outcome reconciliation")
	ErrOutcomeReconciliationUnavailable = errors.New("Agent Turn outcome reconciliation is unavailable")
)

const maxOutcomeDiagnosticRunes = 4096

// PromptErrorClassification is the credential-free terminal classification of a prompt error.
type PromptErrorClassification string

const (
	PromptErrorDeadline                  PromptErrorClassification = "DEADLINE"
	PromptErrorCancellation              PromptErrorClassification = "CANCELLATION"
	PromptErrorFailure                   PromptErrorClassification = "FAILURE"
	PromptErrorInvalidResponse           PromptErrorClassification = "INVALID_RESPONSE"
	PromptErrorSubscriptionQuota         PromptErrorClassification = "SUBSCRIPTION_QUOTA"
	PromptErrorSubscriptionAuth          PromptErrorClassification = "SUBSCRIPTION_AUTH"
	PromptErrorSubscriptionConfiguration PromptErrorClassification = "SUBSCRIPTION_CONFIGURATION"
)

// ClassifyPromptError maps prompt errors to the terminal Agent Turn status contract.
func ClassifyPromptError(err error) PromptErrorClassification {
	switch {
	case errors.Is(err, providerauth.ErrQuota):
		return PromptErrorSubscriptionQuota
	case errors.Is(err, providerauth.ErrAuthentication):
		return PromptErrorSubscriptionAuth
	case errors.Is(err, providerauth.ErrConfiguration):
		return PromptErrorSubscriptionConfiguration
	}
	if errors.Is(err, ErrRuntimeOOMKilled) {
		return PromptErrorFailure
	}
	if errors.Is(err, agent.ErrProtocol) {
		return PromptErrorInvalidResponse
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return PromptErrorDeadline
	}
	if errors.Is(err, context.Canceled) {
		return PromptErrorCancellation
	}
	return PromptErrorFailure
}

// OutcomeReconcilerStore is the durable evidence surface of a published live
// result, read under its result-ready job's delivery lease.
type OutcomeReconcilerStore interface {
	ListAgentTurnResultMutations(context.Context, store.JobLease) ([]store.MutationReservation, error)
	ListAgentTurnResultPublicationMutations(context.Context, store.JobLease) ([]store.MutationReservation, error)
	GetChangeProposalReview(context.Context, int64, int64) (*workflow.ReviewIdentity, error)
}

// OutcomeReconcilerGitHub is the fresh GitHub observation surface used to corroborate terminal evidence.
type OutcomeReconcilerGitHub interface {
	GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error)
	ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error)
}

// OutcomeWorkspaceInspector observes sealed terminal evidence through trusted publication policy.
type OutcomeWorkspaceInspector interface {
	CaptureTreesEqual(context.Context, execution.CaptureRef, workspace.PublicationObservation) (bool, error)
}

type outcomeReconcilerClock interface {
	Now() time.Time
}

type realOutcomeReconcilerClock struct{}

func (realOutcomeReconcilerClock) Now() time.Time { return time.Now() }

// OutcomeReconcilerConfig supplies read dependencies, operation-scoped
// credential providers, and a testable observation clock.
type OutcomeReconcilerConfig struct {
	Store                  OutcomeReconcilerStore
	GitHub                 OutcomeReconcilerGitHub
	Workspace              OutcomeWorkspaceInspector
	GitRemoteBaseURL       string
	DeveloperCredentials   RepositoryCredentialProvider
	ReviewerCredentials    RepositoryCredentialProvider
	Clock                  interface{ Now() time.Time }
	Logger                 *slog.Logger
	ProviderCredentialJSON []json.RawMessage
	ProviderRedactor       func(string) string
	// RetryWait pauses between transient GitHub observation retries.
	// It defaults to a real timer-based wait when nil; tests inject a
	// controlled hook so no real-time waiting simulates retry timing.
	RetryWait func(context.Context, time.Duration) error
}

func (OutcomeReconcilerConfig) String() string { return "Agent Turn outcome reconciler config" }
func (OutcomeReconcilerConfig) GoString() string {
	return "agentturn.OutcomeReconcilerConfig{<credentials redacted>}"
}

// OutcomeReconciliation contains the exact acquired turn context.
// Exactly one of PromptResponse and PromptError must be supplied.
//
// RepositoryCredential and ReviewerRepositoryCredential are explicitly
// diagnostic-only redaction material retained from Turn start. They are never
// used for authorization; the reconciler acquires current operation-scoped
// credentials via its configured providers immediately before each GitHub
// observation.
type OutcomeReconciliation struct {
	// Lease carries only the source Turn identity; it confers no authority.
	Lease store.AgentTurnLease
	// Delivery is the result consumer's live delivery lease. Reconcile reads
	// the published Turn's durable evidence only under it.
	Delivery                     store.JobLease
	Execution                    store.AgentTurnExecutionContext
	PromptResponse               *agent.Outcome
	PromptError                  PromptErrorClassification
	PromptDiagnostic             string
	PromptProviderDiagnostic     *agent.ProviderDiagnostic
	RepositoryCredential         string
	ReviewerRepositoryCredential string
	Capture                      execution.CaptureRef
	PriorPublicationMutations    []store.MutationReservation
	OnCorroborationFailure       func(TerminalCorroborationFailure)
}

// TerminalCorroborationFailure describes an unavailable observation without
// carrying the dependency's potentially credential-bearing error.
type TerminalCorroborationFailure struct {
	SourceInvocationID string
	Code               string
	Retryable          bool
	Prerequisite       bool
	RetryAfter         time.Duration
}

func (OutcomeReconciliation) String() string { return "Agent Turn outcome reconciliation" }
func (OutcomeReconciliation) GoString() string {
	return "agentturn.OutcomeReconciliation{<credentials redacted>}"
}

// OutcomeReconciler derives settlement observations without consulting agent output text.
type OutcomeReconciler struct {
	store                OutcomeReconcilerStore
	github               OutcomeReconcilerGitHub
	workspace            OutcomeWorkspaceInspector
	gitRemoteBase        gitremote.BaseURL
	developerCredentials RepositoryCredentialProvider
	reviewerCredentials  RepositoryCredentialProvider
	clock                outcomeReconcilerClock
	logger               *slog.Logger
	diagnosticRedactor   *strings.Replacer
	providerRedactor     func(string) string
	retryWait            func(context.Context, time.Duration) error
}

func (*OutcomeReconciler) String() string { return "Agent Turn outcome reconciler" }
func (*OutcomeReconciler) GoString() string {
	return "agentturn.OutcomeReconciler{<credentials redacted>}"
}

var (
	_ OutcomeReconcilerStore  = (*store.Store)(nil)
	_ OutcomeReconcilerGitHub = (*githubapi.APIClient)(nil)
)

func NewOutcomeReconciler(config OutcomeReconcilerConfig) (*OutcomeReconciler, error) {
	if nilInterface(config.Store) || nilInterface(config.GitHub) || nilInterface(config.Workspace) {
		return nil, ErrInvalidOutcomeReconciler
	}
	remoteBase, err := gitremote.ParseBaseURL(config.GitRemoteBaseURL)
	if err != nil {
		return nil, ErrInvalidOutcomeReconciler
	}
	if nilInterface(config.DeveloperCredentials) || nilInterface(config.ReviewerCredentials) {
		return nil, ErrInvalidOutcomeReconciler
	}
	clock := outcomeReconcilerClock(realOutcomeReconcilerClock{})
	if config.Clock != nil {
		clock = config.Clock
	}
	if nilInterface(clock) {
		return nil, ErrInvalidOutcomeReconciler
	}
	redactor, err := newProviderDiagnosticRedactor(config.ProviderCredentialJSON)
	if err != nil {
		return nil, ErrInvalidOutcomeReconciler
	}
	return &OutcomeReconciler{
		store: config.Store, github: config.GitHub,
		workspace: config.Workspace, gitRemoteBase: remoteBase,
		developerCredentials: config.DeveloperCredentials, reviewerCredentials: config.ReviewerCredentials,
		clock: clock, logger: config.Logger, diagnosticRedactor: redactor, retryWait: config.RetryWait, providerRedactor: config.ProviderRedactor,
	}, nil
}

// Reconcile reads the published Turn's closed terminal ledger under the
// result consumer's delivery lease and corroborates its sole successful
// terminal intent.
func (reconciler *OutcomeReconciler) Reconcile(ctx context.Context, request OutcomeReconciliation) (observation store.AgentTurnSettlementObservation, err error) {
	ctx, finish := startReconciliation(ctx, request)
	defer func() { finish(observation, &err) }()
	if reconciler == nil || !validOutcomeBinding(request.Lease, request.Execution) || !validPromptInput(request) ||
		!validResultDelivery(request) {
		return store.AgentTurnSettlementObservation{}, ErrInvalidOutcomeReconciliation
	}
	mutations, err := reconciler.store.ListAgentTurnResultMutations(ctx, request.Delivery)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAgentTurnMutationsUnsettled):
			return store.AgentTurnSettlementObservation{}, store.ErrAgentTurnMutationsUnsettled
		case errors.Is(err, store.ErrJobLeaseLost):
			return store.AgentTurnSettlementObservation{}, store.ErrJobLeaseLost
		case errors.Is(err, store.ErrAgentTurnFenceLost):
			return store.AgentTurnSettlementObservation{}, store.ErrAgentTurnFenceLost
		default:
			return store.AgentTurnSettlementObservation{}, ErrOutcomeReconciliationUnavailable
		}
	}
	return reconciler.ReconcileRecorded(ctx, request, mutations)
}

// ReconcileRecorded uses a verifier-owned snapshot of an already closed,
// settled mutation ledger. It does not obtain or confer a live Agent Turn
// lease; the Store must fence its source before providing these records.
//
// GitHub observations always use current operation-scoped credentials acquired
// from the configured providers immediately before each observation. The
// diagnostic-only snapshots in the request are never used for authorization;
// they are only redacted from persisted diagnostics alongside the fresh
// credentials acquired during this call.
func (reconciler *OutcomeReconciler) ReconcileRecorded(ctx context.Context, request OutcomeReconciliation, mutations []store.MutationReservation) (observation store.AgentTurnSettlementObservation, err error) {
	ctx, finish := startReconciliation(ctx, request)
	defer func() { finish(observation, &err) }()
	if reconciler == nil || !validOutcomeBinding(request.Lease, request.Execution) || !validPromptInput(request) {
		return store.AgentTurnSettlementObservation{}, ErrInvalidOutcomeReconciliation
	}
	var freshCredentials []string
	defer func() {
		// Redact the complete set of startup and fresh credentials before
		// normalization and truncation so no credential fragment survives a
		// truncation boundary.
		secrets := make([]string, 0, len(freshCredentials)+2)
		secrets = append(secrets, request.RepositoryCredential, request.ReviewerRepositoryCredential)
		secrets = append(secrets, freshCredentials...)
		observation = reconciler.sanitizeObservation(observation, secrets)
		if reconciler.logger != nil && request.PromptResponse != nil && request.PromptResponse.StepBudget != nil {
			b := request.PromptResponse.StepBudget
			var evidence agent.OutcomeEvidence
			_ = json.Unmarshal(observation.Completion.Outcome, &evidence)
			reconciler.logger.InfoContext(ctx, "Agent Turn step budget settlement", "workflow_id", request.Execution.WorkflowID, "agent_turn_id", request.Lease.ID, "agent_session_id", request.Lease.AgentSessionID, "execution_epoch", request.Lease.ExecutionEpoch, "limit", b.Limit.String(), "used", b.Used, "responses", b.Responses, "observation_complete", b.Complete, "summary_only", b.Summary, "step_budget_exhausted", evidence.StepBudgetExhausted, "domain_outcome", observation.Outcome, "termination_status", observation.Completion.Status)
		}
	}()
	observedAt := reconciler.clock.Now().UTC()
	if observedAt.IsZero() {
		return store.AgentTurnSettlementObservation{}, ErrInvalidOutcomeReconciler
	}
	promptOutcome := encodedPromptOutcome(request.PromptResponse)
	if ledgerHasUnsettledMutation(mutations) {
		return store.AgentTurnSettlementObservation{}, store.ErrAgentTurnMutationsUnsettled
	}
	if diagnostic := validateTerminalLedger(mutations, request.Lease); diagnostic != "" {
		return infrastructureObservation(observedAt, promptTerminalStatus(request), promptOutcome, diagnostic), nil
	}
	intents := successfulTerminalIntents(mutations)
	if len(intents) > 1 {
		return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "mutation ledger contains duplicate or conflicting terminal intents"), nil
	}
	promptDiagnostic := promptFailureDiagnostic(request)
	// A lost response or deadline does not invalidate a completed terminal intent.
	// Explicit cancellation and inadmissible terminal outcomes still prevent acceptance.
	if promptDiagnostic != "" && request.PromptError != PromptErrorFailure && request.PromptError != PromptErrorDeadline && !subscriptionPromptFailure(request.PromptError) {
		return infrastructureObservation(observedAt, promptTerminalStatus(request), promptOutcome, promptDiagnostic), nil
	}
	if len(intents) == 0 {
		if subscriptionPromptFailure(request.PromptError) {
			return store.AgentTurnSettlementObservation{ObservedAt: observedAt, Outcome: workflow.TurnOutcomePrerequisiteFailed, Diagnostic: promptDiagnostic, Completion: store.AgentTurnCompletion{Status: store.AgentTurnFailed, LastError: promptDiagnostic}}, nil
		}
		if publication := request.Execution.Publication; publication != nil {
			for _, mutation := range mutations {
				if mutation.State == store.MutationFailed && mutation.ToolName == mcp.ToolPublishChanges &&
					(mutation.LastError == mcpgithub.FailurePublicationRemoteHeadMismatch ||
						strings.HasPrefix(mutation.LastError, mcpgithub.FailurePublicationRemoteHeadMismatch+" ")) {
					return publicationConflictObservation(observedAt, promptOutcome), nil
				}
				if mutation.State == store.MutationFailed && mutation.ToolName == mcp.ToolRequestReview &&
					mutation.LastError == mcpgithub.FailurePullRequestHeadMismatch &&
					(publication.PullRequestID > 0 || openedPRForRecoveredBranch(mutations, *publication, request.Execution.Repository.ID)) {
					return publicationConflictObservation(observedAt, promptOutcome), nil
				}
			}
		}
		if stepBudgetExhausted(request) {
			return budgetExhaustionObservation(observedAt, promptOutcome, request, "required terminal evidence is absent"), nil
		}
		if promptDiagnostic != "" {
			return infrastructureObservation(observedAt, promptTerminalStatus(request), promptOutcome, promptDiagnostic), nil
		}
		return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "Agent prompt ended without a successful terminal mutation intent"), nil
	}
	intent := intents[0]
	// Missing observations are not positive evidence of unfinished work. Keep
	// existing corroboration recovery (and its callback) authoritative even
	// when the conversational allowance ended at a successful summary.
	corroborationUnavailable := false
	onCorroborationFailure := request.OnCorroborationFailure
	request.OnCorroborationFailure = func(failure TerminalCorroborationFailure) {
		corroborationUnavailable = true
		if onCorroborationFailure != nil {
			onCorroborationFailure(failure)
		}
	}
	var result store.AgentTurnSettlementObservation
	if intent.ToolName == mcp.ToolReportBlocked {
		result = blockedObservation(observedAt, promptOutcome, intent, request.Execution.WorkflowID)
	} else {
		switch intent.ToolName {
		case mcp.ToolCompletePlanning:
			var evidence struct {
				Outcome    string `json:"outcome"`
				RevisionID string `json:"revision_id"`
			}
			if request.Execution.Participant.Role != role.Planner || json.Unmarshal(intent.Result, &evidence) != nil || evidence.Outcome != "PLANNING_READY" || evidence.RevisionID == "" {
				return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "invalid planning completion evidence"), nil
			}
			result = store.AgentTurnSettlementObservation{ObservedAt: observedAt, Outcome: workflow.TurnOutcomePlanningReady, Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: promptOutcome}}
		case mcp.ToolRequestClarification:
			var evidence struct {
				Outcome string `json:"outcome"`
				RoundID string `json:"round_id"`
			}
			if json.Unmarshal(intent.Result, &evidence) != nil || evidence.Outcome != "CLARIFICATION_WAIT" || evidence.RoundID != "" && evidence.RoundID != "R"+intent.ID {
				return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "invalid clarification publication evidence"), nil
			}
			result = store.AgentTurnSettlementObservation{ObservedAt: observedAt, Outcome: workflow.TurnOutcomeClarificationWait, Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: promptOutcome}}
		case mcp.ToolRequestReview:
			result = reconciler.reconcileDeveloper(ctx, request, observedAt, promptOutcome, mutations, intent, &freshCredentials)
		case mcp.ToolSubmitReview:
			result = reconciler.reconcileReviewer(ctx, request, observedAt, promptOutcome, intent, &freshCredentials)
		case mcp.ToolConfirmPriorTerminalIntent:
			var source struct {
				SourceInvocationID string          `json:"source_invocation_id"`
				SourceTool         string          `json:"source_tool"`
				SourceOperationID  string          `json:"source_operation_id"`
				SourceRequest      json.RawMessage `json:"source_request"`
				SourceResult       json.RawMessage `json:"source_result"`
				ExternalService    string          `json:"external_service"`
				ExternalResourceID string          `json:"external_resource_id"`
				ExpectedSHA        string          `json:"expected_sha"`
			}
			var confirmRequest struct {
				OperationID        string `json:"operation_id"`
				SourceInvocationID string `json:"source_invocation_id"`
			}
			if !decodeExactObject(intent.Request, &confirmRequest) || !decodeExactObject(intent.Result, &source) ||
				confirmRequest.OperationID != intent.OperationID || confirmRequest.SourceInvocationID != source.SourceInvocationID ||
				source.SourceInvocationID == "" || source.SourceOperationID == "" || !jsonObject(source.SourceRequest) ||
				!jsonObject(source.SourceResult) || intent.ExternalService != "omnigrex" ||
				intent.ExternalResourceID != request.Execution.WorkflowID || intent.ExpectedSHA != source.ExpectedSHA {
				return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "confirmed terminal evidence is malformed or incoherent"), nil
			}
			prior := intent
			prior.ID, prior.OperationID, prior.ToolName = source.SourceInvocationID, source.SourceOperationID, source.SourceTool
			prior.Request, prior.Result = source.SourceRequest, source.SourceResult
			prior.ExternalService, prior.ExternalResourceID, prior.ExpectedSHA = source.ExternalService, source.ExternalResourceID, source.ExpectedSHA
			// The prior mutation supplies evidence, but the terminal intent whose
			// outcome is pending belongs to this Turn's confirmation invocation.
			if original := request.OnCorroborationFailure; original != nil {
				request.OnCorroborationFailure = func(failure TerminalCorroborationFailure) {
					failure.SourceInvocationID = intent.ID
					original(failure)
				}
			}
			switch prior.ToolName {
			case mcp.ToolRequestReview:
				if request.Execution.Participant.Role != workflow.RoleDeveloper {
					return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "confirmed terminal Role does not match source"), nil
				}
				result = reconciler.reconcileDeveloper(ctx, request, observedAt, promptOutcome, mutations, prior, &freshCredentials)
			case mcp.ToolSubmitReview:
				if request.Execution.Participant.Role != workflow.RoleReviewer {
					return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "confirmed terminal Role does not match source"), nil
				}
				result = reconciler.reconcileReviewer(ctx, request, observedAt, promptOutcome, prior, &freshCredentials)
			default:
				return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "confirmed terminal source kind is invalid"), nil
			}
		default:
			return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "mutation ledger contains an unsupported terminal evidence kind"), nil
		}
	}
	if result.Outcome == workflow.TurnOutcomeInfrastructureFailed && !corroborationUnavailable && stepBudgetExhausted(request) {
		return budgetExhaustionObservation(observedAt, promptOutcome, request, result.Diagnostic), nil
	}
	if result.Outcome == workflow.TurnOutcomeInfrastructureFailed && request.PromptError != "" {
		result.Completion.Status = promptTerminalStatus(request)
	} else if result.Outcome != workflow.TurnOutcomeBlocked && request.PromptError != "" {
		result.Diagnostic = promptDiagnostic
	}
	return result, nil
}

func openedPRForRecoveredBranch(mutations []store.MutationReservation, publication store.AgentTurnPublication, repositoryID int64) bool {
	var opened int
	for _, mutation := range mutations {
		if mutation.State != store.MutationSucceeded || mutation.ToolName != mcp.ToolOpenPR {
			continue
		}
		evidence, ok := parseOpenPullRequestEvidence(mutation, repositoryID)
		if !ok || evidence.HeadRef != publication.HeadRef || evidence.BaseRef != publication.BaseRef {
			return false
		}
		opened++
	}
	return opened == 1
}

func newProviderDiagnosticRedactor(providers []json.RawMessage) (*strings.Replacer, error) {
	values := make(map[string]struct{})
	add := func(value string) {
		if value == "" {
			return
		}
		values[value] = struct{}{}
		quoted, _ := json.Marshal(value)
		values[string(quoted)] = struct{}{}
		if len(quoted) >= 2 {
			values[string(quoted[1:len(quoted)-1])] = struct{}{}
		}
	}
	for _, provider := range providers {
		var decoded any
		if json.Unmarshal(provider, &decoded) != nil {
			return nil, ErrInvalidOutcomeReconciler
		}
		if _, ok := decoded.(map[string]any); !ok {
			return nil, ErrInvalidOutcomeReconciler
		}
		add(string(provider))
		canonical, _ := json.Marshal(decoded)
		add(string(canonical))
		// Provider auth secrets are strings; standalone numeric scalars are metadata.
		// Redacting standalone JSON scalars would erase ordinary diagnostics such as 1, true, or null.
		leaves := make([]string, 0)
		collectStringSecrets(decoded, &leaves)
		for _, leaf := range leaves {
			add(leaf)
		}
	}
	sensitive := make([]string, 0, len(values))
	for value := range values {
		sensitive = append(sensitive, value)
	}
	sort.Slice(sensitive, func(left, right int) bool {
		return len(sensitive[left]) > len(sensitive[right])
	})
	replacements := make([]string, 0, len(sensitive)*2)
	for _, value := range sensitive {
		replacements = append(replacements, value, "[REDACTED]")
	}
	return strings.NewReplacer(replacements...), nil
}

func (reconciler *OutcomeReconciler) redactProviderDiagnostic(value string) string {
	if reconciler.diagnosticRedactor == nil {
		return value
	}
	return reconciler.diagnosticRedactor.Replace(value)
}

func (reconciler *OutcomeReconciler) acquireDeveloperCredential(ctx context.Context, owner, repository string) (string, error) {
	if reconciler == nil || nilInterface(reconciler.developerCredentials) {
		return "", &githubapi.ConfigurationError{Cause: errors.New("Developer repository credential provider is not configured")}
	}
	credential, err := reconciler.developerCredentials.RepositoryCredential(ctx, owner, repository)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(credential) == "" {
		return "", &githubapi.ConfigurationError{Cause: errors.New("Developer repository credential is empty")}
	}
	return credential, nil
}

func (reconciler *OutcomeReconciler) acquireReviewerCredential(ctx context.Context, owner, repository string) (string, error) {
	if reconciler == nil || nilInterface(reconciler.reviewerCredentials) {
		return "", &githubapi.ConfigurationError{Cause: errors.New("Reviewer repository credential provider is not configured")}
	}
	credential, err := reconciler.reviewerCredentials.RepositoryCredential(ctx, owner, repository)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(credential) == "" {
		return "", &githubapi.ConfigurationError{Cause: errors.New("Reviewer repository credential is empty")}
	}
	return credential, nil
}

func (reconciler *OutcomeReconciler) reconcileDeveloper(ctx context.Context, request OutcomeReconciliation, observedAt time.Time, promptOutcome json.RawMessage, mutations []store.MutationReservation, intent store.MutationReservation, fresh *[]string) store.AgentTurnSettlementObservation {
	failure := func(diagnostic string) store.AgentTurnSettlementObservation {
		return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, diagnostic)
	}
	var arguments struct {
		OperationID string `json:"operation_id"`
		Summary     string `json:"summary"`
		Signature   string `json:"signature"`
	}
	var result struct {
		Outcome           string `json:"outcome"`
		PullRequestID     int64  `json:"pull_request_id"`
		PullRequestNumber int64  `json:"pull_request_number"`
		HeadSHA           string `json:"head_sha"`
	}
	branch, resourceOK := exactBranchResource(intent.ExternalResourceID, request.Execution.Repository.ID)
	if (intent.ExternalService != "omnigrex" && intent.ExternalService != "github") || !decodeExactObject(intent.Request, &arguments) ||
		intent.ExternalService == "github" && arguments.Signature == "" ||
		arguments.OperationID != intent.OperationID || strings.TrimSpace(arguments.Summary) == "" ||
		!decodeExactObject(intent.Result, &result) || result.Outcome != "REVIEW_REQUESTED" ||
		result.PullRequestID <= 0 || result.PullRequestNumber <= 0 || strings.TrimSpace(result.HeadSHA) == "" ||
		intent.ExpectedSHA != result.HeadSHA || !resourceOK {
		return failure("request_review terminal evidence is malformed or incoherent")
	}

	baseRef := ""
	var opened *openPullRequestEvidence
	for _, mutation := range mutations {
		if mutation.State != store.MutationSucceeded || mutation.ToolName != mcp.ToolOpenPR {
			continue
		}
		if opened != nil || request.Execution.ChangeProposal != nil {
			return failure("mutation ledger contains conflicting open_pr evidence")
		}
		evidence, ok := parseOpenPullRequestEvidence(mutation, request.Execution.Repository.ID)
		if !ok {
			return failure("open_pr terminal evidence is malformed or incoherent")
		}
		opened = &evidence
		baseRef = evidence.BaseRef
	}
	if request.Execution.ChangeProposal != nil {
		proposal := request.Execution.ChangeProposal
		if proposal.PullRequestID != result.PullRequestID || proposal.PullRequestNumber != result.PullRequestNumber ||
			proposal.HeadRef != branch || proposal.BaseRef == "" {
			return failure("request_review evidence conflicts with the durable Change Proposal")
		}
		baseRef = proposal.BaseRef
	} else if opened != nil && (opened.PullRequestID != result.PullRequestID || opened.PullRequestNumber != result.PullRequestNumber || opened.HeadRef != branch) {
		return failure("request_review evidence conflicts with open_pr evidence")
	}
	if publication := request.Execution.Publication; publication != nil && publication.PullRequestID > 0 {
		if opened != nil || publication.PullRequestID != result.PullRequestID || publication.PullRequestNumber != result.PullRequestNumber ||
			publication.HeadRef != branch || publication.BaseRef == "" || publication.SourceOpenPRMutationID == "" {
			return failure("request_review evidence conflicts with recovered publication")
		}
		baseRef = publication.BaseRef
	}
	provenOpen := opened
	if publication := request.Execution.Publication; publication != nil && publication.PullRequestID > 0 {
		prior := request.PriorPublicationMutations
		if prior == nil {
			var err error
			prior, err = reconciler.store.ListAgentTurnResultPublicationMutations(ctx, request.Delivery)
			if err != nil {
				reportTerminalCorroborationFailure(request, intent.ID,
					corroborationFailure{code: "database_observation_unavailable", retryable: true})
				return failure("recovered Pull Request publication evidence is unavailable")
			}
		}
		for _, mutation := range prior {
			if mutation.ID != publication.SourceOpenPRMutationID {
				continue
			}
			if provenOpen != nil {
				return failure("recovered Pull Request publication evidence is ambiguous")
			}
			evidence, ok := parseOpenPullRequestEvidence(mutation, request.Execution.Repository.ID)
			if !ok || evidence.PullRequestID != publication.PullRequestID || evidence.PullRequestNumber != publication.PullRequestNumber ||
				evidence.NodeID != publication.PullRequestNodeID || evidence.HeadRef != publication.HeadRef || evidence.BaseRef != publication.BaseRef {
				return failure("recovered Pull Request publication evidence is malformed or incoherent")
			}
			provenOpen = &evidence
		}
		if provenOpen == nil {
			return failure("recovered Pull Request publication evidence is unavailable")
		}
	}

	owner := request.Execution.Repository.Owner
	repository := request.Execution.Repository.Name
	acquireDeveloper := func(ctx context.Context) (string, error) {
		return reconciler.acquireDeveloperCredential(ctx, owner, repository)
	}
	pullRequest, err := reconciler.getPullRequest(ctx, acquireDeveloper, owner, repository, int(result.PullRequestNumber), fresh)
	if err != nil {
		reconciler.logGitHubObservationFailure(ctx, request, "get_pull_request", result.PullRequestNumber, err)
		reportGitHubCorroborationFailure(request, intent.ID, err)
		return failure("fresh Developer Pull Request observation failed")
	}
	if baseRef == "" {
		baseRef = pullRequest.Base.Ref
	}
	if provenOpen != nil {
		marker, err := githubapi.RenderMarker(githubapi.Marker{
			WorkflowID: request.Execution.WorkflowID, AgentParticipantID: request.Execution.Participant.ID,
			OperationID: provenOpen.MutationID,
		})
		if err != nil || pullRequest.NodeID != provenOpen.NodeID || pullRequest.Title != provenOpen.Title ||
			pullRequest.Body != githubapi.JoinBodyParts(provenOpen.Body, fmt.Sprintf("Closes #%d", request.Execution.Issue.Number), marker) {
			return publicationConflictObservation(observedAt, promptOutcome)
		}
	}
	if !matchesDeveloperPullRequest(pullRequest, request.Execution.Repository, result, branch, baseRef) {
		if provenOpen != nil {
			return publicationConflictObservation(observedAt, promptOutcome)
		}
		return failure("fresh Developer Pull Request does not match terminal evidence")
	}
	if opened != nil && (opened.NodeID != pullRequest.NodeID || opened.PullRequestID != pullRequest.ID || opened.PullRequestNumber != int64(pullRequest.Number)) {
		return failure("fresh Developer Pull Request conflicts with open_pr identity")
	}
	proposal := settlementChangeProposal(request.Execution, pullRequest)
	if containsCredentialInProposal(proposal, request.RepositoryCredential) ||
		containsCredentialInProposal(proposal, request.ReviewerRepositoryCredential) ||
		containsAnyCredentialInProposal(proposal, fresh) {
		return failure("fresh Developer Pull Request contains unsafe credential material")
	}
	// Evidence from another epoch, profile, operation, or publication cannot
	// prove this Turn's terminal workspace, even if its trees happen to match.
	if request.Capture.Request.Workspace.Key != runtimeKey(request.Execution) ||
		request.Capture.Request.OperationID != request.Lease.ID ||
		request.Capture.Request.Purpose != execution.TerminalCapture || request.Capture.SHA256 == "" {
		reportTerminalCorroborationFailure(request, intent.ID, corroborationFailure{code: "workspace_observation_unavailable", retryable: true})
		return failure("Developer terminal workspace capture is unavailable")
	}
	repositoryURL, err := reconciler.gitRemoteBase.RepositoryURL(request.Execution.Repository.Owner, request.Execution.Repository.Name)
	if err != nil {
		return failure("Developer repository identity is invalid")
	}
	// Trusted tree inspection fetches the pinned publication from the remote.
	// Acquire again after the PR read, never authorize it with a Turn-start token.
	credential, err := acquireDeveloper(ctx)
	if err != nil {
		reportGitHubCorroborationFailure(request, intent.ID, err)
		return failure("fresh Developer publication credential acquisition failed")
	}
	*fresh = append(*fresh, credential)
	if containsAnyCredentialInProposal(proposal, fresh) {
		return failure("fresh Developer Pull Request contains unsafe credential material")
	}
	matching, err := reconciler.workspace.CaptureTreesEqual(ctx, request.Capture, workspace.PublicationObservation{
		RepositoryURL: repositoryURL, Credential: credential, Revision: result.HeadSHA,
	})
	if err != nil {
		reportTerminalCorroborationFailure(request, intent.ID, corroborationFailure{code: "workspace_observation_unavailable", retryable: true})
		return failure("Developer committed workspace observation failed")
	}
	if !matching {
		return failure("Developer workspace has unpublished committed changes")
	}
	return store.AgentTurnSettlementObservation{
		ObservedAt: observedAt, Outcome: workflow.TurnOutcomeChangeProposalReady, ChangeProposal: proposal,
		Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: promptOutcome},
	}
}

// A recovered PR is authorized only while its original identity and exact
// publication remain corroborated. A definite fresh conflict is a blocker,
// not an infrastructure failure that should silently retry.
func publicationConflictObservation(observedAt time.Time, promptOutcome json.RawMessage) store.AgentTurnSettlementObservation {
	return store.AgentTurnSettlementObservation{
		ObservedAt: observedAt, Outcome: workflow.TurnOutcomeBlocked,
		Diagnostic: "publication_conflict: recovered Pull Request changed during Developer turn",
		Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: promptOutcome},
	}
}

func (reconciler *OutcomeReconciler) reconcileReviewer(ctx context.Context, request OutcomeReconciliation, observedAt time.Time, promptOutcome json.RawMessage, intent store.MutationReservation, fresh *[]string) store.AgentTurnSettlementObservation {
	failure := func(diagnostic string) store.AgentTurnSettlementObservation {
		return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, diagnostic)
	}
	proposalScope := request.Execution.ChangeProposal
	if proposalScope == nil {
		return failure("Reviewer repository credential or Change Proposal is unavailable")
	}
	var arguments struct {
		OperationID string                `json:"operation_id"`
		Event       githubapi.ReviewEvent `json:"event"`
		Body        string                `json:"body"`
		Comments    json.RawMessage       `json:"comments"`
		Signature   json.RawMessage       `json:"signature"`
	}
	var result struct {
		ReviewID int64  `json:"review_id"`
		NodeID   string `json:"node_id"`
		State    string `json:"state"`
		CommitID string `json:"commit_id"`
		ActorID  int64  `json:"actor_id"`
		HTMLURL  string `json:"html_url"`
	}
	expectedState := ""
	if !decodeExactObject(intent.Request, &arguments) {
		return failure("submit_review request evidence is malformed")
	}
	// An absent signature is valid for legacy reservations, but an explicit null is not a string.
	if len(arguments.Signature) > 0 {
		var signature *string
		if json.Unmarshal(arguments.Signature, &signature) != nil || signature == nil {
			return failure("submit_review request evidence is malformed")
		}
	}
	switch arguments.Event {
	case githubapi.ReviewApprove:
		expectedState = "APPROVED"
	case githubapi.ReviewRequestChanges:
		expectedState = "CHANGES_REQUESTED"
	default:
		return failure("submit_review request has an invalid review state")
	}
	if intent.ExternalService != "github" || !exactNumericResource(intent.ExternalResourceID, request.Execution.Repository.ID, proposalScope.PullRequestID) ||
		arguments.OperationID != intent.OperationID || intent.ExpectedSHA != request.Execution.Turn.ExpectedHeadSHA ||
		!decodeExactObject(intent.Result, &result) || result.ReviewID <= 0 || strings.TrimSpace(result.NodeID) == "" ||
		result.ActorID <= 0 || result.State != expectedState || result.CommitID != request.Execution.Turn.ExpectedHeadSHA {
		return failure("submit_review terminal evidence is malformed or incoherent")
	}

	owner := request.Execution.Repository.Owner
	repository := request.Execution.Repository.Name
	acquireReviewer := func(ctx context.Context) (string, error) {
		return reconciler.acquireReviewerCredential(ctx, owner, repository)
	}
	pullRequest, err := reconciler.getPullRequest(ctx, acquireReviewer, owner, repository, int(proposalScope.PullRequestNumber), fresh)
	if err != nil {
		reconciler.logGitHubObservationFailure(ctx, request, "get_pull_request", proposalScope.PullRequestNumber, err)
		reportGitHubCorroborationFailure(request, intent.ID, err)
		return failure("fresh Reviewer Pull Request observation failed")
	}
	if !matchesReviewerPullRequest(pullRequest, request.Execution.Repository, *proposalScope) {
		return failure("fresh Reviewer Pull Request does not match the durable Change Proposal")
	}
	reviews, err := reconciler.listPullRequestReviews(ctx, acquireReviewer, owner, repository, int(proposalScope.PullRequestNumber), fresh)
	if err != nil {
		reconciler.logGitHubObservationFailure(ctx, request, "list_pull_request_reviews", proposalScope.PullRequestNumber, err)
		reportGitHubCorroborationFailure(request, intent.ID, err)
		return failure("fresh Pull Request review observation failed")
	}
	matched := 0
	seenReviewID := false
	for _, review := range reviews {
		if review.ID == result.ReviewID {
			seenReviewID = true
		}
		if review.ID == result.ReviewID && review.NodeID == result.NodeID && review.State == result.State &&
			review.CommitID == result.CommitID && review.User.ID == result.ActorID {
			matched++
		}
	}
	if matched != 1 {
		if !seenReviewID {
			reportTerminalCorroborationFailure(request, intent.ID,
				corroborationFailure{code: "review_not_visible_yet", retryable: true})
		}
		return failure("submitted review identity is absent or conflicts with fresh GitHub state")
	}
	reviewIdentity := &workflow.ReviewIdentity{
		ID: result.ReviewID, NodeID: result.NodeID, ChangeProposalID: proposalScope.PullRequestID,
		ActorID: result.ActorID, HeadSHA: result.CommitID,
	}
	if containsCredentialInReview(reviewIdentity, request.RepositoryCredential) ||
		containsCredentialInReview(reviewIdentity, request.ReviewerRepositoryCredential) ||
		containsAnyCredentialInReview(reviewIdentity, fresh) {
		return failure("submitted review identity contains unsafe credential material")
	}
	existing, err := reconciler.store.GetChangeProposalReview(ctx, request.Execution.Repository.ID, result.ReviewID)
	if err != nil {
		reportTerminalCorroborationFailure(request, intent.ID,
			corroborationFailure{code: "database_observation_unavailable", retryable: true})
		return failure("durable submitted review lookup failed")
	}
	proposal := settlementChangeProposal(request.Execution, pullRequest)
	if containsCredentialInProposal(proposal, request.RepositoryCredential) ||
		containsCredentialInProposal(proposal, request.ReviewerRepositoryCredential) ||
		containsAnyCredentialInProposal(proposal, fresh) ||
		containsCredentialInReview(existing, request.RepositoryCredential) ||
		containsCredentialInReview(existing, request.ReviewerRepositoryCredential) ||
		containsAnyCredentialInReview(existing, fresh) {
		return failure("review reconciliation contains unsafe credential material")
	}
	outcome := workflow.TurnOutcomeApproved
	if result.State == "CHANGES_REQUESTED" {
		outcome = workflow.TurnOutcomeChangesRequested
	}
	return store.AgentTurnSettlementObservation{
		ObservedAt: observedAt, Outcome: outcome, ChangeProposal: proposal, Review: reviewIdentity,
		ExistingReview: existing, AuthorizedReviewerActorID: result.ActorID,
		Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: promptOutcome},
	}
}

func reportTerminalCorroborationFailure(request OutcomeReconciliation, sourceID string, failure corroborationFailure) {
	if request.OnCorroborationFailure != nil {
		request.OnCorroborationFailure(TerminalCorroborationFailure{
			SourceInvocationID: sourceID, Code: failure.code,
			Retryable: failure.retryable, Prerequisite: failure.prerequisite,
		})
	}
}

func reportGitHubCorroborationFailure(request OutcomeReconciliation, sourceID string, err error) {
	if request.OnCorroborationFailure == nil {
		return
	}
	failure := classifyGitHubCorroborationFailure(err)
	report := TerminalCorroborationFailure{
		SourceInvocationID: sourceID, Code: failure.code,
		Retryable: failure.retryable, Prerequisite: failure.prerequisite,
	}
	// The production credential provider redacts acquisition errors into a
	// credential-free wrapper that preserves SafeErrorMetadata but not the
	// typed error, so retry advice must come from the metadata surface rather
	// than a typed assertion. This also covers direct RateLimitError values,
	// whose metadata carries the same fields.
	metadata := githubapi.ExtractSafeErrorMetadata(err)
	if metadata.RetryAfter > 0 || !metadata.ResetAt.IsZero() {
		report.RetryAfter = metadata.RetryAfter
		if untilReset := time.Until(metadata.ResetAt); untilReset > report.RetryAfter {
			report.RetryAfter = untilReset
		}
	}
	request.OnCorroborationFailure(report)
}

// Short-lived read failures are retried while the original Turn still owns its
// settlement fence. This does not replace durable corroboration across restarts.
//
// Each logical observation and each transient-read retry acquires a current
// operation-scoped credential immediately before the GitHub call, so a Turn
// can outlive the token cached at Turn start. Acquired tokens are recorded in
// fresh for diagnostic redaction and unsafe-material checks.
func (reconciler *OutcomeReconciler) getPullRequest(ctx context.Context, acquire func(context.Context) (string, error), owner, repository string, number int, fresh *[]string) (githubapi.PullRequest, error) {
	var pullRequest githubapi.PullRequest
	err := reconciler.retryTransientObservationWithCredential(ctx, acquire, fresh, func(credential string) error {
		var err error
		pullRequest, err = reconciler.github.GetPullRequest(ctx, credential, owner, repository, number)
		return err
	})
	return pullRequest, err
}

func (reconciler *OutcomeReconciler) listPullRequestReviews(ctx context.Context, acquire func(context.Context) (string, error), owner, repository string, number int, fresh *[]string) ([]githubapi.Review, error) {
	var reviews []githubapi.Review
	err := reconciler.retryTransientObservationWithCredential(ctx, acquire, fresh, func(credential string) error {
		var err error
		reviews, err = reconciler.github.ListPullRequestReviews(ctx, credential, owner, repository, number)
		return err
	})
	return reviews, err
}

func (reconciler *OutcomeReconciler) retryTransientObservationWithCredential(ctx context.Context, acquire func(context.Context) (string, error), fresh *[]string, observe func(string) error) error {
	for attempt := 0; attempt < 3; attempt++ {
		credential, err := acquire(ctx)
		if err != nil {
			return err
		}
		if strings.TrimSpace(credential) == "" {
			return &githubapi.ConfigurationError{Cause: errors.New("repository credential is empty")}
		}
		if fresh != nil {
			*fresh = append(*fresh, credential)
		}
		err = observe(credential)
		if err == nil || attempt == 2 || !shortRetryableGitHubObservation(err) || ctx.Err() != nil {
			return err
		}
		if err := reconciler.waitForObservationRetry(ctx, time.Duration(attempt+1)*200*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

// waitForObservationRetry pauses between transient observation retries. Tests
// inject OutcomeReconcilerConfig.RetryWait so retry timing stays deterministic
// without real-time waiting.
func (reconciler *OutcomeReconciler) waitForObservationRetry(ctx context.Context, delay time.Duration) error {
	wait := reconciler.retryWait
	if wait == nil {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	return wait(ctx, delay)
}

// A short retry cannot honor a GitHub rate-limit delay. A future durable
// corroboration worker must use delayed jobs for these observations.
func shortRetryableGitHubObservation(err error) bool {
	if !classifyGitHubCorroborationFailure(err).retryable {
		return false
	}
	var rateLimit *githubapi.RateLimitError
	return !errors.As(err, &rateLimit) ||
		(rateLimit.RetryAfter <= 0 && !rateLimit.ResetAt.After(time.Now()))
}

// Log only reconciler-authored classifications and allowlisted GitHub response
// metadata. Dependency errors can contain credentials or response bodies.
func (reconciler *OutcomeReconciler) logGitHubObservationFailure(ctx context.Context, request OutcomeReconciliation, operation string, pullRequestNumber int64, err error) {
	if reconciler.logger == nil {
		return
	}
	failure := classifyGitHubCorroborationFailure(err)
	attributes := []any{
		"workflow_id", request.Execution.WorkflowID,
		"agent_turn_id", request.Lease.ID,
		"execution_epoch", request.Lease.ExecutionEpoch,
		"role", request.Execution.Participant.Role,
		"operation", operation,
		"pull_request_number", pullRequestNumber,
		"failure_code", failure.code,
	}
	if failure.status != 0 {
		attributes = append(attributes, "github_http_status", failure.status)
	}
	reconciler.logger.WarnContext(ctx, "Agent Turn GitHub outcome observation failed", attributes...)
}

type openPullRequestEvidence struct {
	MutationID        string
	Title             string
	Body              string
	PullRequestID     int64
	PullRequestNumber int64
	NodeID            string
	HeadSHA           string
	HeadRef           string
	BaseRef           string
}

func parseOpenPullRequestEvidence(mutation store.MutationReservation, repositoryID int64) (openPullRequestEvidence, bool) {
	var arguments struct {
		OperationID string `json:"operation_id"`
		Title       string `json:"title"`
		Body        string `json:"body"`
	}
	result, resultErr := publication.DecodeOpenResult(mutation.Result)
	head, base, resourceOK := exactOpenPullRequestResource(mutation.ExternalResourceID, repositoryID)
	if mutation.ExternalService != "github" || !resourceOK || !decodeExactObject(mutation.Request, &arguments) ||
		arguments.OperationID != mutation.OperationID || strings.TrimSpace(arguments.Title) == "" ||
		resultErr != nil || result.RepositoryID != repositoryID || result.HeadRef != head || result.BaseRef != base ||
		strings.TrimSpace(result.NodeID) == "" || strings.TrimSpace(result.HeadSHA) == "" || mutation.ExpectedSHA != result.HeadSHA {
		return openPullRequestEvidence{}, false
	}
	return openPullRequestEvidence{
		MutationID: mutation.ID, Title: arguments.Title, Body: arguments.Body,
		PullRequestID: result.PullRequestID, PullRequestNumber: result.Number, NodeID: result.NodeID,
		HeadSHA: result.HeadSHA, HeadRef: head, BaseRef: base,
	}, true
}

func blockedObservation(observedAt time.Time, promptOutcome json.RawMessage, mutation store.MutationReservation, workflowID string) store.AgentTurnSettlementObservation {
	var arguments struct {
		OperationID string                   `json:"operation_id"`
		Reason      string                   `json:"reason"`
		Details     string                   `json:"details"`
		Context     *workflow.HandoffContext `json:"context,omitempty"`
	}
	var result struct {
		Outcome string                   `json:"outcome"`
		Reason  string                   `json:"reason"`
		Details string                   `json:"details"`
		Context *workflow.HandoffContext `json:"context,omitempty"`
	}
	if mutation.ExternalService != "omnigrex" || mutation.ExternalResourceID != workflowID || mutation.ExpectedSHA != "" ||
		!decodeExactObject(mutation.Request, &arguments) || arguments.OperationID != mutation.OperationID ||
		!decodeExactObject(mutation.Result, &result) || result.Outcome != "BLOCKED" ||
		strings.TrimSpace(result.Reason) == "" || result.Reason != arguments.Reason || result.Details != arguments.Details || !reflect.DeepEqual(result.Context, arguments.Context) || result.Context.Validate() != nil {
		return infrastructureObservation(observedAt, store.AgentTurnFailed, promptOutcome, "report_blocked terminal evidence is malformed or incoherent")
	}
	diagnostic := strings.TrimSpace(result.Reason)
	if details := strings.TrimSpace(result.Details); details != "" {
		diagnostic += ": " + details
	}
	return store.AgentTurnSettlementObservation{
		ObservedAt: observedAt, Outcome: workflow.TurnOutcomeBlocked, Diagnostic: diagnostic, HandoffContext: result.Context,
		Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: promptOutcome},
	}
}

func validOutcomeBinding(lease store.AgentTurnLease, execution store.AgentTurnExecutionContext) bool {
	return lease.ID != "" && lease.ExecutionEpoch > 0 && lease.ControlRevision > 0 &&
		execution.WorkflowID != "" && execution.WorkflowID == lease.JobLease.WorkflowID &&
		execution.Repository.ID > 0 && strings.TrimSpace(execution.Repository.Owner) != "" && strings.TrimSpace(execution.Repository.Name) != "" &&
		execution.Participant.ID == lease.AgentParticipantID && execution.Participant.WorkflowID == execution.WorkflowID &&
		execution.Session.ID == lease.AgentSessionID && execution.Session.AgentParticipantID == execution.Participant.ID &&
		execution.Turn.ID == lease.ID && execution.Turn.AgentParticipantID == lease.AgentParticipantID &&
		execution.Turn.AgentSessionID == lease.AgentSessionID && execution.Turn.ExecutionEpoch == lease.ExecutionEpoch &&
		execution.Turn.ControlRevision == lease.ControlRevision && role.ValidID(execution.Participant.Role)
}

// validResultDelivery binds the delivery lease to the reconciled Turn/epoch.
func validResultDelivery(request OutcomeReconciliation) bool {
	delivery := request.Delivery
	return delivery.Queue == store.AgentTurnResultQueue && delivery.Kind == store.ConsumeAgentTurnResultJobKind &&
		delivery.ID != "" && delivery.LeaseToken != "" && delivery.Attempt > 0 &&
		delivery.AgentTurnID == request.Lease.ID && delivery.ExecutionEpoch == request.Lease.ExecutionEpoch &&
		delivery.WorkflowID == request.Execution.WorkflowID
}

func validPromptInput(request OutcomeReconciliation) bool {
	hasResponse := request.PromptResponse != nil
	hasError := request.PromptError != ""
	if hasResponse == hasError {
		return false
	}
	if !hasError {
		return true
	}
	return request.PromptError == PromptErrorDeadline || request.PromptError == PromptErrorCancellation ||
		request.PromptError == PromptErrorFailure || request.PromptError == PromptErrorInvalidResponse || subscriptionPromptFailure(request.PromptError)
}

func subscriptionPromptFailure(class PromptErrorClassification) bool {
	return class == PromptErrorSubscriptionQuota || class == PromptErrorSubscriptionAuth || class == PromptErrorSubscriptionConfiguration
}

func validateTerminalLedger(mutations []store.MutationReservation, lease store.AgentTurnLease) string {
	var previous int64
	for _, mutation := range mutations {
		if mutation.AgentTurnID != lease.ID || mutation.ExecutionEpoch != lease.ExecutionEpoch || mutation.InvocationNumber <= previous ||
			mutation.InvocationNumber <= 0 || strings.TrimSpace(mutation.ID) == "" || strings.TrimSpace(mutation.OperationID) == "" ||
			strings.TrimSpace(mutation.ToolName) == "" || mutation.AdmittedAt.IsZero() || mutation.FinishedAt == nil ||
			!jsonObject(mutation.Request) {
			return "mutation ledger contains malformed invocation metadata"
		}
		previous = mutation.InvocationNumber
		switch mutation.State {
		case store.MutationSucceeded:
			if !jsonObject(mutation.Result) || mutation.LastError != "" {
				return "mutation ledger contains malformed successful evidence"
			}
		case store.MutationFailed:
			if len(mutation.Result) != 0 || strings.TrimSpace(mutation.LastError) == "" {
				return "mutation ledger contains malformed failed evidence"
			}
		default:
			return "mutation ledger contains an unsettled mutation"
		}
	}
	return ""
}

func ledgerHasUnsettledMutation(mutations []store.MutationReservation) bool {
	for _, mutation := range mutations {
		switch mutation.State {
		case store.MutationReserved, store.MutationInFlight, store.MutationUnknown, store.MutationReconciling:
			return true
		}
	}
	return false
}

func successfulTerminalIntents(mutations []store.MutationReservation) []store.MutationReservation {
	intents := make([]store.MutationReservation, 0, 1)
	for _, mutation := range mutations {
		if mutation.State != store.MutationSucceeded {
			continue
		}
		if mutation.ToolName == mcp.ToolRequestClarification && collaboration.IsRequestRejection(mutation.Result) {
			continue
		}
		switch mutation.ToolName {
		case mcp.ToolCompletePlanning, mcp.ToolRequestClarification, mcp.ToolReportBlocked, mcp.ToolRequestReview, mcp.ToolSubmitReview, mcp.ToolConfirmPriorTerminalIntent:
			intents = append(intents, mutation)
		}
	}
	return intents
}

func promptFailureDiagnostic(request OutcomeReconciliation) string {
	if request.PromptError != "" {
		diagnostic := "Agent prompt failed"
		switch request.PromptError {
		case PromptErrorDeadline:
			diagnostic = "Agent prompt deadline exceeded"
		case PromptErrorCancellation:
			diagnostic = "Agent prompt was cancelled"
		case PromptErrorInvalidResponse:
			diagnostic = "Agent prompt returned an invalid outcome"
		case PromptErrorSubscriptionQuota:
			return subscriptionFailureDiagnostic(providerauth.ErrQuota, request.PromptProviderDiagnostic)
		case PromptErrorSubscriptionAuth:
			return subscriptionFailureDiagnostic(providerauth.ErrAuthentication, request.PromptProviderDiagnostic)
		case PromptErrorSubscriptionConfiguration:
			return subscriptionFailureDiagnostic(providerauth.ErrConfiguration, request.PromptProviderDiagnostic)
		}
		if strings.TrimSpace(request.PromptDiagnostic) != "" {
			diagnostic += ": " + request.PromptDiagnostic
		}
		return diagnostic
	}
	if !request.PromptResponse.Admitted {
		return "Agent prompt admission is unconfirmed"
	}
	switch request.PromptResponse.Status {
	case agent.Completed:
		if request.PromptResponse.LimitReached {
			return "Agent prompt reached its runtime limit"
		}
		return ""
	case agent.Aborted:
		diagnostic := request.PromptProviderDiagnostic
		if diagnostic == nil {
			diagnostic = request.PromptResponse.FailureDiagnostic
		}
		if diagnostic == nil {
			return "Agent prompt was cancelled"
		}
		raw, _ := json.Marshal(diagnostic)
		validated := agent.ParseProviderDiagnostic(raw)
		summary := "Agent prompt was cancelled"
		if validated.Cause == "timeout" {
			summary = "Agent provider request timed out"
		}
		return summary + " (" + validated.Summary() + ")"
	case agent.Failed, agent.Rejected:
		return "Agent prompt failed"
	case agent.Unknown:
		return "Agent prompt outcome is unknown"
	default:
		return "Agent prompt returned an invalid outcome"
	}
}

func promptTerminalStatus(request OutcomeReconciliation) store.AgentTurnStatus {
	if request.PromptError == PromptErrorDeadline {
		return store.AgentTurnTimedOut
	}
	if request.PromptError == PromptErrorCancellation || request.PromptResponse != nil && request.PromptResponse.Admitted && request.PromptResponse.Status == agent.Aborted {
		return store.AgentTurnInterrupted
	}
	return store.AgentTurnFailed
}

func encodedPromptOutcome(response *agent.Outcome) json.RawMessage {
	if response == nil {
		return nil
	}
	encoded, _ := json.Marshal(agent.OutcomeEvidence{Admitted: response.Admitted, Status: response.Status, LimitReached: response.LimitReached, StepBudget: response.StepBudget})
	return encoded
}

func infrastructureObservation(observedAt time.Time, status store.AgentTurnStatus, promptOutcome json.RawMessage, diagnostic string) store.AgentTurnSettlementObservation {
	return store.AgentTurnSettlementObservation{
		ObservedAt: observedAt, Outcome: workflow.TurnOutcomeInfrastructureFailed, Diagnostic: diagnostic,
		Completion: store.AgentTurnCompletion{Status: status, Outcome: promptOutcome, LastError: diagnostic},
	}
}

func (reconciler *OutcomeReconciler) sanitizeObservation(observation store.AgentTurnSettlementObservation, secrets []string) store.AgentTurnSettlementObservation {
	// Redact both before and after normalization: the first pass protects raw
	// provider bundles; the last pass catches credentials reconstructed when
	// control/format characters are removed. Downstream cleanup is idempotent.
	observation.HandoffContext = observation.HandoffContext.Map(func(value string) string {
		return reconciler.redactCredentials(workflow.CleanHandoffText(reconciler.redactCredentials(value, secrets)), secrets)
	})
	observation.Diagnostic = reconciler.sanitizeDiagnostic(observation.Diagnostic, secrets)
	observation.Completion.LastError = reconciler.sanitizeDiagnostic(observation.Completion.LastError, secrets)
	if observation.Outcome == workflow.TurnOutcomeBlocked && observation.Diagnostic == "" {
		observation.Outcome = workflow.TurnOutcomeInfrastructureFailed
		observation.Completion.Status = store.AgentTurnFailed
		observation.Diagnostic = "report_blocked terminal evidence has no safe diagnostic"
		observation.Completion.LastError = observation.Diagnostic
	}
	if observation.Outcome == workflow.TurnOutcomeInfrastructureFailed && observation.Diagnostic == "" {
		observation.Diagnostic = "Agent Turn outcome reconciliation failed"
		observation.Completion.LastError = observation.Diagnostic
	}
	return observation
}

func (reconciler *OutcomeReconciler) redactCredentials(value string, secrets []string) string {
	if reconciler.providerRedactor != nil {
		value = reconciler.providerRedactor(value)
	}
	value = reconciler.redactProviderDiagnostic(value)
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[REDACTED]")
		}
	}
	return value
}

func (reconciler *OutcomeReconciler) sanitizeDiagnostic(value string, secrets []string) string {
	value = reconciler.redactCredentials(value, secrets)
	value = strings.Map(func(character rune) rune {
		if unicode.IsControl(character) {
			return ' '
		}
		return character
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	// Diagnostics stay flattened. Normalize format characters before the final
	// redaction too, so publication cleanup cannot reconstruct provider secrets.
	value = reconciler.redactCredentials(workflow.CleanHandoffText(value), secrets)
	runes := []rune(value)
	if len(runes) > maxOutcomeDiagnosticRunes {
		value = string(runes[:maxOutcomeDiagnosticRunes])
	}
	return value
}

func decodeExactObject(raw json.RawMessage, target any) bool {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && decoder.Decode(&struct{}{}) == io.EOF
}

func jsonObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && object != nil
}

func exactNumericResource(resource string, repositoryID, resourceID int64) bool {
	want := strconv.FormatInt(repositoryID, 10) + ":" + strconv.FormatInt(resourceID, 10)
	return resource == want
}

func exactBranchResource(resource string, repositoryID int64) (string, bool) {
	prefix := strconv.FormatInt(repositoryID, 10) + ":"
	branch := strings.TrimPrefix(resource, prefix)
	return branch, strings.HasPrefix(resource, prefix) && validObservedRef(branch)
}

func exactOpenPullRequestResource(resource string, repositoryID int64) (string, string, bool) {
	prefix := strconv.FormatInt(repositoryID, 10) + ":"
	refs := strings.TrimPrefix(resource, prefix)
	head, base, found := strings.Cut(refs, ":")
	return head, base, strings.HasPrefix(resource, prefix) && found && !strings.Contains(base, ":") && validObservedRef(head) && validObservedRef(base) && head != base
}

func validObservedRef(value string) bool {
	if strings.TrimSpace(value) != value || value == "" || value == "@" || strings.HasPrefix(value, "/") ||
		strings.HasSuffix(value, "/") || strings.HasSuffix(value, ".") || strings.Contains(value, "..") ||
		strings.Contains(value, "@{") || strings.Contains(value, "//") || strings.ContainsAny(value, "~^:?*[\\\x00") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || strings.HasPrefix(segment, ".") || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	for _, character := range value {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return false
		}
	}
	return true
}

func matchesDeveloperPullRequest(pullRequest githubapi.PullRequest, repository store.AgentTurnRepository, result struct {
	Outcome           string `json:"outcome"`
	PullRequestID     int64  `json:"pull_request_id"`
	PullRequestNumber int64  `json:"pull_request_number"`
	HeadSHA           string `json:"head_sha"`
}, branch, base string) bool {
	return pullRequest.ID == result.PullRequestID && int64(pullRequest.Number) == result.PullRequestNumber &&
		strings.EqualFold(pullRequest.State, "open") && !pullRequest.Merged && strings.TrimSpace(pullRequest.NodeID) != "" &&
		pullRequest.Head.Ref == branch && pullRequest.Head.SHA == result.HeadSHA && pullRequest.Head.Label == repository.Owner+":"+branch &&
		pullRequest.Base.Ref == base && strings.TrimSpace(pullRequest.Base.SHA) != "" && pullRequest.Base.Label == repository.Owner+":"+base
}

func matchesReviewerPullRequest(pullRequest githubapi.PullRequest, repository store.AgentTurnRepository, proposal store.AgentTurnChangeProposal) bool {
	return pullRequest.ID == proposal.PullRequestID && int64(pullRequest.Number) == proposal.PullRequestNumber &&
		strings.EqualFold(pullRequest.State, "open") && !pullRequest.Merged && strings.TrimSpace(pullRequest.NodeID) != "" &&
		pullRequest.Head.Ref == proposal.HeadRef && strings.TrimSpace(pullRequest.Head.SHA) != "" && pullRequest.Head.Label == repository.Owner+":"+proposal.HeadRef &&
		pullRequest.Base.Ref == proposal.BaseRef && strings.TrimSpace(pullRequest.Base.SHA) != "" && pullRequest.Base.Label == repository.Owner+":"+proposal.BaseRef
}

func settlementChangeProposal(execution store.AgentTurnExecutionContext, pullRequest githubapi.PullRequest) *store.AgentTurnSettlementChangeProposal {
	return &store.AgentTurnSettlementChangeProposal{
		WorkflowID: execution.WorkflowID, RepositoryID: execution.Repository.ID,
		RepositoryOwner: execution.Repository.Owner, RepositoryName: execution.Repository.Name,
		PullRequestID: pullRequest.ID, PullRequestNumber: int64(pullRequest.Number), PullRequestNodeID: pullRequest.NodeID,
		Status: "OPEN", Active: true, BaseRef: pullRequest.Base.Ref, BaseSHA: pullRequest.Base.SHA,
		HeadRef: pullRequest.Head.Ref, HeadSHA: pullRequest.Head.SHA,
	}
}

func containsCredentialInProposal(proposal *store.AgentTurnSettlementChangeProposal, credential string) bool {
	if proposal == nil || credential == "" {
		return false
	}
	return containsCredential(proposal.WorkflowID, credential) || containsCredential(proposal.RepositoryOwner, credential) ||
		containsCredential(proposal.RepositoryName, credential) || containsCredential(proposal.PullRequestNodeID, credential) ||
		containsCredential(proposal.BaseRef, credential) || containsCredential(proposal.BaseSHA, credential) ||
		containsCredential(proposal.HeadRef, credential) || containsCredential(proposal.HeadSHA, credential)
}

func containsCredentialInReview(review *workflow.ReviewIdentity, credential string) bool {
	return review != nil && (containsCredential(review.NodeID, credential) || containsCredential(review.HeadSHA, credential))
}

func containsAnyCredentialInProposal(proposal *store.AgentTurnSettlementChangeProposal, fresh *[]string) bool {
	if proposal == nil || fresh == nil {
		return false
	}
	for _, credential := range *fresh {
		if containsCredentialInProposal(proposal, credential) {
			return true
		}
	}
	return false
}

func containsAnyCredentialInReview(review *workflow.ReviewIdentity, fresh *[]string) bool {
	if review == nil || fresh == nil {
		return false
	}
	for _, credential := range *fresh {
		if containsCredentialInReview(review, credential) {
			return true
		}
	}
	return false
}

func containsCredential(value, credential string) bool {
	return credential != "" && strings.Contains(value, credential)
}

// Summary pressure is not failure. Only positive, complete, successful budget
// settlement can classify incomplete work as exhaustion rather than transport,
// provider, cancellation, token limit, or uncertain failure.
func stepBudgetExhausted(request OutcomeReconciliation) bool {
	r := request.PromptResponse
	return request.PromptError == "" && r != nil && r.Admitted && r.Status == agent.Completed && !r.LimitReached && r.StepBudget != nil && r.StepBudget.Valid() && r.StepBudget.Complete && r.StepBudget.Stopped
}
func budgetExhaustionObservation(at time.Time, outcome json.RawMessage, request OutcomeReconciliation, reason string) store.AgentTurnSettlementObservation {
	b := request.PromptResponse.StepBudget
	diagnostic := fmt.Sprintf("step_budget_exhausted: limit=%s used=%d responses=%d complete=true; %s", b.Limit.String(), b.Used, b.Responses, reason)
	if summary := strings.TrimSpace(request.PromptResponse.BudgetSummary); summary != "" {
		diagnostic += "; agent summary: " + summary
	}
	var evidence agent.OutcomeEvidence
	_ = json.Unmarshal(outcome, &evidence)
	evidence.StepBudgetExhausted = true
	outcome, _ = json.Marshal(evidence)
	return store.AgentTurnSettlementObservation{ObservedAt: at, Outcome: workflow.TurnOutcomeBlocked, Diagnostic: diagnostic, HandoffContext: &workflow.HandoffContext{Explanation: "The Agent Turn reached its configured step budget before it could complete the required work."}, Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded, Outcome: outcome}}
}

// Do not append arbitrary PromptDiagnostic to prerequisite Human Handoffs.
// Revalidate separately carried structured evidence before including its summary.
func subscriptionFailureDiagnostic(cause error, diagnostic *agent.ProviderDiagnostic) string {
	if diagnostic == nil {
		return cause.Error()
	}
	raw, _ := json.Marshal(diagnostic)
	return cause.Error() + " (" + agent.ParseProviderDiagnostic(raw).Summary() + ")"
}
