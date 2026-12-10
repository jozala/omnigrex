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
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Turn is the fenced execution of one fixture Agent Turn.
type Turn struct {
	ID                 string
	AgentParticipantID string
	AgentSessionID     string
	ExecutionEpoch     int64
	// ChangeProposalID and ExpectedHeadSHA pin the Turn to a Change Proposal head.
	ChangeProposalID string
	ExpectedHeadSHA  string
	CreatedAt        time.Time
}

// Key is the execution identity of turn.
func (turn Turn) Key() execution.Key {
	return execution.Key{AssignmentID: turn.AgentParticipantID, AgentSessionID: turn.AgentSessionID, AgentTurnID: turn.ID, ExecutionEpoch: turn.ExecutionEpoch}
}

// Scope is the registration of one fixture Turn: its fenced execution, the
// opaque owner correlation, its Role and Agent Profile, its GitHub resources,
// and its explicit grant.
type Scope struct {
	Turn       Turn
	WorkflowID string
	Role       role.ID
	// AgentProfileName and Model identify the Turn's Agent Profile.
	AgentProfileName     string
	Model                string
	Repository           mcpgithub.RepositoryScope
	Issue                mcpgithub.IssueScope
	PullRequest          *mcpgithub.PullRequestScope
	Branch               string
	BranchExists         bool
	RecoveredPublication bool
	DefaultBranch        string
	HeadSHA              string
	AllowedTools         []string
	ExpiresAt            time.Time
}

// ValidScope is a registrable Developer token scope at now.
func ValidScope(now time.Time) Scope {
	return Scope{
		Turn:             Turn{ID: "turn-1", AgentParticipantID: "assignment-1", AgentSessionID: "session-1", ExecutionEpoch: 4, CreatedAt: now},
		WorkflowID:       "workflow-1",
		Role:             role.Developer,
		AgentProfileName: "implementation-specialist",
		Repository:       mcpgithub.RepositoryScope{ID: 9123, Owner: "acme", Name: "widgets"},
		Issue:            mcpgithub.IssueScope{ID: 456, Number: 12},
		Branch:           "omnigrex/issue-12",
		DefaultBranch:    "main",
		HeadSHA:          HeadSHA,
		AllowedTools:     BuiltinRoleGrant(role.Developer),
		ExpiresAt:        now.Add(30 * time.Minute),
	}
}

// GrantScope is a registrable token scope of roleID at now.
func GrantScope(now time.Time, roleID role.ID) Scope {
	scope := ValidScope(now)
	scope.Role = roleID
	switch roleID {
	case role.Planner:
		scope.AgentProfileName = "planning-specialist"
	case role.Reviewer:
		scope.AgentProfileName = "review-specialist"
		scope.Turn.ChangeProposalID = "proposal-1"
		scope.Turn.ExpectedHeadSHA = scope.HeadSHA
		scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	}
	return scope
}

// Policies is the Role Policy of the gateway fixtures, which serve the tool
// set of Capabilities: the built-in Role Policy with the clarification group
// for every Role, with the handoff tools (HandoffTools), and without
// complete_stage, which only the configurable coordinator's Turn ports serve
// and its own tests cover. The built-in Role Policy grants the clarification
// group to the Developer and the Reviewer only, and no handoff tool, which
// the configurable coordinator does not consume; the gateway fixtures grant
// them so their own tests can exercise the GitHub provider's handoff tools.
func Policies() role.PolicyCatalog {
	builtin := role.BuiltinPolicyCatalog()
	policies := make([]role.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		tools := slices.DeleteFunc(slices.Clone(policy.MCPTools), func(tool string) bool {
			return tool == "complete_stage" || slices.Contains(clarificationTools(), tool)
		})
		policy.MCPTools = append(append(clarificationTools(), tools...), HandoffTools(id)...)
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		panic(fmt.Sprintf("gateway fixture Role Policy: %v", err))
	}
	return catalog
}

// HandoffTools are the handoff tools the GitHub provider serves a Role:
// get_handoff, and the Developer's request_review. The configurable
// coordinator consumes no handoff, so the built-in Role Policy grants
// neither (Q4, Q5); a test composition that consumes the handoffs they
// record grants them explicitly.
func HandoffTools(roleID role.ID) []string {
	switch roleID {
	case role.Developer:
		return []string{mcp.ToolGetHandoff, mcp.ToolRequestReview}
	case role.Reviewer:
		return []string{mcp.ToolGetHandoff}
	}
	return nil
}

