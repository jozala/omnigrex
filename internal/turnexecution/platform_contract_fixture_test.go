package turnexecution_test

// Fixture of the phase-one platform contract tests (plan sections 6, 7, 8,
// WP5 exit, and 11.2). See platform_contract_test.go for the assumed API.
//
// Only the Runtime Process and its resources below the real Launcher, the
// agent behind the agent connection, and the external business effect behind
// the trivial capability are controlled test implementations. The test
// coordinator is a small non-legacy coordinator: it submits neutral Turn
// requests, supplies the trusted application hooks of each claimed Turn, and
// consumes results through the neutral result delivery. It never constructs a
// Workflow Definition, a raw application Profile, a Role, or a GitHub
// identity.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
	"github.com/jozala/omnigrex/internal/workspace"
)

const (
	contractIncrement = "counter_increment"
	contractRead      = "counter_read"

	contractRoute        turnexecution.ResultRoute = "TEST_COORDINATOR"
	contractOtherRoute   turnexecution.ResultRoute = "OTHER_TEST_COORDINATOR"
	contractUnknownRoute turnexecution.ResultRoute = "UNREGISTERED_COORDINATOR"

	contractImage              = "registry.example/test-runtime@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	contractRevision           = "3333333333333333333333333333333333333333"
	contractRepositorySecret   = "contract-repository-secret"
	contractFreshSecret        = "contract-fresh-repository-secret"
	contractProviderCredential = `{"test":{"apiKey":"contract-provider-secret"}}`
)

// contractCounter is the external business effect behind the trivial test
// capability.
type contractCounter struct {
	mutex      sync.Mutex
	value      int64
	executions []string
	reads      int
	entered    chan string
	cancelled  chan string
	blocked    map[string]chan struct{}
}

func newContractCounter() *contractCounter {
	return &contractCounter{entered: make(chan string, 64), cancelled: make(chan string, 64), blocked: map[string]chan struct{}{}}
}

// block makes the mutation with operationID wait, ignoring cancellation, until
// the returned channel is closed.
func (counter *contractCounter) block(operationID string) chan struct{} {
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	release := make(chan struct{})
	counter.blocked[operationID] = release
	return release
}

func (counter *contractCounter) executed() []string {
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	return slices.Clone(counter.executions)
}

func (counter *contractCounter) current() (int64, int) {
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	return counter.value, counter.reads
}

func (counter *contractCounter) awaitEntered(t *testing.T, operationID string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case entered := <-counter.entered:
			if entered == operationID {
				return
			}
		case <-timeout:
			t.Fatalf("mutation %s never started; executed %v", operationID, counter.executed())
		}
	}
}

// awaitCancelled waits until the blocked mutation with operationID was cancelled.
func (counter *contractCounter) awaitCancelled(t *testing.T, operationID string) {
	t.Helper()
	select {
	case cancelled := <-counter.cancelled:
		if cancelled != operationID {
			t.Fatalf("mutation %s was cancelled, want %s", cancelled, operationID)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("mutation %s was never cancelled", operationID)
	}
}

type contractIncrementCapability struct{ counter *contractCounter }

func (contractIncrementCapability) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: contractIncrement, Description: "Increment the test counter.", Class: mcp.MutationTool,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"operation_id", "amount"},
			"properties": map[string]any{
				"operation_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"amount":       map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
			},
		},
	}
}

func (contractIncrementCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "counter", ExternalResourceID: "counter-1"}, nil
}

func (capability contractIncrementCapability) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	var arguments struct {
		OperationID string `json:"operation_id"`
		Amount      int64  `json:"amount"`
	}
	if err := json.Unmarshal(invocation.Arguments, &arguments); err != nil {
		return nil, err
	}
	counter := capability.counter
	counter.mutex.Lock()
	counter.executions = append(counter.executions, arguments.OperationID)
	release := counter.blocked[arguments.OperationID]
	counter.mutex.Unlock()
	counter.entered <- arguments.OperationID
	if release != nil {
		stop := context.AfterFunc(ctx, func() { counter.cancelled <- arguments.OperationID })
		<-release // Deliberately non-cooperative: drain must wait for it.
		stop()
	}
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	counter.value += arguments.Amount
	return json.Marshal(map[string]int64{"value": counter.value})
}

type contractReadCapability struct{ counter *contractCounter }

func (contractReadCapability) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: contractRead, Description: "Read the test counter.", Class: mcp.ReadTool,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}},
	}
}

func (capability contractReadCapability) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	capability.counter.mutex.Lock()
	defer capability.counter.mutex.Unlock()
	capability.counter.reads++
	return json.Marshal(map[string]int64{"value": capability.counter.value})
}

