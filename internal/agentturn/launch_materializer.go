package agentturn

import (
	"context"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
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
	inputs, err := LegacyProfileInputs(captured, policy, materializer.operator, stage, execution.Turn.Purpose)
	if err != nil {
		return turnlaunch.Inputs{}, err
	}
	inputs.StepBudget = request.StepBudget
	inputs.MCPTools = slices.Clone(request.Grant)
	telemetry.AddAttributes(ctx, attribute.String("composed_guidance_sha256", agentinstructions.Fingerprint(inputs.Instructions)))
	return inputs, nil
}

// LegacyProfileInputs checks an Agent Profile against a Role Policy and the
// Stage it serves and composes the Profile's runtime inputs with the running
// deployment's guidance. The caller supplies the step budget and the
// registered capability grant.
func LegacyProfileInputs(profile agentprofile.Profile, policy role.Policy, operator agentinstructions.Operator, stage workflow.StageDefinition, purpose workflow.TurnPurpose) (turnlaunch.Inputs, error) {
	if profile.Runtime() != runtimeprofile.PiRuntimeName+"/"+runtimeprofile.PiRuntimeVersion || profile.Role() != policy.Role || stage.Role != policy.Role {
		return turnlaunch.Inputs{}, profileBindingError("Agent Profile does not serve the Stage Role on the Pi runtime")
	}
	if err := agentprofile.ValidatePiPermissions(policy, profile.Permissions()); err != nil {
		return turnlaunch.Inputs{}, profileBindingError("Agent Profile permissions exceed the Role policy")
	}
	inputs := turnlaunch.Inputs{
		Selection:        agent.ModelSelection{Model: profile.Model(), Thinking: profile.Thinking()},
		Tools:            []string{},
		RepositorySkills: profile.Permission("skill") == agentprofile.Allow,
		Instructions:     operator.Compose(policy, stage, purpose, profile.Instructions()),
	}
	for _, name := range []string{"read", "edit", "write", "bash", "grep", "find", "ls"} {
		if profile.Permission(name) == agentprofile.Allow {
			inputs.Tools = append(inputs.Tools, name)
		}
	}
	if inputs.RepositorySkills && profile.Permission("read") != agentprofile.Allow {
		return turnlaunch.Inputs{}, profileBindingError("Agent Profile repository skills require the read tool")
	}
	return inputs, nil
}

// profileBindingError is an Agent Profile that cannot be launched under the
// current Role Policy and Stage. It is classified as turnexecution.ErrRuntimeBinding at
// launch, while its text describes only the Profile so that checks run
// without a Runtime Process, such as doctor preflight, stay accurate.
type profileBindingError string

func (err profileBindingError) Error() string    { return string(err) }
func (profileBindingError) Is(target error) bool { return target == turnexecution.ErrRuntimeBinding }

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