// HandoffPolicies is the built-in Role Policy with every Role's handoff
// tools (HandoffTools): the Role Policy of a GitHub provider
// fixture that serves the built-in Roles every GitHub tool the provider
// implements.
func HandoffPolicies() role.PolicyCatalog {
	builtin := role.BuiltinPolicyCatalog()
	policies := make([]role.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		policy.MCPTools = append(slices.Clone(policy.MCPTools), HandoffTools(id)...)
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		panic(fmt.Sprintf("handoff Role Policy: %v", err))
	}
	return catalog
}

// clarificationTools are the tools of the clarification group.
func clarificationTools() []string {
	return []string{mcp.ToolGetCollaborationRecord, mcp.ToolRequestClarification, mcp.ToolAssessHumanInput, mcp.ToolResolveClarification}
}

// BuiltinRoleGrant is the explicit grant of every tool that the gateway
// fixtures' Role Policy (Policies) grants roleID.
func BuiltinRoleGrant(roleID role.ID) []string {
	policy, ok := Policies().Lookup(roleID)
	if !ok {
		panic(fmt.Sprintf("built-in Role Policy %s missing", roleID))
	}
	return slices.Clone(policy.MCPTools)
}

// ProductionRoleGrant is the explicit grant of every tool that the built-in
// Role Policy grants roleID in production, which these fixtures serve:
// without complete_stage, which only the configurable coordinator's Turn
// ports serve.
func ProductionRoleGrant(roleID role.ID) []string {
	policy, ok := role.BuiltinPolicyCatalog().Lookup(roleID)
	if !ok {
		panic(fmt.Sprintf("built-in Role Policy %s missing", roleID))
	}
	return slices.DeleteFunc(slices.Clone(policy.MCPTools), func(tool string) bool { return tool == "complete_stage" })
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

// NewTestGateway composes a gateway over durable and backend at a fixed time.
func NewTestGateway(t *testing.T, now time.Time, durable TurnStore, backend any) *Gateway {
	t.Helper()
	gateway, err := NewGateway(Config{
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
func Initialize(t *testing.T, gateway *Gateway, registration mcp.Registration) {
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

// ListToolNames lists the tools advertised to registration.
func ListToolNames(t *testing.T, gateway *Gateway, registration mcp.Registration) []string {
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

// Store is an in-memory Turn ledger store with injectable failures. Its
// fence fails with whatever ValidateErr holds, so a test loses Turn
// authority by setting an error that wraps execution.ErrAuthorityLost.
type Store struct {
	Mutex              sync.Mutex
	Validations        int
	ValidationTurns    []Turn
	ValidateErr        error
	PublicationErr     error
	Mutations          map[string]mcpgithub.PublicationRecord
	Reserved           int
	Started            int
	Completed          int
	Failed             int
	Unknown            int
	Specs              []mcp.MutationRequest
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
	Reads              []mcp.ReadEvidence
}

// MutationContextObservation is the context in which a mutation was marked unknown.
type MutationContextObservation struct {
	ContextErr  error
	Value       any
	HasDeadline bool
}

func (fake *Store) RecordRead(_ context.Context, _ Turn, read mcp.ReadEvidence) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Reads = append(fake.Reads, read)
	return nil
}

func (fake *Store) ListPublicationReads(context.Context, Turn, bool) ([]mcpgithub.PublicationRecord, error) {
	return nil, errors.Join(fake.ValidateErr, fake.PublicationErr)
}

func (fake *Store) ValidateTurnFence(_ context.Context, turn Turn) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Validations++
	fake.ValidationTurns = append(fake.ValidationTurns, turn)
	return fake.ValidateErr
}

func (fake *Store) ValidationCount() int {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return fake.Validations
}

func (fake *Store) ValidationTurnsSnapshot() []Turn {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return append([]Turn(nil), fake.ValidationTurns...)
}

func (fake *Store) SetValidateError(err error) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.ValidateErr = err
}

func (fake *Store) SetFailError(err error) {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.FailErr = err
}

func (fake *Store) ReserveMutation(_ context.Context, turn Turn, request mcp.MutationRequest) (mcpgithub.PublicationRecord, error) {
	if fake.ReserveStarted != nil {
		close(fake.ReserveStarted)
		<-fake.ReleaseReserve
	}
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Reserved++
	fake.Specs = append(fake.Specs, request)
	if fake.Mutations == nil {
		fake.Mutations = make(map[string]mcpgithub.PublicationRecord)
	}
	key := request.ToolName + "\x00" + request.OperationID
	if existing, ok := fake.Mutations[key]; ok {
		return existing, nil
	}
	record := mcpgithub.PublicationRecord{
		MutationReservation: mcp.MutationReservation{
			ID: MutationID(len(fake.Mutations) + 1), Provenance: mcp.MutationProvenance{AgentTurnID: turn.ID, ExecutionEpoch: turn.ExecutionEpoch},
			OperationID: request.OperationID, ToolName: request.ToolName, Arguments: request.Arguments, Metadata: request.Metadata, State: mcp.MutationReserved,
		},
		HistoryPublication: request.ToolName == mcp.ToolPublishChanges,
	}
	fake.Mutations[key] = record
	return record, fake.ReserveErr
}

func (*Store) AcknowledgeMutationReplay(context.Context, Turn, string, mcp.MutationRequest) error {
	return nil
}

func (fake *Store) MutationSpecs() []mcp.MutationRequest {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return append([]mcp.MutationRequest(nil), fake.Specs...)
}

func (fake *Store) StartMutation(_ context.Context, _ Turn, mutationID string) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	if fake.StartErr != nil {
		return fake.StartErr
	}
	for key, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			fake.Started++
			mutation.State = mcp.MutationInFlight
			fake.Mutations[key] = mutation
			return nil
		}
	}
	return errors.New("mutation not found")
}

