package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
)

// The GitHub-path tools still execute through Backend and depend on legacy
// Store state through registration-bound ports in phase one. Slice S7a moves
// them, with these ports, into the GitHub capability providers.

// Backend performs one GitHub-path tool operation. It never receives the bearer token or lease credentials.
type Backend interface {
	Execute(context.Context, Invocation) (json.RawMessage, error)
}

// PublicationReadPorts lists the exact live Turn's successful publication
// evidence used to derive the publication read target.
type PublicationReadPorts interface {
	ListPublicationReads(ctx context.Context, includeReplays bool) ([]store.MutationReservation, error)
}

// PublicationTipPorts binds a validated proposed Git tip to the live publication reservation.
type PublicationTipPorts interface {
	RecordProposedPublicationTip(ctx context.Context, mutationID, tip string) error
}

// SnapshotInstallationPorts holds exact live authority while a default-branch snapshot is installed.
type SnapshotInstallationPorts interface {
	WithSnapshotInstallationFence(context.Context, execution.Key, func(context.Context) error) error
}

// ReviewHistoryPorts reports whether the live Turn's lineage already submitted a review.
type ReviewHistoryPorts interface {
	HasPriorSuccessfulReview(context.Context) (bool, error)
}

// PriorTerminalIntentPorts resolves a confirmable terminal intent of an interrupted prior Turn.
type PriorTerminalIntentPorts interface {
	GetConfirmablePriorTerminalIntent(context.Context, string) (store.MutationReservation, error)
}

// ReplaySourcePorts returns the legacy publication evidence of a reservation
// that the bound ledger returned to this registration.
type ReplaySourcePorts interface {
	ReplaySource(string) (store.MutationReservation, bool)
}

// legacyMutationPlanner and legacyReplayRestorer are the Backend's optional
// mutation hooks over the legacy reservation record.
type legacyMutationPlanner interface {
	PlanMutation(context.Context, Invocation) (MutationMetadata, error)
}

type legacyReplayRestorer interface {
	RestoreMutationReplay(context.Context, Invocation, store.MutationReservation) error
}

type gitHubTool struct {
	backend    Backend
	definition ToolDefinition
}

// GitHubToolCapabilities binds every GitHub-path tool to backend, in catalog order.
func GitHubToolCapabilities(backend Backend) ([]Capability, error) {
	if backend == nil {
		return nil, fmt.Errorf("%w: GitHub tool backend", ErrInvalidConfiguration)
	}
	capabilities := make([]Capability, len(toolCatalog))
	for index, definition := range toolCatalog {
		capabilities[index] = gitHubTool{backend: backend, definition: definition}
	}
	return capabilities, nil
}

func (tool gitHubTool) Definition() ToolDefinition { return tool.definition }

// AuthorizeCall applies the tool-specific Pull Request scope checks.
func (tool gitHubTool) AuthorizeCall(invocation Invocation) error {
	switch tool.definition.Name {
	case ToolSubmitReview, ToolCommentOnPullRequest:
		if invocation.Scope.PullRequest == nil {
			return &CallRejection{Message: "tool is unavailable in this turn"}
		}
	case ToolOpenPR:
		if invocation.Scope.PullRequest != nil {
			return &CallRejection{Message: "tool is unavailable in this turn"}
		}
	}
	return nil
}

func (tool gitHubTool) PrepareArguments(invocation Invocation) (json.RawMessage, error) {
	if !signedPublicationTool(invocation.Name) {
		return invocation.Arguments, nil
	}
	return SignPublicationArguments(invocation)
}

func (tool gitHubTool) PlanMutation(ctx context.Context, invocation Invocation) (MutationMetadata, error) {
	invocation.Mutation = gitHubMutationMetadata(invocation.Name, invocation.Scope)
	if planner, ok := tool.backend.(legacyMutationPlanner); ok {
		return planner.PlanMutation(ctx, invocation)
	}
	return invocation.Mutation, nil
}

func (tool gitHubTool) RestoreMutationReplay(ctx context.Context, invocation Invocation, source MutationReservation) error {
	restorer, ok := tool.backend.(legacyReplayRestorer)
	if !ok {
		return ErrToolDependency
	}
	ports, ok := invocation.Ports.(ReplaySourcePorts)
	if !ok {
		return ErrToolDependency
	}
	record, found := ports.ReplaySource(source.ID)
	if !found || record.ID != source.ID || record.AgentTurnID != source.Provenance.AgentTurnID ||
		record.ExecutionEpoch != source.Provenance.ExecutionEpoch || record.ToolName != source.ToolName ||
		record.OperationID != source.OperationID || MutationState(record.State) != source.State {
		return ErrToolPrecondition
	}
	return restorer.RestoreMutationReplay(ctx, invocation, record)
}

