package agentturn

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// PromptRefresh is the application context refreshed under the launched
// Turn's fence after runtime readiness, and the default branch revision
// resolved for the launch.
type PromptRefresh struct {
	Execution        store.AgentTurnExecutionContext
	DefaultBranchSHA string
}

// PromptRenderer renders the prompt of one refreshed context. It neither
// fetches another context nor submits the prompt.
type PromptRenderer interface {
	Render() (string, error)
}

// PromptPreparer is the composition-injected application prompt hook. The
// execution worker refreshes it after runtime readiness, then opens mutation
// admission, and only then renders and submits the prompt.
type PromptPreparer interface {
	Refresh(context.Context, PromptRefresh) (PromptRenderer, error)
}

// LegacyPromptPreparer binds the legacy event envelope to the deployment's
// current Workflow Definition and Role Policies.
type LegacyPromptPreparer struct {
	definition workflow.Definition
	policies   role.PolicyCatalog
}

var _ PromptPreparer = (*LegacyPromptPreparer)(nil)

// NewLegacyPromptPreparer validates the deployment's Definition against its
// Role Policies, including that every Stage Role can emit the outcomes the
// Definition accepts, before any prompt is prepared.
func NewLegacyPromptPreparer(definition workflow.Definition, policies role.PolicyCatalog) (*LegacyPromptPreparer, error) {
	if !definition.Valid() || len(policies.Roles()) == 0 || !sameRoleSet(definition.Roles(), policies.Roles()) {
		return nil, fmt.Errorf("%w: Workflow Definition and Role policies", ErrInvalidExecutionWorker)
	}
	if err := definition.ValidateRolePolicies(policies); err != nil {
		return nil, fmt.Errorf("%w: Workflow Definition Role capabilities: %v", ErrInvalidExecutionWorker, err)
	}
	return &LegacyPromptPreparer{definition: definition, policies: policies}, nil
}

// Refresh binds a renderer to the refreshed context and the revision the
// Turn works on: the Change Proposal head, the recovered publication head, or
// the default branch.
func (preparer *LegacyPromptPreparer) Refresh(_ context.Context, request PromptRefresh) (PromptRenderer, error) {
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
