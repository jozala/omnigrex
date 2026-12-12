// Package profilelaunch checks an Agent Profile against its Role Policy and
// composes its Pi launch inputs. Launch materializers, doctor, and diagnostics
// share it without reaching Runtime Process backends.
package profilelaunch

import (
	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// ProfileInputs checks an Agent Profile against a Role Policy and the Stage it
// serves and composes the Profile's runtime inputs with the running
// deployment's guidance. The caller supplies the step budget and the
// registered capability grant.
func ProfileInputs(profile agentprofile.Profile, policy role.Policy, operator agentinstructions.Operator, stage agentinstructions.Stage) (turnlaunch.Inputs, error) {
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
		Instructions:     operator.Compose(policy, stage, profile.Instructions()),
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