func (tool gitHubTool) ReservedArguments(invocation Invocation, reserved json.RawMessage) json.RawMessage {
	return ReservedSignatureArguments(invocation.Name, reserved)
}

func (tool gitHubTool) Execute(ctx context.Context, invocation Invocation) (json.RawMessage, error) {
	if invocation.Class == ReadTool && publicationBoundRead(invocation.Name) {
		if resolver, ok := tool.backend.(publicationReadResolver); ok && invocation.Scope.Role == role.Developer {
			target, err := resolvePublicationReadTarget(ctx, resolver, invocation)
			if err != nil {
				return nil, err
			}
			invocation.readTarget = &target
		}
	}
	switch invocation.Name {
	case ToolRefreshDefaultBranch:
		if ports, ok := invocation.Ports.(SnapshotInstallationPorts); ok {
			key := snapshotExecutionKey(invocation.Scope)
			invocation.installFence = func(ctx context.Context, apply func(context.Context) error) error {
				return ports.WithSnapshotInstallationFence(ctx, key, apply)
			}
		}
	case ToolPublishChanges:
		ports, ok := invocation.Ports.(PublicationTipPorts)
		if !ok {
			return nil, ErrToolDependency
		}
		mutationID := invocation.OperationID
		invocation.recordProposedTip = func(ctx context.Context, head string) error {
			return ports.RecordProposedPublicationTip(ctx, mutationID, head)
		}
	}
	return tool.backend.Execute(ctx, invocation)
}

func resolvePublicationReadTarget(ctx context.Context, resolver publicationReadResolver, invocation Invocation) (publicationReadTarget, error) {
	ports, ok := invocation.Ports.(PublicationReadPorts)
	if !ok {
		return publicationReadTarget{}, ErrToolDependency
	}
	mutations, err := ports.ListPublicationReads(ctx, !invocation.Scope.RecoveredPublication)
	if err != nil {
		return publicationReadTarget{}, ErrToolDependency
	}
	return resolver.resolvePublicationRead(invocation.Scope, mutations)
}

func gitHubMutationMetadata(tool string, scope ToolScope) MutationMetadata {
	metadata := MutationMetadata{ExternalService: "github"}
	switch tool {
	case ToolRefreshDefaultBranch:
		metadata.ExternalService = "workspace"
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s:%s:%s:%d", scope.Repository.ID, scope.AgentParticipantID, scope.AgentSessionID, scope.AgentTurnID, scope.ExecutionEpoch)
	case ToolPublishChanges:
		metadata.ExternalService = "git"
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s", scope.Repository.ID, scope.Branch)
		metadata.ExpectedSHA = scope.HeadSHA
	case ToolOpenPR:
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s:%s", scope.Repository.ID, scope.Branch, scope.DefaultBranch)
		metadata.ExpectedSHA = scope.HeadSHA
	case ToolRequestReview:
		metadata.ExternalResourceID = fmt.Sprintf("%d:%s", scope.Repository.ID, scope.Branch)
		metadata.ExpectedSHA = scope.HeadSHA
	case ToolSubmitReview, ToolCommentOnPullRequest:
		if scope.PullRequest != nil {
			metadata.ExternalResourceID = fmt.Sprintf("%d:%d", scope.Repository.ID, scope.PullRequest.ID)
		}
		metadata.ExpectedSHA = scope.HeadSHA
	case ToolCommentOnIssue:
		metadata.ExternalResourceID = fmt.Sprintf("%d:%d", scope.Repository.ID, scope.Issue.ID)
	}
	return metadata
}

var (
	errMissingAgentProfileIdentity = errors.New("agent profile identity is unavailable for signing")
	errMissingRoleDisplayName      = errors.New("role display name is unavailable for signing")
)

const postedBodyTooLongMessage = "comment body with signature exceeds GitHub limit; shorten the body without changing its meaning"

// placeholderMarkerOperationID stands in for the reservation UUID when
// measuring the exact posted length. Reservation IDs are UUIDs, so the
// placeholder renders a marker of exactly the posted length.
const placeholderMarkerOperationID = "00000000-0000-4000-8000-000000000000"

