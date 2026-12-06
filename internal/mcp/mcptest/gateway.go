package mcptest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// ValidScope is a registrable Developer token scope at now.
func ValidScope(now time.Time) legacyworkflow.Scope {
	return legacyworkflow.Scope{
		Lease: store.AgentTurnLease{
			AgentTurn: store.AgentTurn{
				AgentTurnSpec: store.AgentTurnSpec{AgentSessionID: "session-1", AgentProfileConfig: json.RawMessage(`{"role":"DEVELOPER","name":"implementation-specialist"}`)},
				ID:            "turn-1", AgentParticipantID: "assignment-1", ExecutionEpoch: 4, CreatedAt: now,
			},
			JobLease: store.JobLease{Job: store.Job{JobSpec: store.JobSpec{WorkflowID: "workflow-1", AgentSessionID: "session-1", AgentTurnID: "turn-1", AgentParticipantID: "assignment-1", ExecutionEpoch: 4}}},
			OwnerID:  "worker-1", OwnerToken: "lease-secret", LeaseExpiresAt: now.Add(time.Hour),
		},
		WorkflowID:    "workflow-1",
		Role:          workflow.RoleDeveloper,
		Repository:    mcpgithub.RepositoryScope{ID: 9123, Owner: "acme", Name: "widgets"},
		Issue:         mcpgithub.IssueScope{ID: 456, Number: 12},
		Branch:        "omnigrex/issue-12",
		DefaultBranch: "main",
		HeadSHA:       HeadSHA,
		AllowedTools:  BuiltinRoleGrant(workflow.RoleDeveloper),
		ExpiresAt:     now.Add(30 * time.Minute),
	}
}

// BuiltinRoleGrant is the explicit grant of every tool in the built-in Role
// Policy, matching the legacy launcher grant for gateways configured with
// the built-in Role Policy Catalog.
func BuiltinRoleGrant(roleID workflow.Role) []string {
	policy, ok := role.BuiltinPolicyCatalog().Lookup(roleID)
	if !ok {
		panic(fmt.Sprintf("built-in Role Policy %s missing", roleID))
	}
	return slices.Clone(policy.MCPTools)
}

// RPCRequest is an authenticated MCP request of registration.
func RPCRequest(t *testing.T, registration mcp.Registration, protocolVersion, body string) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	request.Header.Set("Authorization", registration.Server.Headers[0].Value)
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	if protocolVersion != "" {
		request.Header.Set("MCP-Protocol-Version", protocolVersion)
	}
	return request
}

// NewTestGateway composes a legacy gateway over durable and backend at a fixed time.
func NewTestGateway(t *testing.T, now time.Time, durable *LegacyStore, backend any) *LegacyGateway {
	t.Helper()
	gateway, err := NewLegacyGateway(LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp",
		Store:       durable, Backend: backend,
		Now:    func() time.Time { return now },
		Random: bytes.NewReader(bytes.Repeat([]byte{byte(1 + now.Second())}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return gateway
}

// Initialize completes the MCP initialization handshake of registration.
func Initialize(t *testing.T, gateway *LegacyGateway, registration mcp.Registration) {
	t.Helper()
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"omnigrex-pi","version":"1.0.4"}}}`))
	if response.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, body = %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	gateway.ServeHTTP(response, RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`))
	if response.Code != http.StatusAccepted {
		t.Fatalf("notifications/initialized status = %d, body = %s", response.Code, response.Body.String())
	}
}

// LegacyStore is an in-memory legacy Agent Turn Store with injectable failures.
type LegacyStore struct {
	Mutex              sync.Mutex
	Validations        int
	ValidationLeases   []store.AgentTurnLease
	ValidateErr        error
	PublicationErr     error
	Mutations          map[string]store.MutationReservation
	Reserved           int
	Started            int
	Completed          int
	Failed             int
	Unknown            int
	Specs              []store.MutationSpec
	CompletionObserved chan struct{}
	StartErr           error
	ReserveErr         error
	CompleteErr        error
	FailErr            error
	Failure            string
	UnknownErr         error
	UnknownObserved    chan MutationContextObservation
	ReserveStarted     chan struct{}
	ReleaseReserve     chan struct{}
	Reads              []store.ReadInvocation
}

func (fake *LegacyStore) RecordReadInvocation(_ context.Context, lease store.AgentTurnLease, read store.ReadInvocation) (store.ReadInvocationRecord, error) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Reads = append(fake.Reads, read)
	return store.ReadInvocationRecord{AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch, ToolName: read.ToolName}, nil
}

