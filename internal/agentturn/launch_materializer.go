package agentturn

import (
	"context"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"go.opentelemetry.io/otel/attribute"
)

// LegacyLaunchMaterialization is the durable intent of one legacy launch,
// read under the launched Turn's fence, the capability grant registered for
// it, and the step budget prepared with the Turn.
type LegacyLaunchMaterialization struct {
	Execution  store.AgentTurnExecutionContext
	Grant      []string
	StepBudget *stepbudget.Limit
}

// LegacyLaunchMaterializerConfig is the launching deployment's legacy Workflow
// configuration: its Definition, Role Policies, and startup-loaded operator
// guidance.
type LegacyLaunchMaterializerConfig struct {
	Definition workflow.Definition
	Policies   role.PolicyCatalog
	Operator   agentinstructions.Operator
}

// LegacyLaunchMaterializer revalidates a legacy Agent Turn's captured Stage,
// Purpose, and Agent Profile against the launching deployment's Definition and
// Role Policy and composes that deployment's guidance for every launch. The
// step budget prepared with the Turn, parsed once by the platform, is kept,
// never recomputed.
type LegacyLaunchMaterializer struct {
	definition workflow.Definition
	policies   role.PolicyCatalog
	operator   agentinstructions.Operator
}

var _ LegacyLaunchInputs = (*LegacyLaunchMaterializer)(nil)

// NewLegacyLaunchMaterializer requires a Definition whose Roles are exactly the
// Role Policies' before any launch is materialized.
func NewLegacyLaunchMaterializer(config LegacyLaunchMaterializerConfig) (*LegacyLaunchMaterializer, error) {
	if !config.Definition.Valid() || len(config.Policies.Roles()) == 0 || !sameRoleSet(config.Definition.Roles(), config.Policies.Roles()) {
		return nil, fmt.Errorf("%w: Workflow Definition and Role policies", turnexecution.ErrInvalidLauncher)
	}
	return &LegacyLaunchMaterializer{definition: config.Definition, policies: config.Policies, operator: config.Operator}, nil
}

// Materialize returns the checked launch inputs of one launch.
func (materializer *LegacyLaunchMaterializer) Materialize(ctx context.Context, request LegacyLaunchMaterialization) (turnlaunch.Inputs, error) {
	execution := request.Execution
	policy, ok := materializer.policies.Lookup(execution.Participant.Role)
	if !ok {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: Role policy", turnexecution.ErrRuntimeBinding)
	}
	if len(request.Grant) == 0 {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: empty MCP capability grant", turnexecution.ErrRuntimeBinding)
	}
	for _, tool := range request.Grant {
		if !slices.Contains(policy.MCPTools, tool) {
			return turnlaunch.Inputs{}, fmt.Errorf("%w: MCP capability grant exceeds the Role policy", turnexecution.ErrRuntimeBinding)
		}
	}
	stage, ok := materializer.definition.Stage(execution.Turn.Stage)
	if !ok || stage.Role != policy.Role || !materializer.definition.AcceptsPurpose(stage.ID, execution.Turn.Purpose) {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: Stage and purpose", turnexecution.ErrRuntimeBinding)
	}
	captured, err := agentprofile.DecodeSnapshot(execution.Turn.AgentProfileConfig, materializer.policies)
	if err != nil {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: captured Agent Profile", turnexecution.ErrRuntimeBinding)
	}
	binding := execution.Participant.ParticipantRuntimeBinding
	if string(captured.Name()) != binding.AgentProfileName || captured.Role() != execution.Participant.Role ||
		captured.Runtime() != binding.RuntimeProfileName+"/"+binding.RuntimeProfileVersion {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: captured Agent Profile binding", turnexecution.ErrRuntimeBinding)
	}
	inputs, err := composition.ProfileInputs(captured, policy, materializer.operator, LegacyStage(stage, execution.Turn.Purpose))
	if err != nil {
		return turnlaunch.Inputs{}, err
	}
	inputs.StepBudget = request.StepBudget
	inputs.MCPTools = slices.Clone(request.Grant)
	telemetry.AddAttributes(ctx, attribute.String("composed_guidance_sha256", agentinstructions.Fingerprint(inputs.Instructions)))
	return inputs, nil
}

// LegacyStage is the guidance of a legacy Stage for one Turn purpose.
func LegacyStage(stage workflow.StageDefinition, purpose workflow.TurnPurpose) agentinstructions.Stage {
	return agentinstructions.Stage{
		ID: string(stage.ID), Role: stage.Role, Instructions: stage.Instructions,
		Purpose: string(purpose), PurposeInstructions: stage.PurposeInstructions[purpose],
	}
}

// LegacyToolGrant compiles the explicit MCP tool grant for a legacy Workflow
// Agent Turn: the full tool set of the Role's current Role Policy. The gateway
// never expands an empty grant, so the Role set is always supplied here.
func LegacyToolGrant(policy role.Policy) []string {
	return slices.Clone(policy.MCPTools)
}

func sameRoleSet(left, right []role.ID) bool {
	if len(left) != len(right) {
		return false
	}
	roles := make(map[role.ID]struct{}, len(left))
	for _, roleID := range left {
		roles[roleID] = struct{}{}
	}
	for _, roleID := range right {
		if _, ok := roles[roleID]; !ok {
			return false
		}
	}
	return true
}
