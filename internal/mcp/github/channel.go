package github

import (
	"context"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/store"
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
	return githubapi.ClarificationPublisher{API: provider.github,
		Credential: func(ctx context.Context) (string, error) {
			return provider.credential(ctx, mcp.ToolRequestClarification, invocation.Scope.Role, invocation.Scope.Repository)
		},
		Owner: invocation.Scope.Repository.Owner, Repository: invocation.Scope.Repository.Name, IssueNumber: int(invocation.Scope.Issue.Number),
		Marker: githubapi.Marker{WorkflowID: invocation.Scope.WorkflowID, AgentParticipantID: invocation.Scope.AgentParticipantID, OperationID: invocation.OperationID}}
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

func (reconciler *ProductionReconciler) clarificationDelivery(scope store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (collaboration.Publisher, error) {
	if reconciler.clarificationPublisher != nil {
		return reconciler.clarificationPublisher, nil
	}
	if !(mutation.ExternalService == "omnigrex" && mutation.ExternalResourceID == scope.WorkflowID) && !(mutation.ExternalService == "github" && exactNumericResource(mutation.ExternalResourceID, scope.Repository.ID, scope.Issue.ID)) {
		return nil, ErrInvalidMutationReconciliation
	}
	return githubapi.ClarificationPublisher{API: reconciler.github,
		Credential: func(ctx context.Context) (string, error) {
			return reconciler.credentialForTool(ctx, scope.Role, mutation.ToolName, scope.Repository)
		},
		Owner: scope.Repository.Owner, Repository: scope.Repository.Name, IssueNumber: int(scope.Issue.Number),
		Marker: githubapi.Marker{WorkflowID: scope.WorkflowID, AgentParticipantID: scope.Turn.AgentParticipantID, OperationID: mutation.ID}}, nil
}