func (fake *LegacyStore) ListAgentTurnPublicationReads(_ context.Context, _ store.AgentTurnLease, _ bool) ([]store.MutationReservation, error) {
	return nil, errors.Join(fake.ValidateErr, fake.PublicationErr)
}

// MutationContextObservation is the context in which a mutation was marked unknown.
type MutationContextObservation struct {
	ContextErr  error
	Value       any
	HasDeadline bool
}

func (fake *LegacyStore) ValidateTurnFence(_ context.Context, lease store.AgentTurnLease) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Validations++
	fake.ValidationLeases = append(fake.ValidationLeases, lease)
	return fake.ValidateErr
}

// AgentTurnAuthority binds a fence that validates through the fake and
// classifies fence loss exactly as the store's Agent Turn fence does.
func (fake *LegacyStore) AgentTurnAuthority(lease store.AgentTurnLease) (execution.AuthorityFence, error) {
	return legacyTurnFence{store: fake, lease: lease}, nil
}

type legacyTurnFence struct {
	store *LegacyStore
	lease store.AgentTurnLease
}

func (fence legacyTurnFence) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{Key: fence.lease.ExecutionKey(), ControlRevision: fence.lease.ControlRevision}
}

func (fence legacyTurnFence) Validate(ctx context.Context) error {
	return store.AuthorityError(fence.store.ValidateTurnFence(ctx, fence.lease))
}

func (fake *LegacyStore) ValidationCount() int {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return fake.Validations
}

func (fake *LegacyStore) ValidationLeasesSnapshot() []store.AgentTurnLease {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return append([]store.AgentTurnLease(nil), fake.ValidationLeases...)
}

func (fake *LegacyStore) SetValidateError(err error) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.ValidateErr = err
}

func (fake *LegacyStore) SetFailError(err error) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.FailErr = err
}

func (fake *LegacyStore) ReserveMutation(_ context.Context, lease store.AgentTurnLease, spec store.MutationSpec) (store.MutationReservation, error) {
	if fake.ReserveStarted != nil {
		close(fake.ReserveStarted)
		<-fake.ReleaseReserve
	}
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Reserved++
	fake.Specs = append(fake.Specs, spec)
	if fake.Mutations == nil {
		fake.Mutations = make(map[string]store.MutationReservation)
	}
	key := spec.ToolName + "\x00" + spec.OperationID
	if existing, ok := fake.Mutations[key]; ok {
		return existing, nil
	}
	reservation := store.MutationReservation{
		ID: MutationID(len(fake.Mutations) + 1), AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch,
		OperationID: spec.OperationID, ToolName: spec.ToolName, Request: spec.Request, State: store.MutationReserved,
		HistoryPublication: spec.ToolName == mcp.ToolPublishChanges,
	}
	fake.Mutations[key] = reservation
	return reservation, fake.ReserveErr
}

func (*LegacyStore) AcknowledgeMutationReplay(context.Context, store.AgentTurnLease, string, store.MutationSpec) error {
	return nil
}

func (fake *LegacyStore) MutationSpecs() []store.MutationSpec {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return append([]store.MutationSpec(nil), fake.Specs...)
}

func (fake *LegacyStore) StartMutation(_ context.Context, _ store.AgentTurnLease, mutationID string) (store.MutationReservation, error) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	if fake.StartErr != nil {
		return store.MutationReservation{}, fake.StartErr
	}
	for operationID, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			fake.Started++
			mutation.State = store.MutationInFlight
			fake.Mutations[operationID] = mutation
			return mutation, nil
		}
	}
	return store.MutationReservation{}, errors.New("mutation not found")
}

func (fake *LegacyStore) RecordProposedPublicationTip(_ context.Context, _ store.AgentTurnLease, mutationID, tip string) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	for operationID, mutation := range fake.Mutations {
		if mutation.ID == mutationID && mutation.State == store.MutationInFlight && mutation.ProposedSHA == "" {
			mutation.ProposedSHA = tip
			fake.Mutations[operationID] = mutation
			return nil
		}
	}
	return errors.New("proposed publication tip cannot be recorded")
}

func (fake *LegacyStore) CompleteMutation(_ context.Context, _ store.AgentTurnLease, mutationID string, result json.RawMessage) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	if fake.CompleteErr != nil {
		fake.Completed++
		return fake.CompleteErr
	}
	for operationID, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			fake.Completed++
			mutation.State = store.MutationSucceeded
			mutation.Result = append(json.RawMessage(nil), result...)
			fake.Mutations[operationID] = mutation
			if fake.CompletionObserved != nil {
				fake.CompletionObserved <- struct{}{}
			}
			return nil
		}
	}
	return errors.New("mutation not found")
}