func (fake *Store) RecordProposedPublicationTip(_ context.Context, _ Turn, mutationID, tip string) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	for key, mutation := range fake.Mutations {
		if mutation.ID == mutationID && mutation.State == mcp.MutationInFlight && mutation.ProposedSHA == "" {
			mutation.ProposedSHA = tip
			fake.Mutations[key] = mutation
			return nil
		}
	}
	return errors.New("proposed publication tip cannot be recorded")
}

func (fake *Store) CompleteMutation(_ context.Context, _ Turn, mutationID string, result json.RawMessage) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	if fake.CompleteErr != nil {
		fake.Completed++
		return fake.CompleteErr
	}
	for key, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			fake.Completed++
			mutation.State = mcp.MutationSucceeded
			mutation.Result = append(json.RawMessage(nil), result...)
			fake.Mutations[key] = mutation
			if fake.CompletionObserved != nil {
				fake.CompletionObserved <- struct{}{}
			}
			return nil
		}
	}
	return errors.New("mutation not found")
}

func (fake *Store) FailMutation(_ context.Context, _ Turn, mutationID string, cause error) error {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	fake.Failed++
	fake.Failure = cause.Error()
	if fake.FailErr != nil {
		return fake.FailErr
	}
	for key, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			mutation.State = mcp.MutationFailed
			mutation.LastError = fake.Failure
			fake.Mutations[key] = mutation
			return nil
		}
	}
	return errors.New("mutation not found")
}

func (fake *Store) FailureReason() string {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	return fake.Failure
}

func (fake *Store) MarkMutationUnknown(ctx context.Context, _ Turn, mutationID string, _ error) error {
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
	return fake.setMutationState(mutationID, mcp.MutationUnknown)
}

func (fake *Store) MutationState(operationID string) mcp.MutationState {
	fake.Mutex.Lock()
	defer fake.Mutex.Unlock()
	for _, mutation := range fake.Mutations {
		if mutation.OperationID == operationID {
			return mutation.State
		}
	}
	return ""
}

func (fake *Store) setMutationState(mutationID string, state mcp.MutationState) error {
	for key, mutation := range fake.Mutations {
		if mutation.ID == mutationID {
			mutation.State = state
			fake.Mutations[key] = mutation
			return nil
		}
	}
	return errors.New("mutation not found")
}

func (fake *Store) MutationCounts() (int, int, int, int, int) {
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
