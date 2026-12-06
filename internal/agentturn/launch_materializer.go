package agentturn

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/workflow"
	"go.opentelemetry.io/otel/attribute"
)

// LaunchMaterialization is the durable intent of one launch, read under the
// launched Turn's fence, and the capability grant registered for it.
type LaunchMaterialization struct {
	Execution store.AgentTurnExecutionContext
	Grant     []string
}

// LaunchMaterializer is the composition-injected application launch hook. The
// Launcher calls it once per launch at the late session-configuration
// boundary, after the Runtime Process started and before the agent connection
// is configured. Rejected captured intent fails closed with ErrRuntimeBinding.
type LaunchMaterializer interface {
	Materialize(context.Context, LaunchMaterialization) (turnlaunch.Inputs, error)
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
// step budget prepared with the Turn is kept, never recomputed.
type LegacyLaunchMaterializer struct {
	definition workflow.Definition
	policies   role.PolicyCatalog
	operator   agentinstructions.Operator
}

var _ LaunchMaterializer = (*LegacyLaunchMaterializer)(nil)

// NewLegacyLaunchMaterializer requires a Definition whose Roles are exactly the
// Role Policies' before any launch is materialized.
func NewLegacyLaunchMaterializer(config LegacyLaunchMaterializerConfig) (*LegacyLaunchMaterializer, error) {
	if !config.Definition.Valid() || len(config.Policies.Roles()) == 0 || !sameRoleSet(config.Definition.Roles(), config.Policies.Roles()) {
		return nil, fmt.Errorf("%w: Workflow Definition and Role policies", ErrInvalidLauncher)
	}
	return &LegacyLaunchMaterializer{definition: config.Definition, policies: config.Policies, operator: config.Operator}, nil
}

// Materialize returns the checked launch inputs of one launch.
func (materializer *LegacyLaunchMaterializer) Materialize(ctx context.Context, request LaunchMaterialization) (turnlaunch.Inputs, error) {
	execution := request.Execution
	policy, ok := materializer.policies.Lookup(execution.Participant.Role)
	if !ok {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: Role policy", ErrRuntimeBinding)
	}
	if len(request.Grant) == 0 {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: empty MCP capability grant", ErrRuntimeBinding)
	}
	for _, tool := range request.Grant {
		if !slices.Contains(policy.MCPTools, tool) {
			return turnlaunch.Inputs{}, fmt.Errorf("%w: MCP capability grant exceeds the Role policy", ErrRuntimeBinding)
		}
	}
	stage, ok := materializer.definition.Stage(execution.Turn.Stage)
	if !ok || stage.Role != policy.Role || !materializer.definition.AcceptsPurpose(stage.ID, execution.Turn.Purpose) {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: Stage and purpose", ErrRuntimeBinding)
	}
	captured, err := agentprofile.DecodeSnapshot(execution.Turn.AgentProfileConfig, materializer.policies)
	if err != nil {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: captured Agent Profile", ErrRuntimeBinding)
	}
	binding := execution.Participant.ParticipantRuntimeBinding
	if string(captured.Name()) != binding.AgentProfileName || captured.Role() != execution.Participant.Role ||
		captured.Runtime() != binding.RuntimeProfileName+"/"+binding.RuntimeProfileVersion {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: captured Agent Profile binding", ErrRuntimeBinding)
	}
	inputs, err := LegacyProfileInputs(captured, policy, materializer.operator, stage, execution.Turn.Purpose)
	if err != nil {
		return turnlaunch.Inputs{}, err
	}
	var configuration turnconfig.Configuration
	if len(execution.Turn.TurnConfiguration) > 0 {
		if err := json.Unmarshal(execution.Turn.TurnConfiguration, &configuration); err != nil {
			return turnlaunch.Inputs{}, fmt.Errorf("%w: turn configuration snapshot: %v", ErrRuntimeBinding, err)
		}
	}
	inputs.StepBudget = configuration.StepBudget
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
// current Role Policy and Stage. It is classified as ErrRuntimeBinding at
// launch, while its text describes only the Profile so that checks run
// without a Runtime Process, such as doctor preflight, stay accurate.
type profileBindingError string

func (err profileBindingError) Error() string    { return string(err) }
func (profileBindingError) Is(target error) bool { return target == ErrRuntimeBinding }

// LegacyToolGrant compiles the explicit MCP tool grant for a legacy Workflow
// Agent Turn: the full tool set of the Role's current Role Policy. The gateway
// never expands an empty grant, so the Role set is always supplied here.
func LegacyToolGrant(policy role.Policy) []string {
	return slices.Clone(policy.MCPTools)
}