// contractAction is one step the controlled agent performs while prompted.
// The test coordinator carries the actions in its opaque request intent and
// renders them into the prompt; the agent learns them only from the prompt.
type contractAction struct {
	Tool        string           `json:"tool,omitempty"`
	OperationID string           `json:"operation_id,omitempty"`
	Amount      int              `json:"amount,omitempty"`
	Wait        bool             `json:"wait,omitempty"`
	Parallel    []contractAction `json:"parallel,omitempty"`
}

// contractIntent is the test coordinator's own logical intent. The platform
// stores it as opaque canonical JSON.
type contractIntent struct {
	Task               string           `json:"task"`
	Actions            []contractAction `json:"actions,omitempty"`
	BlockMaterializing bool             `json:"block_materializing,omitempty"`
}

func contractIntentJSON(t *testing.T, intent contractIntent) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// contractPrompt is the rendered prompt the controlled agent receives.
type contractPrompt struct {
	RequestID string          `json:"request_id"`
	Refresh   int             `json:"refresh"`
	Intent    json.RawMessage `json:"intent"`
}

// contractToolResult is the agent's observation of one tool call.
type contractToolResult struct {
	Tool, OperationID string
	Text              string
	IsError           bool
	RPCError          bool
}

// contractPromptRecord is one prompt the agent received.
type contractPromptRecord struct {
	Key     execution.Key
	Text    string
	Results []contractToolResult
}

// contractLaunchRecord is one agent configuration the platform requested.
type contractLaunchRecord struct {
	Key    execution.Key
	Inputs turnlaunch.Inputs
	MCP    agent.MCPEndpoint
}

// contractRuntime is the controlled Runtime Process and resource
// implementation below the real Launcher: Runtime Profile resolution, the
// execution engine and its processes, the workspace and terminal captures,
// retained state, and the agent adapter.
type contractRuntime struct {
	t       *testing.T
	profile runtimeprofile.Profile
	gateway *mcp.Gateway

	mutex      sync.Mutex
	operations []string
	launches   []contractLaunchRecord
	identities []agent.SessionIdentity
	prompts    []contractPromptRecord
	processes  []*contractProcess
	captures   map[execution.Key]execution.CaptureRef
	waiting    chan execution.Key
}

func newContractRuntime(t *testing.T, gateway *mcp.Gateway) *contractRuntime {
	t.Helper()
	profile, err := runtimeprofile.NewPiV2(contractImage, runtimeprofile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatalf("NewPiV2() error = %v", err)
	}
	return &contractRuntime{
		t: t, profile: profile, gateway: gateway,
		captures: map[execution.Key]execution.CaptureRef{}, waiting: make(chan execution.Key, 16),
	}
}

func (runtime *contractRuntime) binding() runtimeprofile.Binding {
	contract := runtime.profile.Contract()
	return runtimeprofile.Binding{Name: contract.Name, Version: contract.Version, ContentSHA256: runtime.profile.ContentSHA256(), Image: contract.Image}
}

func (runtime *contractRuntime) adapterReference() string {
	contract := runtime.profile.Contract()
	return contract.Name + "/" + contract.Version
}

func (runtime *contractRuntime) record(operation string, key execution.Key) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	runtime.operations = append(runtime.operations, operation+" "+key.AgentTurnID)
}

// operationsOf returns the recorded operations of one Turn, in order.
func (runtime *contractRuntime) operationsOf(turnID string) []string {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	var operations []string
	for _, operation := range runtime.operations {
		if name, turn, _ := strings.Cut(operation, " "); turn == turnID {
			operations = append(operations, name)
		}
	}
	return operations
}

func (runtime *contractRuntime) promptRecords() []contractPromptRecord {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	return slices.Clone(runtime.prompts)
}

func (runtime *contractRuntime) promptsOf(turnID string) []contractPromptRecord {
	var prompts []contractPromptRecord
	for _, prompt := range runtime.promptRecords() {
		if prompt.Key.AgentTurnID == turnID {
			prompts = append(prompts, prompt)
		}
	}
	return prompts
}

func (runtime *contractRuntime) launchRecords() []contractLaunchRecord {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	return slices.Clone(runtime.launches)
}

func (runtime *contractRuntime) sessionIdentities() []agent.SessionIdentity {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	return slices.Clone(runtime.identities)
}

// awaitWaiting blocks until the agent of turnID is waiting for cancellation.
func (runtime *contractRuntime) awaitWaiting(t *testing.T, turnID string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case key := <-runtime.waiting:
			if key.AgentTurnID == turnID {
				return
			}
		case <-timeout:
			t.Fatalf("agent of Turn %s never waited", turnID)
		}
	}
}

// allProcessesRemoved reports whether every created Runtime Process was
// stopped before it was removed.
func (runtime *contractRuntime) allProcessesRemoved() bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	for _, process := range runtime.processes {
		if !process.stopped || !process.removed {
			return false
		}
	}
	return len(runtime.processes) != 0
}

