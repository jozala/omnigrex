package mcp_test

// Phase-one plan sections 8, 8.1, 8.3 and 11.2: the real generic gateway runs
// a trivial non-GitHub capability registered through the per-tool hook
// contract, against the memory ledger binding. The registrations carry no
// Workflow, Role, raw application Profile, or GitHub identity: the bound
// ledger is their only authority. Grant enforcement, reservation, replay,
// drain, and per-Session serialization are exercised, not mocked away.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

const (
	counterIncrement = "counter_increment"
	counterRead      = "counter_read"
)

// counterState is the external business effect behind the test capability.
type counterState struct {
	mutex      sync.Mutex
	value      int64
	executions []mcp.Invocation
	reads      int
	restored   []mcp.MutationReservation
	entered    chan string
	blocked    map[string]chan struct{}
}

func newCounterState() *counterState {
	return &counterState{entered: make(chan string, 16), blocked: map[string]chan struct{}{}}
}

// block makes the mutation with operationID wait, ignoring cancellation, until release is closed.
func (state *counterState) block(operationID string) chan struct{} {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	release := make(chan struct{})
	state.blocked[operationID] = release
	return release
}

func (state *counterState) executionCount() int {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return len(state.executions)
}

func (state *counterState) execution(index int) mcp.Invocation {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return state.executions[index]
}

func (state *counterState) readCount() int {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return state.reads
}

func (state *counterState) restorations() []mcp.MutationReservation {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return slices.Clone(state.restored)
}

// counterIncrementCapability is a mutating capability using the optional
// mutation-planning and replay-restoration hooks.
type counterIncrementCapability struct{ state *counterState }

func (counterIncrementCapability) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: counterIncrement, Description: "Increment the test counter.", Class: mcp.MutationTool,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"operation_id", "amount"},
			"properties": map[string]any{
				"operation_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"amount":       map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
			},
		},
	}
}

func (counterIncrementCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "counter", ExternalResourceID: "counter-1"}, nil
}

func (capability counterIncrementCapability) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	var arguments struct {
		OperationID string `json:"operation_id"`
		Amount      int64  `json:"amount"`
	}
	if err := json.Unmarshal(invocation.Arguments, &arguments); err != nil {
		return nil, err
	}
	state := capability.state
	state.mutex.Lock()
	state.executions = append(state.executions, invocation)
	release := state.blocked[arguments.OperationID]
	state.mutex.Unlock()
	state.entered <- arguments.OperationID
	if release != nil {
		<-release // Deliberately non-cooperative: drain must wait for it.
	}
	state.mutex.Lock()
	defer state.mutex.Unlock()
	state.value += arguments.Amount
	return json.Marshal(map[string]int64{"value": state.value})
}

func (capability counterIncrementCapability) RestoreMutationReplay(_ context.Context, _ mcp.Invocation, source mcp.MutationReservation) error {
	capability.state.mutex.Lock()
	defer capability.state.mutex.Unlock()
	capability.state.restored = append(capability.state.restored, source)
	return nil
}

type counterReadCapability struct{ state *counterState }

func (counterReadCapability) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: counterRead, Description: "Read the test counter.", Class: mcp.ReadTool,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}},
	}
}

func (capability counterReadCapability) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	capability.state.mutex.Lock()
	defer capability.state.mutex.Unlock()
	capability.state.reads++
	return json.Marshal(map[string]int64{"value": capability.state.value})
}