func signedPublicationTool(tool string) bool {
	switch tool {
	case ToolPublishPlanCheckpoint, ToolRequestClarification, ToolCommentOnIssue, ToolCommentOnPullRequest, ToolSubmitReview, ToolRequestReview:
		return true
	default:
		return false
	}
}

// SignPublicationArguments persists the rendered signature footer with each
// new comment or review mutation reservation. The footer is stored in the
// reservation request so recovery reconstructs the exact published body even
// if a Role display name subsequently changes, and so pre-deployment
// reservations without a signature stay distinguishable as unsigned. It also
// checks the complete body, including its signature and hidden marker, before
// posting, and never truncates agent text. Any agent-supplied signature is
// replaced with the validated participant identity. Rejections are
// *CallRejection with a safe message.
func SignPublicationArguments(invocation Invocation) (json.RawMessage, error) {
	tool, args, scope := invocation.Name, invocation.Arguments, invocation.Scope
	invalid := &CallRejection{Message: "invalid tool arguments"}
	if !signedPublicationTool(tool) {
		return nil, invalid
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(args, &object) != nil {
		return nil, invalid
	}
	var body struct {
		Body string `json:"body"`
	}
	if json.Unmarshal(args, &body) != nil {
		return nil, invalid
	}
	if tool == ToolRequestReview {
		var handoff struct {
			Summary string `json:"summary"`
		}
		if json.Unmarshal(args, &handoff) != nil {
			return nil, invalid
		}
		body.Body = reviewHandoffBody(handoff.Summary, scope.HeadSHA)
	}
	var inline []string
	if tool == ToolSubmitReview {
		var review struct {
			Comments []struct {
				Body string `json:"body"`
			} `json:"comments"`
		}
		if json.Unmarshal(args, &review) != nil {
			return nil, invalid
		}
		for _, comment := range review.Comments {
			inline = append(inline, comment.Body)
		}
	}
	if scope.AgentProfileName == "" {
		return nil, &CallRejection{Message: errMissingAgentProfileIdentity.Error()}
	}
	if scope.RoleDisplayName == "" {
		return nil, &CallRejection{Message: errMissingRoleDisplayName.Error()}
	}
	signature := githubapi.RenderSignature(scope.AgentProfileName, scope.RoleDisplayName)
	object["signature"] = json.RawMessage(strconv.Quote(signature))
	signed, err := canonicalJSON(mustMarshalJSON(object))
	if err != nil {
		return nil, invalid
	}
	markerIdentity := githubapi.Marker{
		WorkflowID: scope.WorkflowID, AgentParticipantID: scope.AgentParticipantID, OperationID: placeholderMarkerOperationID,
	}
	marker, err := githubapi.RenderMarker(markerIdentity)
	if err != nil {
		return nil, invalid
	}
	if tool == ToolSubmitReview {
		final, err := githubapi.EnsureMarker(githubapi.AppendSignature(body.Body, signature), markerIdentity)
		if err != nil {
			return nil, invalid
		}
		if err := githubapi.CheckFinalBodyLength(final); err != nil {
			return nil, &CallRejection{Message: postedBodyTooLongMessage}
		}
		for _, commentBody := range inline {
			if err := githubapi.CheckPostedBodyLength(githubapi.AppendSignature(commentBody, signature), ""); err != nil {
				return nil, &CallRejection{Message: postedBodyTooLongMessage}
			}
		}
		return signed, nil
	}
	if err := githubapi.CheckPostedBodyLength(githubapi.AppendSignature(body.Body, signature), marker); err != nil {
		return nil, &CallRejection{Message: postedBodyTooLongMessage}
	}
	return signed, nil
}

// ReservedSignatureArguments normalizes reused reservation arguments for
// execution. Fresh signed reservations already carry the persisted footer;
// legacy reservations without one gain an explicitly empty footer so the
// capability publishes them unsigned, exactly as recovery expects. Tools
// without a signature footer are returned untouched.
func ReservedSignatureArguments(tool string, request json.RawMessage) json.RawMessage {
	if !signedPublicationTool(tool) {
		return request
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(request, &object) != nil {
		return request
	}
	if _, ok := object["signature"]; ok {
		return request
	}
	object["signature"] = json.RawMessage(`""`)
	normalized, err := canonicalJSON(mustMarshalJSON(object))
	if err != nil {
		return request
	}
	return normalized
}