func (runtime *contractRuntime) ResolveBinding(binding runtimeprofile.Binding) (runtimeprofile.Profile, error) {
	if binding != runtime.binding() {
		return runtimeprofile.Profile{}, fmt.Errorf("unknown Runtime Profile binding %#v", binding)
	}
	return runtime.profile, nil
}

func (runtime *contractRuntime) CheckRequirements([]execution.Requirement) error { return nil }

func (runtime *contractRuntime) New(spec execution.Request, ledger execution.Ledger) (execution.Engine, error) {
	runtime.record("engine", spec.Key)
	return &contractEngine{runtime: runtime, ledger: ledger}, nil
}

func (runtime *contractRuntime) WithParticipantStorageWriter(ctx context.Context, _ string, operation func(context.Context) error) error {
	return operation(ctx)
}

func (runtime *contractRuntime) Prepare(ctx context.Context, preparation workspace.Preparation) (execution.WorkspaceRef, error) {
	if err := preparation.Checkout.Fence(ctx, func(context.Context) error { return nil }); err != nil {
		return execution.WorkspaceRef{}, err
	}
	if preparation.Checkout.Credential != contractRepositorySecret {
		return execution.WorkspaceRef{}, errors.New("workspace checkout did not receive the prerequisite credential")
	}
	runtime.record("workspace", preparation.Key)
	return execution.WorkspaceRef{Key: preparation.Key, Seed: strings.ToLower(preparation.Checkout.Revision)}, nil
}

func (runtime *contractRuntime) Capture(_ context.Context, request execution.CaptureRequest) (execution.CaptureRef, error) {
	runtime.record("capture", request.Workspace.Key)
	ref := execution.CaptureRef{Request: request, SHA256: strings.Repeat("c", 64)}
	runtime.mutex.Lock()
	runtime.captures[request.Workspace.Key] = ref
	runtime.mutex.Unlock()
	return ref, nil
}

func (runtime *contractRuntime) TerminalCapture(_ context.Context, key execution.Key) (execution.CaptureRef, error) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	ref, found := runtime.captures[key]
	if !found {
		return execution.CaptureRef{}, errors.New("no terminal capture")
	}
	return ref, nil
}

func (runtime *contractRuntime) PrepareTurnPaths(context.Context, string, string, turnconfig.Configuration, workspace.WorkspaceFence) (map[string]string, error) {
	return map[string]string{}, nil
}

func (runtime *contractRuntime) CleanupTurnPaths(context.Context, string, string, workspace.WorkspaceFence) error {
	return nil
}

func (runtime *contractRuntime) Discard(context.Context, execution.WorkspaceRef, workspace.WorkspaceFence) error {
	return nil
}

func (runtime *contractRuntime) Ensure(context.Context, execution.StateRef) error  { return nil }
func (runtime *contractRuntime) Inspect(context.Context, execution.StateRef) error { return nil }
func (runtime *contractRuntime) Collect(context.Context, execution.StateRef) error { return nil }

func (runtime *contractRuntime) BuildProcess(profile runtimeprofile.Profile, key execution.Key, _ string, memoryBytes int64, _ map[string]string) (execution.Request, error) {
	return execution.Request{Key: key, Image: profile.Contract().Image, MemoryBytes: memoryBytes, PIDsLimit: 64}, nil
}

func (runtime *contractRuntime) Configure(_ context.Context, preparation turnlaunch.Preparation) (agent.Connect, error) {
	runtime.record("configure", preparation.Key)
	runtime.mutex.Lock()
	runtime.launches = append(runtime.launches, contractLaunchRecord{Key: preparation.Key, Inputs: preparation.Inputs, MCP: preparation.MCP})
	runtime.mutex.Unlock()
	return func(_ context.Context, identity agent.SessionIdentity) (agent.Connection, error) {
		runtime.record("connect", preparation.Key)
		runtime.mutex.Lock()
		runtime.identities = append(runtime.identities, identity)
		runtime.mutex.Unlock()
		return &contractConnection{runtime: runtime, key: preparation.Key, endpoint: preparation.MCP, identity: identity}, nil
	}, nil
}

// ObserveKeyExit, EnsureKeyStopped, and EnsureKeyAbsent are the exact-key
// runtime cleaner of the real StopWorker during expired-execution recovery.
func (runtime *contractRuntime) ObserveKeyExit(_ context.Context, key execution.Key) (execution.ExitObservation, error) {
	runtime.record("recovery-observe", key)
	return execution.ExitObservation{Resource: execution.Ref("process-" + key.AgentTurnID), Exited: true}, nil
}

func (runtime *contractRuntime) EnsureKeyStopped(_ context.Context, key execution.Key) error {
	runtime.record("recovery-stop", key)
	return nil
}

func (runtime *contractRuntime) EnsureKeyAbsent(_ context.Context, key execution.Key) error {
	runtime.record("recovery-absent", key)
	return nil
}