func newCounterGateway(t *testing.T, state *counterState, provider mcp.RuntimeCredentialProvider) *mcp.Gateway {
	t.Helper()
	gateway, err := mcp.New(mcp.Config{
		EndpointURL:  "https://gateway.internal/mcp",
		Capabilities: []mcp.Capability{counterIncrementCapability{state: state}, counterReadCapability{state: state}},
		ProviderAuth: provider,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return gateway
}

func counterAuthority(session, turn string) execution.TurnAuthority {
	return execution.TurnAuthority{
		Key: execution.Key{
			AssignmentID: "participant-" + session, AgentSessionID: session, AgentTurnID: turn, ExecutionEpoch: 1,
			RuntimeProfileName: "test-runtime", RuntimeProfileVersion: "v1",
		},
		ControlRevision: 1,
	}
}

func admitCounterTurn(t *testing.T, ledgers *memoryledger.Ledgers, session, turn, retryOf string) mcp.Ledger {
	t.Helper()
	ledger, err := ledgers.Admit(memoryledger.Turn{Authority: counterAuthority(session, turn), RetryOfTurnID: retryOf})
	if err != nil {
		t.Fatalf("Admit(%s) error = %v", turn, err)
	}
	return ledger
}

func registerCounter(t *testing.T, gateway *mcp.Gateway, ledger mcp.Ledger, tools ...string) mcp.Registration {
	t.Helper()
	registration, err := gateway.Register(mcp.TokenScope{Ledger: ledger, AllowedTools: tools, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatalf("Register(%v) error = %v", tools, err)
	}
	t.Cleanup(func() { gateway.Revoke(registration) })
	counterRPC(t, gateway, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"capability-test","version":"1"}}}`)
	counterRPC(t, gateway, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	return registration
}

func counterHTTP(gateway *mcp.Gateway, registration mcp.Registration, protocol, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Authorization", registration.Server.Headers[0].Value)
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	if protocol != "" {
		request.Header.Set("MCP-Protocol-Version", protocol)
	}
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, request)
	return response
}

func counterRPC(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration, protocol, body string) string {
	t.Helper()
	response := counterHTTP(gateway, registration, protocol, body)
	if response.Code != http.StatusOK && response.Code != http.StatusAccepted {
		t.Fatalf("MCP response = %d %s", response.Code, response.Body.String())
	}
	return response.Body.String()
}

func counterCallBody(tool string, arguments map[string]any) string {
	params, _ := json.Marshal(map[string]any{"name": tool, "arguments": arguments})
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":%s}`, params)
}

// callCounter returns the tool result text, or the tool error text when isError is set.
func callCounter(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration, tool string, arguments map[string]any) (string, bool) {
	t.Helper()
	body := counterRPC(t, gateway, registration, mcp.ProtocolVersion, counterCallBody(tool, arguments))
	var payload struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil || payload.Error != nil || len(payload.Result.Content) != 1 {
		t.Fatalf("tools/call %s response = %s", tool, body)
	}
	return payload.Result.Content[0].Text, payload.Result.IsError
}

// counterValue decodes a counter tool result; replayed results may be stored in any equivalent JSON form.
func counterValue(t *testing.T, result string) int64 {
	t.Helper()
	var payload struct {
		Value *int64 `json:"value"`
	}
	if err := json.Unmarshal([]byte(result), &payload); err != nil || payload.Value == nil {
		t.Fatalf("counter result = %q, want {\"value\": n}", result)
	}
	return *payload.Value
}

