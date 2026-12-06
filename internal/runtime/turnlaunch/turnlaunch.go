// Package turnlaunch carries the per-launch inputs an agent runtime adapter
// consumes to configure the agent connection of one Agent Turn execution.
// The execution owner prepares them and coordinates the durable Session around
// the resulting connection itself; adapters never receive persistence,
// execution authority, or Session coordination.
package turnlaunch

import (
	"context"
	"encoding/json"
	"io"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/workflow"
)

// Preparation is the per-launch input for configuring one agent connection.
// Key is the credential-free execution identity used for runtime binding
// checks and event correlation.
type Preparation struct {
	Key         execution.Key
	Transport   io.ReadWriteCloser
	StepBudget  *stepbudget.Limit
	Profile     json.RawMessage
	ProfileName string
	Policy      role.Policy
	Stage       workflow.StageDefinition
	Purpose     workflow.TurnPurpose
	Operator    agentinstructions.Operator
	MCP         agent.MCPEndpoint
	Credentials []byte
}

// Connect opens the configured agent connection for the exact Session identity
// that durable Session coordination admitted.
type Connect func(context.Context, agent.SessionIdentity) (agent.Connection, error)