type contractEngine struct {
	runtime *contractRuntime
	ledger  execution.Ledger
}

func (engine *contractEngine) Create(ctx context.Context, spec execution.Request, _ io.Writer) (execution.Process, error) {
	if _, _, err := engine.ledger.ReserveExecution(ctx, spec.Key, strings.Repeat("d", 64)); err != nil {
		return nil, err
	}
	if err := engine.ledger.BeginExecutionPhase(ctx, spec.Key, execution.Main); err != nil {
		return nil, err
	}
	resource := "process-" + spec.Key.AgentTurnID
	if err := engine.ledger.BindExecution(ctx, spec.Key, resource); err != nil {
		return nil, err
	}
	engine.runtime.record("create", spec.Key)
	process := &contractProcess{runtime: engine.runtime, key: spec.Key, resource: resource}
	engine.runtime.mutex.Lock()
	engine.runtime.processes = append(engine.runtime.processes, process)
	engine.runtime.mutex.Unlock()
	return process, nil
}

func (engine *contractEngine) EnsureAbsent(context.Context) error { return nil }
func (engine *contractEngine) Close() error                       { return nil }

type contractProcess struct {
	runtime  *contractRuntime
	key      execution.Key
	resource string
	stopped  bool
	removed  bool
}

func (process *contractProcess) Start(context.Context) error {
	process.runtime.record("start", process.key)
	return nil
}

func (process *contractProcess) Transport() io.ReadWriteCloser { return contractTransport{} }

func (process *contractProcess) ObserveExit(context.Context) (execution.ExitObservation, error) {
	return execution.ExitObservation{}, nil
}

func (process *contractProcess) Stop(context.Context, time.Duration) error {
	process.runtime.record("stop", process.key)
	process.runtime.mutex.Lock()
	defer process.runtime.mutex.Unlock()
	process.stopped = true
	return nil
}

func (process *contractProcess) Remove(context.Context) error {
	process.runtime.record("remove", process.key)
	process.runtime.mutex.Lock()
	defer process.runtime.mutex.Unlock()
	if !process.stopped {
		return errors.New("remove before stop")
	}
	process.removed = true
	return nil
}

type contractTransport struct{}

func (contractTransport) Read([]byte) (int, error)    { return 0, io.EOF }
func (contractTransport) Write(p []byte) (int, error) { return len(p), nil }
func (contractTransport) Close() error                { return nil }

// contractConnection is the controlled agent. When prompted it performs the
// actions rendered into its prompt through the real generic gateway, using
// only the MCP endpoint the platform configured.
type contractConnection struct {
	runtime  *contractRuntime
	key      execution.Key
	endpoint agent.MCPEndpoint
	identity agent.SessionIdentity

	mutex       sync.Mutex
	initialized bool
	nextID      int
}

func (connection *contractConnection) Prepare(context.Context) (agent.Ready, error) {
	return agent.Ready{RuntimeSessionID: connection.identity.RuntimeSessionID, Capabilities: json.RawMessage(`{"contract":true}`)}, nil
}

func (connection *contractConnection) PreparedSessionID() string {
	return connection.identity.RuntimeSessionID
}

func (connection *contractConnection) Replay(_ context.Context, cursor agent.HistoryCursor, _ agentevent.Sink) (agent.HistoryCursor, error) {
	return cursor, nil
}

func (connection *contractConnection) SetAgentEventContext(agentevent.Context) {}
func (connection *contractConnection) Cancel(context.Context) error            { return nil }
func (connection *contractConnection) Close() error                            { return nil }

func (connection *contractConnection) Prompt(ctx context.Context, text string, _ agentevent.Sink) (agent.Outcome, error) {
	connection.runtime.record("prompt", connection.key)
	index := connection.runtime.appendPrompt(contractPromptRecord{Key: connection.key, Text: text})
	var prompt contractPrompt
	var intent contractIntent
	if err := json.Unmarshal([]byte(text), &prompt); err != nil {
		return agent.Outcome{Status: agent.Unknown}, fmt.Errorf("%w: prompt is not the coordinator's rendering", agent.ErrProtocol)
	}
	if err := json.Unmarshal(prompt.Intent, &intent); err != nil {
		return agent.Outcome{Status: agent.Unknown}, fmt.Errorf("%w: prompt intent", agent.ErrProtocol)
	}
	if err := connection.initialize(ctx); err != nil {
		return agent.Outcome{Status: agent.Unknown}, err
	}
	for _, action := range intent.Actions {
		if err := connection.perform(ctx, index, action); err != nil {
			return agent.Outcome{Status: agent.Unknown}, err
		}
	}
	return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
}

func (runtime *contractRuntime) appendPrompt(record contractPromptRecord) int {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	runtime.prompts = append(runtime.prompts, record)
	return len(runtime.prompts) - 1
}

func (runtime *contractRuntime) appendResult(index int, result contractToolResult) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	runtime.prompts[index].Results = append(runtime.prompts[index].Results, result)
}

