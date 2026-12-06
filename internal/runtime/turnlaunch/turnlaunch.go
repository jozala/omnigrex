// Package turnlaunch carries the per-launch inputs an agent runtime adapter
// consumes to configure the agent connection of one Agent Turn execution.
// The execution owner prepares them and coordinates the durable Session around
// the resulting connection itself; adapters never receive persistence,
// execution authority, Session coordination, or application configuration.
package turnlaunch

import (
	"io"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// Inputs are the checked, neutral runtime inputs of one launch. The
// application launch materializer produces them from durable intent and the
// launching deployment's current policy; the adapter delivers them verbatim
// rather than rediscovering Profile, Role, or Stage policy.
//
// StepBudget is the effective budget frozen when the Agent Turn was prepared,
// or nil when none was prepared. Tools are the runtime-local tools the launch
// enables and RepositorySkills enables checkout-local skills. Instructions are
// composed for this launch. MCPTools is exactly the registered capability
// grant.
type Inputs struct {
	StepBudget       *stepbudget.Limit
	Selection        agent.ModelSelection
	Tools            []string
	RepositorySkills bool
	Instructions     string
	MCPTools         []string
}

// Preparation is the per-launch input for configuring one agent connection.
// Key is the credential-free execution identity used for runtime binding
// checks and event correlation.
type Preparation struct {
	Key         execution.Key
	Transport   io.ReadWriteCloser
	Inputs      Inputs
	MCP         agent.MCPEndpoint
	Credentials []byte
}
