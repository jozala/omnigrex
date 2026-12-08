package github

import (
	"context"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
)

// The GitHub comment channel of collaboration publication is shared by normal
// execution and recovery. The collaboration application operation never
// renders or reads GitHub artifacts.

// CollaborationPublisher returns the publication channel of one collaboration
// tool invocation.
func (provider *Provider) CollaborationPublisher(invocation mcp.Invocation) collaboration.Publisher {
	if provider.clarificationPublisher != nil {
		return provider.clarificationPublisher
	}
	scope := TurnScopeOf(invocation.Scope)
	return githubapi.ClarificationPublisher{API: provider.github,
		Credential: func(ctx context.Context) (string, error) {
			return provider.credential(ctx, mcp.ToolRequestClarification, scope.Role, scope.Repository)
		},
		Owner: scope.Repository.Owner, Repository: scope.Repository.Name, IssueNumber: int(scope.Issue.Number),
		Marker: githubapi.Marker{WorkflowID: scope.WorkflowID, AgentParticipantID: invocation.Scope.AgentParticipantID, OperationID: invocation.OperationID}}
}

// SignCollaborationArguments renders the channel signature into the reserved arguments.
func (provider *Provider) SignCollaborationArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	return signPublicationArguments(invocation)
}

// ReservedCollaborationArguments normalizes the persisted arguments of a
// reused reservation: a legacy reservation without a signature publishes
// unsigned, exactly as recovery expects.
func (provider *Provider) ReservedCollaborationArguments(invocation mcp.Invocation, reserved json.RawMessage) json.RawMessage {
	return reservedSignatureArguments(invocation.Name, reserved)
}

// CollaborationPublicationFailure classifies a channel delivery failure.
func (provider *Provider) CollaborationPublicationFailure(err error) error {
	return classifyGitHubMutationError(err)
}

// FailureRecordMessage renders a durable failure record that this provider
// authored, such as a channel delivery or GitHub observation failure.
func (provider *Provider) FailureRecordMessage(record string) (string, bool) {
	return failureRecordMessage(record)
}

// RecoveryCollaborationPublisher returns the publication channel that
// recovery reconciles one reserved collaboration publication against, bound to
// the recovered Turn and its reservation.
func (provider *Provider) RecoveryCollaborationPublisher(invocation mcp.Invocation, reservation mcp.MutationReservation) (collaboration.Publisher, error) {
	recovery, ok := RecoveryOf(invocation.Scope)
	if !ok {
		return nil, mcp.ErrInvalidMutationReconciliation
	}
	if provider.clarificationPublisher != nil {
		return provider.clarificationPublisher, nil
	}
	metadata := reservation.Metadata
	if !(metadata.ExternalService == "omnigrex" && metadata.ExternalResourceID == recovery.WorkflowID) && !(metadata.ExternalService == "github" && exactNumericResource(metadata.ExternalResourceID, recovery.Repository.ID, recovery.Issue.ID)) {
		return nil, mcp.ErrInvalidMutationReconciliation
	}
	return githubapi.ClarificationPublisher{API: provider.github,
		Credential: func(ctx context.Context) (string, error) {
			return provider.recoveryCredential(ctx, recovery.Role, reservation.ToolName, recovery.Repository)
		},
		Owner: recovery.Repository.Owner, Repository: recovery.Repository.Name, IssueNumber: int(recovery.Issue.Number),
		Marker: githubapi.Marker{WorkflowID: recovery.WorkflowID, AgentParticipantID: invocation.Scope.AgentParticipantID, OperationID: reservation.ID}}, nil
}