func (connection *contractConnection) perform(ctx context.Context, index int, action contractAction) error {
	switch {
	case action.Wait:
		connection.runtime.waiting <- connection.key
		<-ctx.Done()
		return ctx.Err()
	case len(action.Parallel) != 0:
		errs := make(chan error, len(action.Parallel))
		for _, parallel := range action.Parallel {
			go func() { errs <- connection.perform(ctx, index, parallel) }()
		}
		var joined error
		for range action.Parallel {
			joined = errors.Join(joined, <-errs)
		}
		return joined
	}
	arguments := map[string]any{}
	if action.Tool == contractIncrement {
		arguments = map[string]any{"operation_id": action.OperationID, "amount": action.Amount}
	}
	params, err := json.Marshal(map[string]any{"name": action.Tool, "arguments": arguments})
	if err != nil {
		return err
	}
	connection.mutex.Lock()
	connection.nextID++
	id := connection.nextID + 10
	connection.mutex.Unlock()
	body, err := connection.rpc(ctx, mcp.ProtocolVersion, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
	if err != nil {
		return err
	}
	var payload struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	result := contractToolResult{Tool: action.Tool, OperationID: action.OperationID}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		result.RPCError, result.Text = true, body
	} else if payload.Error != nil {
		result.RPCError, result.Text = true, payload.Error.Message
	} else if len(payload.Result.Content) == 1 {
		result.Text, result.IsError = payload.Result.Content[0].Text, payload.Result.IsError
	} else {
		result.RPCError, result.Text = true, body
	}
	connection.runtime.appendResult(index, result)
	return nil
}