func counterToolNames(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration) []mcp.ToolDefinition {
	t.Helper()
	body := counterRPC(t, gateway, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	var payload struct {
		Result struct {
			Tools []mcp.ToolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode tools/list %s: %v", body, err)
	}
	return payload.Result.Tools
}

func TestGenericGatewayEnforcesTheExplicitGrantForRegisteredCapabilities(t *testing.T) {
	state := newCounterState()
	gateway := newCounterGateway(t, state, nil)
	ledgers := memoryledger.New()
	ledger := admitCounterTurn(t, ledgers, "session-1", "turn-1", "")

	registration := registerCounter(t, gateway, ledger, counterRead)
	tools := counterToolNames(t, gateway, registration)
	if len(tools) != 1 || tools[0].Name != counterRead || tools[0].Description != "Read the test counter." || tools[0].InputSchema["type"] != "object" {
		t.Fatalf("advertised tools = %#v, want exactly the granted capability definition", tools)
	}
	response := counterHTTP(gateway, registration, mcp.ProtocolVersion, counterCallBody(counterIncrement, map[string]any{"operation_id": "denied-1", "amount": 1}))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-32602`) || state.executionCount() != 0 {
		t.Fatalf("ungranted mutation = %d %s with %d executions, want JSON-RPC rejection before reservation", response.Code, response.Body.String(), state.executionCount())
	}
	if result, isError := callCounter(t, gateway, registration, counterRead, map[string]any{}); isError || counterValue(t, result) != 0 {
		t.Fatalf("granted read = %s (error %t)", result, isError)
	}
	reads := ledgers.Reads(ledger.Authority().Key)
	if len(reads) != 1 || reads[0].ToolName != counterRead || reads[0].LastError != "" || counterValue(t, string(reads[0].Result)) != 0 {
		t.Fatalf("durable read evidence = %#v, want the successful counter read", reads)
	}

	for _, grant := range [][]string{{counterRead, "unknown_tool"}, {counterRead, counterRead}, {counterRead, ""}} {
		if rejected, err := gateway.Register(mcp.TokenScope{Ledger: ledger, AllowedTools: grant, ExpiresAt: time.Now().Add(time.Hour)}); !errors.Is(err, mcp.ErrInvalidConfiguration) {
			gateway.Revoke(rejected)
			t.Fatalf("Register(%v) error = %v, want ErrInvalidConfiguration", grant, err)
		}
	}
	for _, grant := range [][]string{nil, {}} {
		empty, err := gateway.Register(mcp.TokenScope{Ledger: ledger, AllowedTools: grant, ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			if !errors.Is(err, mcp.ErrInvalidConfiguration) {
				t.Fatalf("Register(%#v) error = %v, want fail-closed ErrInvalidConfiguration", grant, err)
			}
			continue
		}
		t.Cleanup(func() { gateway.Revoke(empty) })
		counterRPC(t, gateway, empty, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"capability-test","version":"1"}}}`)
		counterRPC(t, gateway, empty, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
		if tools := counterToolNames(t, gateway, empty); len(tools) != 0 {
			t.Fatalf("empty grant %#v advertised %#v, want no tools", grant, tools)
		}
	}
	if rejected, err := gateway.Register(mcp.TokenScope{AllowedTools: []string{counterRead}, ExpiresAt: time.Now().Add(time.Hour)}); !errors.Is(err, mcp.ErrInvalidConfiguration) {
		gateway.Revoke(rejected)
		t.Fatalf("Register(without a bound ledger) error = %v, want ErrInvalidConfiguration", err)
	}
}

func TestGenericGatewayReservesAndReplaysATrivialCapabilityMutation(t *testing.T) {
	state := newCounterState()
	gateway := newCounterGateway(t, state, nil)
	ledgers := memoryledger.New()
	first := admitCounterTurn(t, ledgers, "session-1", "turn-1", "")
	registration := registerCounter(t, gateway, first, counterIncrement, counterRead)

	result, isError := callCounter(t, gateway, registration, counterIncrement, map[string]any{"operation_id": "increment-1", "amount": 2})
	if isError || counterValue(t, result) != 2 || state.executionCount() != 1 {
		t.Fatalf("first mutation = %s (error %t) with %d executions", result, isError, state.executionCount())
	}
	invocation := state.execution(0)
	if invocation.Name != counterIncrement || invocation.Class != mcp.MutationTool || invocation.Scope.AgentSessionID != "session-1" ||
		invocation.Scope.AgentTurnID != "turn-1" || invocation.Scope.ExecutionEpoch != 1 ||
		invocation.Mutation != (mcp.MutationMetadata{ExternalService: "counter", ExternalResourceID: "counter-1"}) {
		t.Fatalf("capability invocation = %#v, want the bound Turn scope and planned mutation metadata", invocation)
	}

	if replayed, isError := callCounter(t, gateway, registration, counterIncrement, map[string]any{"operation_id": "increment-1", "amount": 2}); isError || counterValue(t, replayed) != 2 || state.executionCount() != 1 {
		t.Fatalf("same-operation replay = %s (error %t) with %d executions, want the recorded result without a second effect", replayed, isError, state.executionCount())
	}
	if conflict, isError := callCounter(t, gateway, registration, counterIncrement, map[string]any{"operation_id": "increment-1", "amount": 3}); !isError || conflict != "mutation operation identity conflict" || state.executionCount() != 1 {
		t.Fatalf("conflicting operation = %s (error %t) with %d executions", conflict, isError, state.executionCount())
	}
	durable, err := first.ReserveMutation(context.Background(), mcp.MutationRequest{
		OperationID: "increment-1", ToolName: counterIncrement, Arguments: json.RawMessage(`{"amount":2,"operation_id":"increment-1"}`),
		Metadata: mcp.MutationMetadata{ExternalService: "counter", ExternalResourceID: "counter-1"},
	})
	if err != nil || durable.State != mcp.MutationSucceeded || counterValue(t, string(durable.Result)) != 2 ||
		durable.Provenance != (mcp.MutationProvenance{AgentTurnID: "turn-1", ExecutionEpoch: 1}) {
		t.Fatalf("durable reservation = %#v (%v), want SUCCEEDED by turn-1 with its result", durable, err)
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v", err)
	}

	// A retry successor in the same Session replays the ancestor's operation
	// through the restoration hook instead of repeating the effect.
	if err := ledgers.Revoke(first.Authority().Key); err != nil {
		t.Fatal(err)
	}
	successor := admitCounterTurn(t, ledgers, "session-1", "turn-2", "turn-1")
	retry := registerCounter(t, gateway, successor, counterIncrement)
	if replayed, isError := callCounter(t, gateway, retry, counterIncrement, map[string]any{"operation_id": "increment-1", "amount": 2}); isError || counterValue(t, replayed) != 2 || state.executionCount() != 1 {
		t.Fatalf("successor replay = %s (error %t) with %d executions", replayed, isError, state.executionCount())
	}
	if restored := state.restorations(); len(restored) != 1 || restored[0].Provenance != durable.Provenance || restored[0].ID != durable.ID {
		t.Fatalf("restoration hook sources = %#v, want the ancestor reservation once", restored)
	}
	if next, isError := callCounter(t, gateway, retry, counterIncrement, map[string]any{"operation_id": "increment-2", "amount": 1}); isError || counterValue(t, next) != 3 || state.executionCount() != 2 {
		t.Fatalf("successor new operation = %s (error %t) with %d executions", next, isError, state.executionCount())
	}
}

func TestGenericGatewaySerializesCapabilityMutationsPerSessionAndDrains(t *testing.T) {
	state := newCounterState()
	gateway := newCounterGateway(t, state, nil)
	ledgers := memoryledger.New()
	firstLedger := admitCounterTurn(t, ledgers, "session-a", "turn-a1", "")
	first := registerCounter(t, gateway, firstLedger, counterIncrement)
	second := registerCounter(t, gateway, admitCounterTurn(t, ledgers, "session-a", "turn-a2", ""), counterIncrement)
	other := registerCounter(t, gateway, admitCounterTurn(t, ledgers, "session-b", "turn-b1", ""), counterIncrement)

	releaseFirst, releaseSecond, releaseOther := state.block("first"), state.block("second"), state.block("other")
	done := make(chan string, 3)
	call := func(registration mcp.Registration, operationID string) {
		counterHTTP(gateway, registration, mcp.ProtocolVersion, counterCallBody(counterIncrement, map[string]any{"operation_id": operationID, "amount": 1}))
		done <- operationID
	}
	expectEntered := func(want string) {
		t.Helper()
		select {
		case got := <-state.entered:
			if got != want {
				t.Fatalf("capability entered %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("capability did not enter %q", want)
		}
	}
	expectNothingEntered := func(reason string) {
		t.Helper()
		select {
		case got := <-state.entered:
			t.Fatalf("capability entered %q while %s", got, reason)
		case <-time.After(100 * time.Millisecond):
		}
	}

	go call(first, "first")
	expectEntered("first")
	go call(second, "second")
	expectNothingEntered("another mutation in the same Session was executing")
	go call(other, "other")
	expectEntered("other") // A different Session is not serialized behind session-a.
	close(releaseOther)

	drained := make(chan error, 1)
	go func() { drained <- gateway.CloseAndDrain(context.Background(), first) }()
	select {
	case err := <-drained:
		t.Fatalf("CloseAndDrain() returned before the admitted mutation finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseFirst)
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("CloseAndDrain() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CloseAndDrain() did not return after the admitted mutation reached a durable state")
	}
	expectEntered("second")
	close(releaseSecond)
	for range 3 {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("mutation call did not finish")
		}
	}

	if response := counterHTTP(gateway, first, mcp.ProtocolVersion, counterCallBody(counterIncrement, map[string]any{"operation_id": "after-drain", "amount": 1})); response.Code != http.StatusUnauthorized {
		t.Fatalf("call after CloseAndDrain = %d %s, want 401", response.Code, response.Body.String())
	}
	// Drain cancelled the non-cooperative operation, so its outcome is durably ambiguous rather than lost.
	drainedMutation, err := firstLedger.ReserveMutation(context.Background(), mcp.MutationRequest{
		OperationID: "first", ToolName: counterIncrement, Arguments: json.RawMessage(`{"amount":1,"operation_id":"first"}`),
		Metadata: mcp.MutationMetadata{ExternalService: "counter", ExternalResourceID: "counter-1"},
	})
	if err != nil || drainedMutation.State != mcp.MutationUnknown {
		t.Fatalf("drained mutation = %#v (%v), want UNKNOWN", drainedMutation, err)
	}
	for _, registration := range []mcp.Registration{second, other} {
		if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
			t.Fatalf("CloseAndDrain() error = %v", err)
		}
	}
}

func TestGenericGatewayDrainLetsAnAdmittedMutationFinish(t *testing.T) {
	state := newCounterState()
	gateway := newCounterGateway(t, state, nil)
	ledgers := memoryledger.New()
	ledger := admitCounterTurn(t, ledgers, "session-1", "turn-1", "")
	registration := registerCounter(t, gateway, ledger, counterIncrement)
	release := state.block("admitted")
	done := make(chan struct{})
	go func() {
		defer close(done)
		counterHTTP(gateway, registration, mcp.ProtocolVersion, counterCallBody(counterIncrement, map[string]any{"operation_id": "admitted", "amount": 3}))
	}()
	select {
	case <-state.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("capability did not enter the admitted mutation")
	}

	drained := make(chan error, 1)
	go func() { drained <- gateway.Drain(context.Background(), registration) }()
	select {
	case err := <-drained:
		t.Fatalf("Drain() returned before the admitted mutation finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if response := counterHTTP(gateway, registration, mcp.ProtocolVersion, counterCallBody(counterIncrement, map[string]any{"operation_id": "after-drain", "amount": 1})); response.Code != http.StatusUnauthorized {
		t.Fatalf("call during Drain = %d %s, want 401", response.Code, response.Body.String())
	}
	close(release)
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("Drain() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Drain() did not return after the admitted mutation finished")
	}
	<-done
	// Drain did not cancel the operation, so its outcome is known.
	finished, err := ledger.ReserveMutation(context.Background(), mcp.MutationRequest{
		OperationID: "admitted", ToolName: counterIncrement, Arguments: json.RawMessage(`{"amount":3,"operation_id":"admitted"}`),
		Metadata: mcp.MutationMetadata{ExternalService: "counter", ExternalResourceID: "counter-1"},
	})
	if err != nil || finished.State != mcp.MutationSucceeded || counterValue(t, string(finished.Result)) != 3 {
		t.Fatalf("drained mutation = %#v (%v), want SUCCEEDED with its result", finished, err)
	}
	if state.executionCount() != 1 {
		t.Fatalf("executions = %d, want only the admitted mutation", state.executionCount())
	}
}

func TestGenericGatewayRejectsCallsAfterLedgerAuthorityIsLost(t *testing.T) {
	state := newCounterState()
	gateway := newCounterGateway(t, state, nil)
	ledgers := memoryledger.New()
	ledger := admitCounterTurn(t, ledgers, "session-1", "turn-1", "")
	registration := registerCounter(t, gateway, ledger, counterIncrement, counterRead)
	if err := ledgers.Revoke(ledger.Authority().Key); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		counterCallBody(counterRead, map[string]any{}),
		counterCallBody(counterIncrement, map[string]any{"operation_id": "stale-1", "amount": 1}),
	} {
		if response := counterHTTP(gateway, registration, mcp.ProtocolVersion, body); response.Code != http.StatusUnauthorized {
			t.Fatalf("request after authority loss = %d %s, want 401", response.Code, response.Body.String())
		}
	}
	if state.executionCount() != 0 || state.readCount() != 0 {
		t.Fatalf("capability ran %d mutations and %d reads after authority loss", state.executionCount(), state.readCount())
	}
}

type entitlementCredentials struct {
	mutex  sync.Mutex
	access func() (providerauth.AccessToken, error)
	calls  int
}

func (provider *entitlementCredentials) Access(context.Context) (providerauth.AccessToken, error) {
	provider.mutex.Lock()
	provider.calls++
	access := provider.access
	provider.mutex.Unlock()
	return access()
}

func (*entitlementCredentials) Report(string, string) error { return nil }

func (provider *entitlementCredentials) count() int {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return provider.calls
}

// Section 8.3: runtime provider authentication needs an explicit validated
// entitlement bound to live Turn authority, not a raw stored Profile.
func TestRuntimeProviderAuthRequiresAnExplicitEntitlementBoundToLiveAuthority(t *testing.T) {
	token := providerauth.AccessToken{Access: "private-access-token", ExpiresAt: time.Now().Add(time.Hour), Generation: "generation-1"}
	ledgers := memoryledger.New()
	var revokeDuringRefresh func()
	provider := &entitlementCredentials{access: func() (providerauth.AccessToken, error) {
		if revokeDuringRefresh != nil {
			revokeDuringRefresh()
		}
		return token, nil
	}}
	gateway := newCounterGateway(t, newCounterState(), provider)
	register := func(session string, entitled bool) (mcp.Registration, mcp.Ledger) {
		ledger := admitCounterTurn(t, ledgers, session, session+"-turn", "")
		registration, err := gateway.Register(mcp.TokenScope{
			Ledger: ledger, AllowedTools: []string{counterRead}, ExpiresAt: time.Now().Add(time.Hour), ProviderAuthEntitled: entitled,
		})
		if err != nil {
			t.Fatalf("Register() error = %v", err)
		}
		t.Cleanup(func() { gateway.Revoke(registration) })
		return registration, ledger
	}
	access := func(registration mcp.Registration) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/runtime/provider-auth", nil)
		request.Header.Set("Authorization", registration.Server.Headers[0].Value)
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, request)
		return response
	}

	unentitled, _ := register("session-unentitled", false)
	if response := access(unentitled); response.Code != http.StatusForbidden || provider.count() != 0 {
		t.Fatalf("unentitled provider auth = %d %s with %d credential calls, want 403 without access", response.Code, response.Body.String(), provider.count())
	}

	entitled, _ := register("session-entitled", true)
	response := access(entitled)
	var granted providerauth.AccessToken
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &granted) != nil || granted.Access != token.Access {
		t.Fatalf("entitled provider auth = %d %s, want the access token", response.Code, response.Body.String())
	}

	refreshing, refreshingLedger := register("session-refreshing", true)
	revokeDuringRefresh = func() {
		if err := ledgers.Revoke(refreshingLedger.Authority().Key); err != nil {
			t.Error(err)
		}
	}
	response = access(refreshing)
	if response.Code != http.StatusUnauthorized || bytes.Contains(response.Body.Bytes(), []byte(token.Access)) {
		t.Fatalf("provider auth after authority loss during refresh = %d %s, want 401 without the credential", response.Code, response.Body.String())
	}
}
