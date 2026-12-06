package agentturn

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// LegacyPromptRefresh is the legacy context refreshed under the launched
// Turn's fence after runtime readiness, and the default branch revision
// resolved for the launch.
type LegacyPromptRefresh struct {
	Execution        store.AgentTurnExecutionContext
	DefaultBranchSHA string
}

// LegacyPromptPreparer binds the legacy event envelope to the deployment's
// current Workflow Definition and Role Policies.
type LegacyPromptPreparer struct {
	definition workflow.Definition
	policies   role.PolicyCatalog
}

var _ LegacyPrompts = (*LegacyPromptPreparer)(nil)

// NewLegacyPromptPreparer validates the deployment's Definition against its
// Role Policies, including that every Stage Role can emit the outcomes the
// Definition accepts, before any prompt is prepared.
func NewLegacyPromptPreparer(definition workflow.Definition, policies role.PolicyCatalog) (*LegacyPromptPreparer, error) {
	if !definition.Valid() || len(policies.Roles()) == 0 || !sameRoleSet(definition.Roles(), policies.Roles()) {
		return nil, fmt.Errorf("%w: Workflow Definition and Role policies", turnexecution.ErrInvalidExecutionWorker)
	}
	if err := definition.ValidateRolePolicies(policies); err != nil {
		return nil, fmt.Errorf("%w: Workflow Definition Role capabilities: %v", turnexecution.ErrInvalidExecutionWorker, err)
	}
	return &LegacyPromptPreparer{definition: definition, policies: policies}, nil
}

// Refresh binds a renderer to the refreshed context and the revision the
// Turn works on: the Change Proposal head, the recovered publication head, or
// the default branch.
func (preparer *LegacyPromptPreparer) Refresh(_ context.Context, request LegacyPromptRefresh) (turnexecution.PromptRenderer, error) {
	currentHead := request.DefaultBranchSHA
	if request.Execution.ChangeProposal != nil {
		currentHead = request.Execution.ChangeProposal.HeadSHA
	} else if request.Execution.Publication != nil {
		currentHead = request.Execution.Publication.HeadSHA
	}
	return legacyPromptRenderer{execution: request.Execution, currentHead: currentHead, definition: preparer.definition, policies: preparer.policies}, nil
}

type legacyPromptRenderer struct {
	execution   store.AgentTurnExecutionContext
	currentHead string
	definition  workflow.Definition
	policies    role.PolicyCatalog
}

func (renderer legacyPromptRenderer) Render() (string, error) {
	return BuildEventEnvelope(renderer.execution, renderer.currentHead, renderer.definition, renderer.policies)
}
