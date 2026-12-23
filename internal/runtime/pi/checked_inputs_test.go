package pi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/pi"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

const checkedInputsSession = "20000000-0000-4000-8000-000000000001"

func checkedInputsPreparation(t *testing.T, transport net.Conn, inputs turnlaunch.Inputs) turnlaunch.Preparation {
	t.Helper()
	return turnlaunch.Preparation{
		Key: execution.Key{
			AssignmentID: "10000000-0000-4000-8000-000000000001", AgentSessionID: checkedInputsSession,
			AgentTurnID: "30000000-0000-4000-8000-000000000001", ExecutionEpoch: 7,
			RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
		},
		Transport: transport,
		Inputs:    inputs,
		MCP: agent.MCPEndpoint{Name: "omnigrex", URL: "http://127.0.0.1:8844/mcp", Headers: []agent.Header{{
			Name: "Authorization", Value: "Bearer " + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
		}}},
		Credentials: []byte(`{"openai":{"type":"api_key","key":"literal-secret"}}`),
	}
}

// Pi consumes the checked inputs produced by the launch materializer. Its MCP
// tool configuration is exactly the registered, frozen grant, even when that
// grant is narrower than the Role's default tool set, and its instructions and
// step budget are delivered verbatim rather than recomposed or recomputed.
func TestTurnAdapterDeliversCheckedInputsAndRegisteredGrantVerbatim(t *testing.T) {
	grant := []string{"get_work_item", "submit_review"}
	budget, err := stepbudget.Parse("3")
	if err != nil {
		t.Fatal(err)
	}
	inputs := turnlaunch.Inputs{
		StepBudget:   &budget,
		Selection:    agent.ModelSelection{Model: "openai/o4-mini", Thinking: "off"},
		Instructions: "CHECKED_CURRENT_DEPLOYMENT_GUIDANCE",
		MCPTools:     grant,
	}
	client, runtime := net.Pipe()
	t.Cleanup(func() { _ = runtime.Close() })
	delivered := make(chan []byte, 1)
	go func() {
		scanner := bufio.NewScanner(runtime)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		if scanner.Scan() {
			delivered <- append([]byte(nil), scanner.Bytes()...)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	connect, err := (pi.TurnAdapter{StartupTimeout: time.Second}).Configure(ctx, checkedInputsPreparation(t, client, inputs))
	if err != nil {
		t.Fatalf("Configure() error = %v", err)
	}
	connection, err := connect(ctx, agent.SessionIdentity{AgentSessionID: checkedInputsSession, RuntimeSessionID: checkedInputsSession})
	if err != nil {
		t.Fatalf("connect() error = %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	var frame []byte
	select {
	case frame = <-delivered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var bootstrap struct {
		StepBudget   *stepbudget.Limit      `json:"stepBudget"`
		Selection    agent.ModelSelection   `json:"selection"`
		Instructions string                 `json:"instructions"`
		MCPTools     []string               `json:"mcpTools"`
		Session      *agent.SessionIdentity `json:"session"`
	}
	if err := json.Unmarshal(frame, &bootstrap); err != nil {
		t.Fatalf("bootstrap frame: %v", err)
	}
	if !slices.Equal(bootstrap.MCPTools, grant) {
		t.Fatalf("Pi MCP tools = %v, want exactly the registered grant %v", bootstrap.MCPTools, grant)
	}
	if bootstrap.Instructions != inputs.Instructions {
		t.Fatalf("Pi instructions = %q, want the checked instructions verbatim", bootstrap.Instructions)
	}
	if bootstrap.StepBudget == nil || bootstrap.StepBudget.String() != "3" {
		t.Fatalf("Pi step budget = %v, want the prepared budget 3", bootstrap.StepBudget)
	}
	if bootstrap.Selection != inputs.Selection {
		t.Fatalf("Pi model selection = %#v, want %#v", bootstrap.Selection, inputs.Selection)
	}
	if bootstrap.Session == nil || bootstrap.Session.AgentSessionID != checkedInputsSession || bootstrap.Session.RuntimeSessionID != checkedInputsSession {
		t.Fatalf("Pi Session identity = %#v", bootstrap.Session)
	}
}

// An omitted or empty grant never expands to a default tool set: Pi refuses
// to configure an agent connection without explicit MCP authority.
func TestTurnAdapterRejectsEmptyGrant(t *testing.T) {
	for _, grant := range [][]string{nil, {}} {
		client, runtime := net.Pipe()
		t.Cleanup(func() { _ = client.Close(); _ = runtime.Close() })
		go func() { _, _ = io.Copy(io.Discard, runtime) }()
		inputs := turnlaunch.Inputs{
			Selection:    agent.ModelSelection{Model: "openai/o4-mini", Thinking: "off"},
			Instructions: "CHECKED_CURRENT_DEPLOYMENT_GUIDANCE",
			MCPTools:     grant,
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		connect, err := (pi.TurnAdapter{StartupTimeout: time.Second}).Configure(ctx, checkedInputsPreparation(t, client, inputs))
		if err == nil {
			var connection agent.Connection
			connection, err = connect(ctx, agent.SessionIdentity{AgentSessionID: checkedInputsSession, RuntimeSessionID: checkedInputsSession})
			if connection != nil {
				_ = connection.Close()
			}
		}
		cancel()
		if !errors.Is(err, pi.ErrConfiguration) {
			t.Fatalf("empty grant %#v: error = %v, want ErrConfiguration", grant, err)
		}
	}
}