func (fake *LegacyStore) FailMutation(_ context.Context, _ store.AgentTurnLease, mutationID string, cause error) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Failed++
	fake.Failure = cause.Error()
	if fake.FailErr != nil {
		return fake.FailErr
	}
	if err := fake.SetMutationState(mutationID, store.MutationFailed); err != nil {
		return err
	}
	for operationID, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			mutation.LastError = fake.Failure
			fake.Mutations[operationID] = mutation
			break
		}
	}
	return nil
}

func (fake *LegacyStore) FailureReason() string {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return fake.Failure
}

func (fake *LegacyStore) MarkMutationUnknown(ctx context.Context, _ store.AgentTurnLease, mutationID string, _ error) error {
	if fake.UnknownObserved != nil {
		_, hasDeadline := ctx.Deadline()
		fake.UnknownObserved <- MutationContextObservation{
			ContextErr: ctx.Err(), Value: ctx.Value(LifecycleContextKey{}), HasDeadline: hasDeadline,
		}
	}
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Unknown++
	if fake.UnknownErr != nil {
		return fake.UnknownErr
	}
	return fake.SetMutationState(mutationID, store.MutationUnknown)
}

func (fake *LegacyStore) MutationState(operationID string) store.MutationState {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	for _, mutation := range fake.Mutations {
		if mutation.OperationID == operationID {
			return mutation.State
		}
	}
	return ""
}

func (fake *LegacyStore) SetMutationState(mutationID string, state store.MutationState) error {
	for operationID, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			mutation.State = state
			fake.Mutations[operationID] = mutation
			return nil
		}
	}
	return errors.New("mutation not found")
}

func (fake *LegacyStore) MutationCounts() (int, int, int, int, int) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return fake.Reserved, fake.Started, fake.Completed, fake.Failed, fake.Unknown
}

// MutationID is the deterministic reservation ID of the index-th mutation.
func MutationID(index int) string {
	return fmt.Sprintf("10000000-0000-4000-8000-%012d", index)
}

// LifecycleContextKey marks a gateway lifecycle context so a test can observe
// which context finalizes a mutation.
type LifecycleContextKey struct{}

// FakeBackend rejects every tool call.
type FakeBackend struct{}

func (FakeBackend) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, errors.New("unexpected tool call")
}

// RecordingBackend records tool calls and returns a configured result or error.
type RecordingBackend struct {
	Mutex  sync.Mutex
	Calls  []mcp.Invocation
	Result json.RawMessage
	Err    error
}

func (backend *RecordingBackend) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	backend.Mutex.Lock()
	defer backend.Mutex.Unlock()
	backend.Calls = append(backend.Calls, invocation)
	return backend.Result, backend.Err
}

func (backend *RecordingBackend) Count() int {
	backend.Mutex.Lock()
	defer backend.Mutex.Unlock()
	return len(backend.Calls)
}

func (backend *RecordingBackend) SingleCall(t *testing.T) mcp.Invocation {
	t.Helper()
	backend.Mutex.Lock()
	defer backend.Mutex.Unlock()
	if len(backend.Calls) != 1 {
		t.Fatalf("backend calls = %#v, want one", backend.Calls)
	}
	return backend.Calls[0]
}

// GrantScope is a registrable token scope of roleID at now.
func GrantScope(now time.Time, roleID workflow.Role) legacyworkflow.Scope {
	scope := ValidScope(now)
	scope.Role = roleID
	switch roleID {
	case workflow.RolePlanner:
		scope.Lease.AgentProfileConfig = json.RawMessage(`{"role":"PLANNER","name":"planning-specialist"}`)
	case workflow.RoleReviewer:
		scope.Lease.AgentProfileConfig = json.RawMessage(`{"role":"REVIEWER","name":"review-specialist"}`)
		scope.Lease.ChangeProposalID = "proposal-1"
		scope.Lease.ExpectedHeadSHA = scope.HeadSHA
		scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	}
	return scope
}

// ListToolNames lists the tools advertised to registration.
func ListToolNames(t *testing.T, gateway *LegacyGateway, registration mcp.Registration) []string {
	t.Helper()
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	if response.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d, body = %s", response.Code, response.Body.String())
	}
	var payload struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make([]string, len(payload.Result.Tools))
	for index, tool := range payload.Result.Tools {
		names[index] = tool.Name
	}
	return names
}
