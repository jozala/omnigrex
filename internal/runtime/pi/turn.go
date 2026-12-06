package pi

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"go.opentelemetry.io/otel/attribute"
)

// TurnAdapter compiles the Pi Runtime Process contract and configures the Pi
// agent connection. Durable Session coordination belongs to the execution owner.
type TurnAdapter struct {
	StartupTimeout time.Duration
}

func (TurnAdapter) BuildProcess(p profile.Profile, key execution.Key, workflowID string, memory int64, tools map[string]string) (execution.Request, error) {
	c := p.Contract()
	if c.Name != profile.PiRuntimeName || c.Version != profile.PiRuntimeVersion || key.RuntimeProfileName != c.Name || key.RuntimeProfileVersion != c.Version || memory <= 0 {
		return execution.Request{}, execution.ErrInvalidSpec
	}
	values := map[string]string{}
	for _, entry := range c.Environment {
		// TMPDIR is the unconfigured fallback. Approved control-plane path
		// bindings take precedence while all other fixed values remain protected.
		if entry.Name == "TMPDIR" {
			if _, admitted := tools[entry.Name]; admitted {
				continue
			}
		}
		values[entry.Name] = entry.Value
	}
	for name, value := range tools {
		if !turnconfig.SafeVariable(name) || strings.ContainsRune(value, 0) {
			return execution.Request{}, execution.ErrInvalidSpec
		}
		if old, exists := values[name]; exists && old != value {
			return execution.Request{}, execution.ErrConflict
		}
		values[name] = value
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	request := execution.Request{Key: key, WorkflowID: workflowID, Image: c.Image, Platform: execution.Platform{OS: c.Platform.OS, Architecture: c.Platform.Arch}, User: strconv.Itoa(int(c.User.UID)) + ":" + strconv.Itoa(int(c.User.GID)), WorkingDir: c.Workspace, Command: c.Command, MemoryBytes: memory, PIDsLimit: c.PIDsLimit, GoldenResourceContract: c.GoldenResourceContract}
	for _, name := range names {
		request.Environment = append(request.Environment, name+"="+values[name])
	}
	for _, mount := range c.Mounts {
		request.Attachments = append(request.Attachments, execution.Attachment{Resource: mount.Name, Target: mount.Path})
	}
	for _, tmp := range c.Tmpfs {
		request.TemporaryDirectories = append(request.TemporaryDirectories, execution.TemporaryDirectory{Target: tmp.Path, SizeBytes: tmp.SizeBytes, Executable: tmp.Executable})
	}
	return request, nil
}

// Configure validates the captured Profile against the bound Runtime Profile,
// renders the Pi configuration, and returns the connector the execution owner
// invokes once durable Session coordination admits a Session identity.
func (adapter TurnAdapter) Configure(ctx context.Context, request turnlaunch.Preparation) (turnlaunch.Connect, error) {
	policies, err := role.NewPolicyCatalog([]role.ID{request.Policy.Role}, []role.Policy{request.Policy})
	if err != nil {
		return nil, ErrConfiguration
	}
	p, err := agentprofile.DecodeSnapshot(request.Profile, policies)
	if err != nil {
		return nil, ErrConfiguration
	}
	if string(p.Name()) != request.ProfileName || p.Runtime() != request.Key.RuntimeProfileName+"/"+request.Key.RuntimeProfileVersion {
		return nil, ErrConfiguration
	}
	configuration, err := Render(p, request.Policy, request.Operator, request.Stage, request.Purpose, request.MCP, request.Credentials)
	if err != nil {
		return nil, err
	}
	telemetry.AddAttributes(ctx,
		attribute.String("composed_guidance_sha256", agentinstructions.Fingerprint(configuration.Instructions)),
		attribute.String("configured_model", configuration.Selection.Model),
		attribute.String("configured_thinking", configuration.Selection.Thinking))
	return func(ctx context.Context, identity agent.SessionIdentity) (agent.Connection, error) {
		configuration.StepBudget = request.StepBudget
		configuration.Session = &identity
		return Start(ctx, request.Transport, configuration, Options{CallerDeadlineOnly: true, StartupTimeout: adapter.StartupTimeout, DeferStartupCompletion: true, EventContext: agentevent.Context{TurnID: request.Key.AgentTurnID, AgentSessionID: request.Key.AgentSessionID}})
	}, nil
}