func (connection *contractConnection) initialize(ctx context.Context) error {
	connection.mutex.Lock()
	initialized := connection.initialized
	connection.initialized = true
	connection.mutex.Unlock()
	if initialized {
		return nil
	}
	if _, err := connection.rpc(ctx, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"contract-agent","version":"1"}}}`); err != nil {
		return err
	}
	_, err := connection.rpc(ctx, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	return err
}

// rpc posts one JSON-RPC message to the real gateway with the configured
// endpoint headers. An admitted mutation keeps running in the gateway when
// the agent's request is cancelled.
func (connection *contractConnection) rpc(ctx context.Context, protocol, body string) (string, error) {
	return contractRPC(ctx, connection.runtime.gateway, connection.endpoint, protocol, body)
}

func contractRPC(ctx context.Context, gateway *mcp.Gateway, endpoint agent.MCPEndpoint, protocol, body string) (string, error) {
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body)).WithContext(ctx)
	for _, header := range endpoint.Headers {
		request.Header.Set(header.Name, header.Value)
	}
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	if protocol != "" {
		request.Header.Set("MCP-Protocol-Version", protocol)
	}
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		gateway.ServeHTTP(response, request)
	}()
	select {
	case <-done:
		// The gateway also ends a cancelled request, without an answer.
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if response.Code != http.StatusOK && response.Code != http.StatusAccepted {
			return "", fmt.Errorf("MCP response %d: %s", response.Code, response.Body.String())
		}
		return response.Body.String(), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// contractCoordinator is the small non-legacy coordinator. It owns request
// identities, the explicit capability grant, guidance, and prompt rendering,
// and consumes results through the neutral result delivery.
type contractCoordinator struct {
	t       *testing.T
	gateway *mcp.Gateway

	mutex            sync.Mutex
	generation       int
	materializations []contractMaterialization
	refreshes        []string
	consumed         []turnexecution.PublishedResult
	materializing    chan string
}

// contractMaterialization is one LaunchMaterializer call.
type contractMaterialization struct {
	TurnID     string
	Grant      []string
	Generation int
}

// advanceGuidance models a new deployment of the coordinator's own guidance.
func (coordinator *contractCoordinator) advanceGuidance() {
	coordinator.mutex.Lock()
	defer coordinator.mutex.Unlock()
	coordinator.generation++
}

func (coordinator *contractCoordinator) materializationRecords() []contractMaterialization {
	coordinator.mutex.Lock()
	defer coordinator.mutex.Unlock()
	return slices.Clone(coordinator.materializations)
}

func (coordinator *contractCoordinator) refreshRecords() []string {
	coordinator.mutex.Lock()
	defer coordinator.mutex.Unlock()
	return slices.Clone(coordinator.refreshes)
}

// Bind implements memory.Applications: it binds this coordinator's trusted
// application hooks to one claimed Turn execution.
func (coordinator *contractCoordinator) Bind(claimed memory.Execution) (turnexecution.TurnApplication, error) {
	var intent contractIntent
	if err := json.Unmarshal(claimed.Request.Intent, &intent); err != nil {
		return nil, fmt.Errorf("decode the coordinator's own intent: %w", err)
	}
	return &contractApplication{coordinator: coordinator, claimed: claimed, intent: intent}, nil
}

type contractApplication struct {
	coordinator *contractCoordinator
	claimed     memory.Execution
	intent      contractIntent
}

func (application *contractApplication) Describe(context.Context) (turnexecution.Description, error) {
	return turnexecution.Description{Role: "test-participant"}, nil
}

func (application *contractApplication) Prerequisites(_ context.Context, redact func(string)) (turnexecution.Repository, error) {
	redact(contractRepositorySecret)
	return turnexecution.Repository{
		URL: "memory://counter.git", Credential: contractRepositorySecret, DefaultBranch: "main",
		DefaultRevision: contractRevision, InitialBranch: "counter-work",
	}, nil
}

func (application *contractApplication) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	record, err := application.claimed.Session(ctx)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	return turnexecution.LaunchIntent{
		Key: application.claimed.Key, Runtime: application.claimed.Runtime, SessionRuntime: application.claimed.Runtime,
		Session: record, Hooks: &contractHooks{application: application},
	}, nil
}

func (application *contractApplication) CurrentSession(ctx context.Context) (session.Record, error) {
	return application.claimed.Session(ctx)
}

func (application *contractApplication) Refresh(context.Context, turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	coordinator := application.coordinator
	coordinator.mutex.Lock()
	coordinator.refreshes = append(coordinator.refreshes, application.claimed.Key.AgentTurnID)
	refresh := len(coordinator.refreshes)
	coordinator.mutex.Unlock()
	return contractRenderer{prompt: contractPrompt{RequestID: application.claimed.Request.ID, Refresh: refresh, Intent: application.claimed.Request.Intent}}, nil
}

type contractRenderer struct{ prompt contractPrompt }

func (renderer contractRenderer) Render() (string, error) {
	encoded, err := json.Marshal(renderer.prompt)
	return string(encoded), err
}

type contractHooks struct{ application *contractApplication }

func (hooks *contractHooks) Checkout(repository turnexecution.Repository) (string, error) {
	return repository.DefaultRevision, nil
}

// RegisterCapabilities compiles the explicit grant from the request's own
// capability list and registers it with the real gateway under the
// execution's registration-bound ledger. No Role or Profile is consulted.
func (hooks *contractHooks) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	claimed := hooks.application.claimed
	grant := slices.Clone(claimed.Request.Capabilities)
	registration, err := hooks.application.coordinator.gateway.Register(mcp.TokenScope{Ledger: claimed.Ledger, AllowedTools: grant, ExpiresAt: expiresAt})
	return turnexecution.CapabilityRegistration{Registration: registration, Grant: grant}, err
}

func (hooks *contractHooks) RepositoryCredential(context.Context) (string, error) {
	return contractFreshSecret, nil
}

func (hooks *contractHooks) Materialize(ctx context.Context, materialization turnexecution.LaunchMaterialization) (turnlaunch.Inputs, error) {
	coordinator := hooks.application.coordinator
	turnID := hooks.application.claimed.Key.AgentTurnID
	if hooks.application.intent.BlockMaterializing {
		coordinator.materializing <- turnID
		<-ctx.Done()
		return turnlaunch.Inputs{}, ctx.Err()
	}
	coordinator.mutex.Lock()
	generation := coordinator.generation
	coordinator.materializations = append(coordinator.materializations, contractMaterialization{
		TurnID: turnID, Grant: slices.Clone(materialization.Grant), Generation: generation,
	})
	coordinator.mutex.Unlock()
	return turnlaunch.Inputs{
		Selection: agent.ModelSelection{Model: "test/model"}, Tools: []string{"read"},
		Instructions: fmt.Sprintf("coordinator guidance generation %d", generation),
		MCPTools:     slices.Clone(materialization.Grant),
	}, nil
}

// contractPlatform composes the real execution platform, Session
// coordination, and generic gateway over the memory bindings.
type contractPlatform struct {
	t           *testing.T
	counter     *contractCounter
	gateway     *mcp.Gateway
	runtime     *contractRuntime
	coordinator *contractCoordinator
	platform    *memory.Platform
	launcher    *turnexecution.Launcher
	sessions    map[string]string
	passed      *atomic.Int64
}

// passTime makes elapsed pass for the leases of the platform, so that no test
// waits for one to expire.
func (fixture *contractPlatform) passTime(elapsed time.Duration) {
	fixture.passed.Add(int64(elapsed))
}

type contractOptions struct {
	ConcurrencyLimit  int
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
	// Turns optionally wraps the memory execution claim for failure injection.
	Turns func(turnexecution.TurnSource) turnexecution.TurnSource
}

func newContractPlatform(t *testing.T) *contractPlatform {
	t.Helper()
	counter := newContractCounter()
	gateway, err := mcp.New(mcp.Config{
		EndpointURL:  "https://gateway.internal/mcp",
		Capabilities: []mcp.Capability{contractIncrementCapability{counter: counter}, contractReadCapability{counter: counter}},
	})
	if err != nil {
		t.Fatalf("mcp.New() error = %v", err)
	}
	runtime := newContractRuntime(t, gateway)
	coordinator := &contractCoordinator{t: t, gateway: gateway, generation: 1, materializing: make(chan string, 4)}
	passed := &atomic.Int64{}
	platform, err := memory.New(memory.Config{
		Routes: []turnexecution.ResultRoute{contractRoute, contractOtherRoute}, Applications: coordinator,
		Now: func() time.Time { return time.Now().Add(time.Duration(passed.Load())) },
	})
	if err != nil {
		t.Fatalf("memory.New() error = %v", err)
	}
	launcher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: runtime, Workspace: runtime, Gateway: gateway, Execution: runtime, States: runtime,
		MemoryBytes: 1 << 30, AgentAdapters: map[string]turnexecution.TurnAdapter{runtime.adapterReference(): runtime},
	})
	if err != nil {
		t.Fatalf("NewLauncher() error = %v", err)
	}
	return &contractPlatform{
		t: t, counter: counter, gateway: gateway, runtime: runtime, coordinator: coordinator,
		platform: platform, launcher: launcher, sessions: map[string]string{}, passed: passed,
	}
}

// session provisions an Agent Session owner record outside the port
// contract and returns its ID.
func (fixture *contractPlatform) session(name string) string {
	fixture.t.Helper()
	if id, found := fixture.sessions[name]; found {
		return id
	}
	number := len(fixture.sessions) + 1
	participantID := fmt.Sprintf("50000000-0000-4000-8000-%012d", number)
	sessionID := fmt.Sprintf("60000000-0000-4000-8000-%012d", number)
	if err := fixture.platform.ProvisionSession(memory.Session{ParticipantID: participantID, SessionID: sessionID, Runtime: fixture.runtime.binding()}); err != nil {
		fixture.t.Fatalf("ProvisionSession(%s) error = %v", name, err)
	}
	fixture.sessions[name] = sessionID
	return sessionID
}

func (fixture *contractPlatform) request(id, sessionName string, intent contractIntent, capabilities ...string) turnexecution.TurnRequest {
	fixture.t.Helper()
	return turnexecution.TurnRequest{
		ID: id, SessionID: fixture.session(sessionName), Intent: contractIntentJSON(fixture.t, intent),
		Capabilities: capabilities, Route: contractRoute,
	}
}

func (fixture *contractPlatform) submit(request turnexecution.TurnRequest) turnexecution.TurnAcceptance {
	fixture.t.Helper()
	acceptance, err := fixture.platform.Submit(context.Background(), request)
	if err != nil {
		fixture.t.Fatalf("Submit(%s) error = %v", request.ID, err)
	}
	if acceptance.RequestID != request.ID || acceptance.AgentTurnID == "" {
		fixture.t.Fatalf("Submit(%s) = %#v, want the request's admitted Turn", request.ID, acceptance)
	}
	return acceptance
}

func (fixture *contractPlatform) worker(options contractOptions) *turnexecution.ExecutionWorker {
	fixture.t.Helper()
	if options.ConcurrencyLimit == 0 {
		options.ConcurrencyLimit = 4
	}
	if options.LeaseDuration == 0 {
		options.LeaseDuration = 10 * time.Second
	}
	if options.HeartbeatInterval == 0 {
		options.HeartbeatInterval = time.Second
	}
	var turns turnexecution.TurnSource = fixture.platform
	if options.Turns != nil {
		turns = options.Turns(turns)
	}
	worker, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: turns, Launcher: fixture.launcher, Workspace: fixture.runtime,
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: "contract-worker", LeaseDuration: options.LeaseDuration, HeartbeatInterval: options.HeartbeatInterval,
		IdlePollInterval: 10 * time.Millisecond, TurnTimeout: 20 * time.Second, CleanupTimeout: 2 * time.Second,
		ConcurrencyLimit: options.ConcurrencyLimit, ProviderCredentialJSON: json.RawMessage(contractProviderCredential),
	})
	if err != nil {
		fixture.t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	return worker
}

// stopWorker is the real stale-runtime recovery worker over the memory
// platform's stop jobs and the controlled runtime.
func (fixture *contractPlatform) stopWorker() *turnexecution.StopWorker {
	fixture.t.Helper()
	worker, err := turnexecution.NewStopWorker(fixture.platform, fixture.runtime, fixture.runtime, turnexecution.StopWorkerConfig{
		ClaimOwner: "contract-stop-worker", LeaseDuration: 5 * time.Second, HeartbeatInterval: 500 * time.Millisecond,
		IdlePollInterval: 10 * time.Millisecond, CleanupRetryInterval: 10 * time.Millisecond,
	})
	if err != nil {
		fixture.t.Fatalf("NewStopWorker() error = %v", err)
	}
	return worker
}

// cancel requests cancellation of requestID and requires that a repeated
// request returns the same acceptance.
func (fixture *contractPlatform) cancel(requestID, turnID string) {
	fixture.t.Helper()
	cancellation, err := fixture.platform.Cancel(context.Background(), requestID)
	if err != nil || cancellation.RequestID != requestID || cancellation.AgentTurnID != turnID {
		fixture.t.Fatalf("Cancel(%s) = (%#v, %v), want the accepted cancellation of Turn %s", requestID, cancellation, err, turnID)
	}
	if again, err := fixture.platform.Cancel(context.Background(), requestID); err != nil || again != cancellation {
		fixture.t.Fatalf("repeated Cancel(%s) = (%#v, %v), want the same acceptance %#v", requestID, again, err, cancellation)
	}
}

// process runs one ProcessNext call and requires that it executed a Turn.
func (fixture *contractPlatform) process(worker *turnexecution.ExecutionWorker) {
	fixture.t.Helper()
	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		fixture.t.Fatalf("ProcessNext() = (%t, %v), want one executed Turn", processed, err)
	}
}

// idle requires that no Turn execution is claimable.
func (fixture *contractPlatform) idle(worker *turnexecution.ExecutionWorker, reason string) {
	fixture.t.Helper()
	processed, err := worker.ProcessNext(context.Background())
	if err != nil || processed {
		fixture.t.Fatalf("ProcessNext() = (%t, %v), want no claimable Turn: %s", processed, err, reason)
	}
}

// background runs one ProcessNext call concurrently.
func (fixture *contractPlatform) background(ctx context.Context, worker *turnexecution.ExecutionWorker) <-chan error {
	done := make(chan error, 1)
	go func() {
		processed, err := worker.ProcessNext(ctx)
		if err == nil && !processed {
			err = errors.New("no Turn was claimed")
		}
		done <- err
	}()
	return done
}

func awaitProcessed(t *testing.T, done <-chan error, allowErr bool) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil && (!allowErr || strings.Contains(err.Error(), "no Turn was claimed")) {
			t.Fatalf("background ProcessNext() error = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("background ProcessNext() did not return")
	}
}

// claimResult claims the next result-ready delivery of the coordinator's route.
func (fixture *contractPlatform) claimResult(owner string, lease time.Duration) (turnexecution.ResultDelivery, bool) {
	fixture.t.Helper()
	delivery, claimed, err := fixture.platform.ClaimResult(context.Background(), contractRoute, owner, lease)
	if err != nil {
		fixture.t.Fatalf("ClaimResult(%s) error = %v", owner, err)
	}
	return delivery, claimed
}

// consume claims the next result-ready delivery, records it as the
// coordinator's business interpretation, and acknowledges its consumption.
func (fixture *contractPlatform) consume() turnexecution.PublishedResult {
	fixture.t.Helper()
	delivery, claimed := fixture.claimResult("contract-consumer", time.Minute)
	if !claimed {
		fixture.t.Fatal("ClaimResult() found no result-ready delivery, want one published result")
	}
	result := delivery.Result()
	if err := delivery.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "consumed-" + result.RequestID}); err != nil {
		fixture.t.Fatalf("Acknowledge(%s) error = %v", result.RequestID, err)
	}
	fixture.coordinator.mutex.Lock()
	fixture.coordinator.consumed = append(fixture.coordinator.consumed, result)
	fixture.coordinator.mutex.Unlock()
	return result
}

// noResult requires that no result-ready delivery is claimable.
func (fixture *contractPlatform) noResult(reason string) {
	fixture.t.Helper()
	if delivery, claimed := fixture.claimResult("contract-probe", time.Minute); claimed {
		fixture.t.Fatalf("ClaimResult() = %#v, want no result-ready delivery: %s", delivery.Result(), reason)
	}
}

// awaitResult polls until a result-ready delivery is claimable.
func (fixture *contractPlatform) awaitResult(owner string) turnexecution.ResultDelivery {
	fixture.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if delivery, claimed := fixture.claimResult(owner, time.Minute); claimed {
			return delivery
		}
		time.Sleep(10 * time.Millisecond)
	}
	fixture.t.Fatal("no result-ready delivery became claimable")
	return nil
}

func toolResults(prompt contractPromptRecord, tool, operationID string) []contractToolResult {
	var results []contractToolResult
	for _, result := range prompt.Results {
		if result.Tool == tool && result.OperationID == operationID {
			results = append(results, result)
		}
	}
	return results
}

func counterValueOf(t *testing.T, text string) int64 {
	t.Helper()
	var payload struct {
		Value *int64 `json:"value"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil || payload.Value == nil {
		t.Fatalf("counter result = %q, want {\"value\": n}", text)
	}
	return *payload.Value
}
