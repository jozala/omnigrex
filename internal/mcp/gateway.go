package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/trace"
)

const (
	ProtocolVersion                    = "2025-11-25"
	defaultMaxRequestSize              = int64(1 << 20)
	defaultMutationFenceCheckInterval  = time.Second
	defaultMutationFinalizationTimeout = 10 * time.Second
	defaultMutationOperationTimeout    = 2 * time.Hour
	maximumMutationFenceCheckInterval  = 365 * 24 * time.Hour
	maximumMutationFinalizationTimeout = 365 * 24 * time.Hour
	maximumMutationOperationTimeout    = 365 * 24 * time.Hour
	tokenBytes                         = 32
)

var (
	ErrInvalidConfiguration = errors.New("invalid MCP gateway configuration")
	// ErrMutationDrainUnresolved indicates that at least one admitted mutation did not reach a durable terminal or recoverable state.
	ErrMutationDrainUnresolved = errors.New("admitted mutation durable state is unresolved")
)

type Config struct {
	// Capabilities is the static tool set, in advertisement order.
	Capabilities []Capability
	// TurnReleasers are notified once each registration is closed and drained.
	TurnReleasers               []TurnReleaser
	ProviderAuth                RuntimeCredentialProvider
	EndpointURL                 string
	Logger                      *slog.Logger
	LifecycleContext            context.Context
	MutationFenceCheckInterval  time.Duration
	MutationFinalizationTimeout time.Duration
	MutationOperationTimeout    time.Duration
	MaxRequestBytes             int64
	Now                         func() time.Time
	Random                      io.Reader
}

// TokenScope is the complete authority captured by one per-Turn token. The
// bound ledger is its only authority; the gateway never sees a lease, owner
// token, raw application Profile, or Workflow.
type TokenScope struct {
	// Ledger is the registration-bound persistence port and authority fence.
	Ledger Ledger
	// AllowedTools is the explicit compiled grant. It never expands.
	AllowedTools []string
	ExpiresAt    time.Time
	// ProviderAuthEntitled is the validated entitlement to runtime provider
	// authentication for this live Turn.
	ProviderAuthEntitled bool
	// Correlation labels the Turn's diagnostics. The gateway copies it into
	// logs and telemetry without interpreting it.
	Correlation Correlation
	// Context is the capability context bound to this registration. The
	// gateway passes it to capabilities without interpreting it.
	Context CapabilityContext
	// Ports is the optional application adapter bound to this registration.
	Ports TurnPorts
}

// ToolScope is the credential-free scope passed to capabilities: the
// execution identity of the registered Turn, always taken from the bound
// ledger authority, with the binding-supplied correlation and capability
// context, which the gateway carries without interpreting.
type ToolScope struct {
	RuntimeProfileName    string
	RuntimeProfileVersion string
	AgentParticipantID    string
	AgentSessionID        string
	AgentTurnID           string
	ExecutionEpoch        int64
	Correlation           Correlation
	Context               CapabilityContext
}

// Label is one credential-free diagnostic label.
type Label struct{ Key, Value string }

// Correlation is credential-free correlation that a binding supplies at
// registration. Owner labels the application record that owns the Turn and
// precedes the execution identity in failure logs and tool telemetry; Labels
// follow the execution identity in tool telemetry. A label without a key is
// omitted, and telemetry also omits empty values.
type Correlation struct {
	Owner  Label
	Labels []Label
}

func (correlation Correlation) ownerFields() []any {
	if correlation.Owner.Key == "" {
		return nil
	}
	return []any{correlation.Owner.Key, correlation.Owner.Value}
}

func (label Label) attribute() []attribute.KeyValue {
	if label.Key == "" {
		return nil
	}
	return []attribute.KeyValue{attribute.String(label.Key, label.Value)}
}

// CapabilityContext is application context that a binding validates and
// binds at registration. The gateway never reads it; each capability group
// reads its own view through an interface it defines. CloneCapabilityContext
// returns a copy that shares no mutable state with the receiver.
type CapabilityContext interface {
	CloneCapabilityContext() CapabilityContext
}

// Invocation is one credential-free tool call. During mutation execution,
// OperationID is the durable reservation identity.
type Invocation struct {
	Name        string
	Arguments   json.RawMessage
	Scope       ToolScope
	Class       ToolClass
	OperationID string
	Mutation    MutationMetadata
	// Ports is the registration-bound application adapter, if any.
	Ports TurnPorts `json:"-"`
}

func (Invocation) String() string   { return "MCP tool invocation" }
func (Invocation) GoString() string { return "mcp.Invocation{<authority redacted>}" }

type MutationMetadata struct {
	ExternalService    string
	ExternalResourceID string
	ExpectedSHA        string
}

type unknownOutcomeError struct{ cause error }

func (err unknownOutcomeError) Error() string { return "mutation outcome is unknown" }
func (err unknownOutcomeError) Unwrap() error { return err.cause }

// OutcomeUnknown classifies a capability failure for which the external side effect may have happened.
func OutcomeUnknown(cause error) error {
	if cause == nil {
		cause = errors.New("unspecified ambiguous backend failure")
	}
	return unknownOutcomeError{cause: cause}
}

// IsOutcomeUnknown reports whether an error represents an ambiguous external side effect.
func IsOutcomeUnknown(err error) bool {
	var unknown unknownOutcomeError
	return errors.As(err, &unknown)
}

// Registration is a revocable handle plus an agent-neutral authenticated endpoint.
// Its internal identity is deliberately not the bearer credential.
type Registration struct {
	Server  agent.MCPEndpoint
	id      uint64
	gateway *Gateway
	grant   *grant
}

func (registration Registration) String() string {
	return "MCP registration"
}

func (registration Registration) GoString() string {
	return "mcp.Registration{Server:<redacted>}"
}

type Gateway struct {
	providerAuth                RuntimeCredentialProvider
	endpointURL                 string
	logger                      *slog.Logger
	capabilities                map[string]Capability
	ordered                     []Capability
	releasers                   []TurnReleaser
	maxBody                     int64
	now                         func() time.Time
	random                      io.Reader
	lifecycle                   context.Context
	mutationFenceCheckInterval  time.Duration
	mutationFinalizationTimeout time.Duration
	mutationOperationTimeout    time.Duration

	mutex         sync.RWMutex
	randomMutex   sync.Mutex
	nextID        uint64
	registrations map[[sha256.Size]byte]*grant
	gates         map[string]*mutationGate
}

type mutationGate struct {
	channel chan struct{}
	refs    int
}

type grant struct {
	id        uint64
	tokenHash [sha256.Size]byte
	ledger    Ledger
	ports     TurnPorts
	session   string
	scope     ToolScope
	entitled  bool
	tools     []ToolDefinition
	granted   map[string]ToolDefinition

	mutex        sync.Mutex
	expiresAt    time.Time
	initializing bool
	initialized  bool
	closed       bool
	admitted     int
	unresolved   bool
	drained      chan struct{}
	gate         *mutationGate
	operationCtx context.Context
	cancelOps    context.CancelFunc
	retireWait   sync.Once
	retireOnce   sync.Once
}

func New(config Config) (*Gateway, error) {
	endpoint, err := url.Parse(config.EndpointURL)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, fmt.Errorf("%w: endpoint URL", ErrInvalidConfiguration)
	}
	capabilities := make(map[string]Capability, len(config.Capabilities))
	for _, capability := range config.Capabilities {
		if capability == nil {
			return nil, fmt.Errorf("%w: nil capability", ErrInvalidConfiguration)
		}
		definition := capability.Definition()
		if err := validateDefinition(definition); err != nil {
			return nil, err
		}
		if _, duplicate := capabilities[definition.Name]; duplicate {
			return nil, fmt.Errorf("%w: duplicate capability %q", ErrInvalidConfiguration, definition.Name)
		}
		capabilities[definition.Name] = capability
	}
	for _, releaser := range config.TurnReleasers {
		if releaser == nil {
			return nil, fmt.Errorf("%w: nil Turn releaser", ErrInvalidConfiguration)
		}
	}
	if config.MaxRequestBytes < 0 {
		return nil, fmt.Errorf("%w: request size limit", ErrInvalidConfiguration)
	}
	if config.MaxRequestBytes == 0 {
		config.MaxRequestBytes = defaultMaxRequestSize
	}
	if config.MutationFenceCheckInterval == 0 {
		config.MutationFenceCheckInterval = defaultMutationFenceCheckInterval
	}
	if config.MutationFenceCheckInterval < time.Microsecond || config.MutationFenceCheckInterval > maximumMutationFenceCheckInterval {
		return nil, fmt.Errorf("%w: mutation fence check interval", ErrInvalidConfiguration)
	}
	if config.MutationFinalizationTimeout == 0 {
		config.MutationFinalizationTimeout = defaultMutationFinalizationTimeout
	}
	if config.MutationFinalizationTimeout < time.Microsecond || config.MutationFinalizationTimeout > maximumMutationFinalizationTimeout {
		return nil, fmt.Errorf("%w: mutation finalization timeout", ErrInvalidConfiguration)
	}
	if config.MutationOperationTimeout == 0 {
		config.MutationOperationTimeout = defaultMutationOperationTimeout
	}
	if config.MutationOperationTimeout < time.Microsecond || config.MutationOperationTimeout > maximumMutationOperationTimeout {
		return nil, fmt.Errorf("%w: mutation operation timeout", ErrInvalidConfiguration)
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.Random == nil {
		config.Random = rand.Reader
	}
	if config.LifecycleContext == nil {
		config.LifecycleContext = context.Background()
	}
	return &Gateway{
		providerAuth:                config.ProviderAuth,
		endpointURL:                 config.EndpointURL,
		logger:                      config.Logger,
		capabilities:                capabilities,
		ordered:                     append([]Capability(nil), config.Capabilities...),
		releasers:                   append([]TurnReleaser(nil), config.TurnReleasers...),
		maxBody:                     config.MaxRequestBytes,
		now:                         config.Now,
		random:                      config.Random,
		lifecycle:                   config.LifecycleContext,
		mutationFenceCheckInterval:  config.MutationFenceCheckInterval,
		mutationFinalizationTimeout: config.MutationFinalizationTimeout,
		mutationOperationTimeout:    config.MutationOperationTimeout,
		registrations:               make(map[[sha256.Size]byte]*grant),
		gates:                       make(map[string]*mutationGate),
	}, nil
}

// MutationOperationTimeout bounds how long one mutation's operation runs:
// a mutation admitted at some time has finished, or its operation was
// cancelled, once this much later.
func (gateway *Gateway) MutationOperationTimeout() time.Duration {
	return gateway.mutationOperationTimeout
}

// Register issues a bearer token for exactly the explicit grant. A nil or
// empty grant, a duplicate, blank, or unknown tool, a missing ledger, or an
// expired scope is rejected closed.
func (gateway *Gateway) Register(scope TokenScope) (Registration, error) {
	if scope.Ledger == nil {
		return Registration{}, fmt.Errorf("%w: token scope ledger", ErrInvalidConfiguration)
	}
	authority := scope.Ledger.Authority()
	key := authority.Key
	if key.AssignmentID == "" || key.AgentSessionID == "" || key.AgentTurnID == "" || key.ExecutionEpoch <= 0 {
		return Registration{}, fmt.Errorf("%w: token scope authority", ErrInvalidConfiguration)
	}
	if scope.Ports != nil && scope.Ports.Authority() != authority {
		return Registration{}, fmt.Errorf("%w: token scope ports authority", ErrInvalidConfiguration)
	}
	if !gateway.now().Before(scope.ExpiresAt) {
		return Registration{}, fmt.Errorf("%w: expired token scope", ErrInvalidConfiguration)
	}
	toolScope := ToolScope{
		RuntimeProfileName: key.RuntimeProfileName, RuntimeProfileVersion: key.RuntimeProfileVersion,
		AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID,
		AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
		Correlation: scope.Correlation, Context: scope.Context,
	}.Clone()
	tools, granted, err := gateway.grantedTools(scope.AllowedTools, toolScope)
	if err != nil {
		return Registration{}, err
	}
	var token string
	var hash [sha256.Size]byte
	var id uint64
	var registeredGrant *grant
	for {
		raw := make([]byte, tokenBytes)
		gateway.randomMutex.Lock()
		_, err = io.ReadFull(gateway.random, raw)
		gateway.randomMutex.Unlock()
		if err != nil {
			return Registration{}, fmt.Errorf("register MCP token: random source failed")
		}
		token = base64.RawURLEncoding.EncodeToString(raw)
		hash = sha256.Sum256([]byte(token))
		gateway.mutex.Lock()
		if gateway.registrations[hash] == nil {
			gateway.nextID++
			id = gateway.nextID
			gate := gateway.gates[key.AgentSessionID]
			if gate == nil {
				gate = &mutationGate{channel: make(chan struct{}, 1)}
				gateway.gates[key.AgentSessionID] = gate
			}
			gate.refs++
			operationCtx, cancelOps := context.WithCancel(gateway.lifecycle)
			registeredGrant = &grant{
				id: id, tokenHash: hash, ledger: scope.Ledger, ports: scope.Ports, session: key.AgentSessionID,
				scope: toolScope, entitled: scope.ProviderAuthEntitled, tools: tools, granted: granted,
				drained: make(chan struct{}), gate: gate,
				expiresAt: scope.ExpiresAt, operationCtx: operationCtx, cancelOps: cancelOps,
			}
			gateway.registrations[hash] = registeredGrant
			gateway.mutex.Unlock()
			break
		}
		gateway.mutex.Unlock()
	}

	return Registration{
		id: id, gateway: gateway, grant: registeredGrant,
		Server: agent.MCPEndpoint{
			Name: ServerName, URL: gateway.endpointURL,
			Headers: []agent.Header{{Name: "Authorization", Value: "Bearer " + token}},
		},
	}, nil
}

// grantedTools binds the definitions of exactly the explicit grant, in
// capability order. Zero tools never expand to any wider authority.
func (gateway *Gateway) grantedTools(allowed []string, scope ToolScope) ([]ToolDefinition, map[string]ToolDefinition, error) {
	if len(allowed) == 0 {
		return nil, nil, fmt.Errorf("%w: empty tool grant", ErrInvalidConfiguration)
	}
	requested := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		if _, known := gateway.capabilities[name]; !known {
			return nil, nil, fmt.Errorf("%w: tool authorization", ErrInvalidConfiguration)
		}
		if _, duplicate := requested[name]; duplicate {
			return nil, nil, fmt.Errorf("%w: duplicate allowed tool", ErrInvalidConfiguration)
		}
		requested[name] = struct{}{}
	}
	tools := make([]ToolDefinition, 0, len(requested))
	granted := make(map[string]ToolDefinition, len(requested))
	for _, capability := range gateway.ordered {
		definition := capability.Definition()
		if _, ok := requested[definition.Name]; !ok {
			continue
		}
		if binder, ok := capability.(DefinitionBinder); ok {
			bound := binder.BindDefinition(scope.Clone())
			if bound.Name != definition.Name || bound.Class != definition.Class || validateDefinition(bound) != nil {
				return nil, nil, fmt.Errorf("%w: bound definition of %q", ErrInvalidConfiguration, definition.Name)
			}
			definition = bound
		}
		tools = append(tools, definition)
		granted[definition.Name] = definition
	}
	return tools, granted, nil
}

func validateDefinition(definition ToolDefinition) error {
	if strings.TrimSpace(definition.Name) == "" || definition.Description == "" ||
		definition.Class != ReadTool && definition.Class != MutationTool || definition.InputSchema["type"] != "object" {
		return fmt.Errorf("%w: capability definition %q", ErrInvalidConfiguration, definition.Name)
	}
	return nil
}

// Renew extends one live registration to the durable lease expiration established by a successful heartbeat.
func (gateway *Gateway) Renew(registration Registration, expiresAt time.Time) bool {
	if registration.gateway != gateway || registration.id == 0 || registration.grant == nil || registration.grant.id != registration.id ||
		!gateway.now().Before(expiresAt) {
		return false
	}
	gateway.mutex.RLock()
	current := gateway.registrations[registration.grant.tokenHash]
	if current != registration.grant {
		gateway.mutex.RUnlock()
		return false
	}
	registration.grant.mutex.Lock()
	if registration.grant.closed {
		registration.grant.mutex.Unlock()
		gateway.mutex.RUnlock()
		return false
	}
	registration.grant.expiresAt = expiresAt
	registration.grant.mutex.Unlock()
	gateway.mutex.RUnlock()
	return true
}

// CloseAndDrain revokes a registration, cancels its admitted mutations, and
// waits for them to reach a durable terminal or recoverable state.
func (gateway *Gateway) CloseAndDrain(ctx context.Context, registration Registration) error {
	return gateway.closeAndWait(ctx, registration, true)
}

// Drain revokes a registration and waits for its admitted mutations to finish
// without cancelling them. Each stays bounded by the mutation operation
// deadline, gateway lifecycle, and fence check; a later CloseAndDrain still
// cancels whatever remains.
func (gateway *Gateway) Drain(ctx context.Context, registration Registration) error {
	return gateway.closeAndWait(ctx, registration, false)
}

func (gateway *Gateway) closeAndWait(ctx context.Context, registration Registration, cancelOperations bool) error {
	if registration.gateway != gateway || registration.id == 0 || registration.grant == nil || registration.grant.id != registration.id {
		return fmt.Errorf("%w: registration", ErrInvalidConfiguration)
	}

	drained := gateway.closeGrant(registration.grant, cancelOperations)

	select {
	case <-drained:
		gateway.retireGrant(registration.grant)
		return registration.grant.drainResult()
	default:
	}
	select {
	case <-drained:
		gateway.retireGrant(registration.grant)
		return registration.grant.drainResult()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Revoke removes a token immediately. It does not cancel mutations that were already admitted.
func (gateway *Gateway) Revoke(registration Registration) bool {
	if registration.gateway != gateway || registration.id == 0 || registration.grant == nil || registration.grant.id != registration.id {
		return false
	}
	gateway.mutex.Lock()
	removed := gateway.registrations[registration.grant.tokenHash] == registration.grant
	if removed {
		delete(gateway.registrations, registration.grant.tokenHash)
	}
	gateway.mutex.Unlock()
	if !removed {
		return false
	}
	gateway.closeGrant(registration.grant, false)
	return true
}

func (gateway *Gateway) closeGrant(registration *grant, cancelOperations bool) <-chan struct{} {
	gateway.mutex.Lock()
	if gateway.registrations[registration.tokenHash] == registration {
		delete(gateway.registrations, registration.tokenHash)
	}
	gateway.mutex.Unlock()

	registration.mutex.Lock()
	if !registration.closed {
		registration.closed = true
		if registration.admitted == 0 {
			close(registration.drained)
		}
	}
	if cancelOperations {
		registration.cancelOps()
	}
	drained := registration.drained
	registration.mutex.Unlock()
	select {
	case <-drained:
		gateway.retireGrant(registration)
	default:
		registration.retireWait.Do(func() {
			go func() {
				<-drained
				gateway.retireGrant(registration)
			}()
		})
	}
	return drained
}

func (gateway *Gateway) retireGrant(registration *grant) {
	registration.retireOnce.Do(func() {
		for _, releaser := range gateway.releasers {
			releaser.ReleaseTurn(registration.scope.Clone())
		}
		gateway.mutex.Lock()
		defer gateway.mutex.Unlock()
		registration.gate.refs--
		if registration.gate.refs == 0 && gateway.gates[registration.session] == registration.gate {
			delete(gateway.gates, registration.session)
		}
	})
}

// Clone returns a copy that shares no mutable state with scope.
func (scope ToolScope) Clone() ToolScope {
	scope.Correlation.Labels = slices.Clone(scope.Correlation.Labels)
	if scope.Context != nil {
		scope.Context = scope.Context.CloneCapabilityContext()
	}
	return scope
}

func (gateway *Gateway) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if len(request.Header.Values("Origin")) != 0 {
		http.Error(response, "Origin is not allowed", http.StatusForbidden)
		return
	}
	registration, ok := gateway.authenticate(request)
	if !ok {
		response.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return
	}
	request = withCallDiagnostic(request, registration.scope)
	if err := registration.ledger.Validate(request.Context()); err != nil {
		gateway.logRequestRejected(request, "", "turn_fence", fenceFailureReason(err))
		response.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !gateway.grantLive(registration) {
		gateway.logRequestRejected(request, "", "tool_authorization", "stale_authorization")
		response.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return
	}
	if request.URL.Path == runtimeProviderAuthPath {
		gateway.serveProviderAuth(response, request, registration)
		return
	}
	if request.URL.Path != parsedPath(gateway.endpointURL) {
		gateway.logRequestRejected(request, "", "request_validation", "invalid_path")
		http.NotFound(response, request)
		return
	}
	switch request.Method {
	case http.MethodGet:
		if reason := readinessFailure(request, registration); reason != "" {
			gateway.logRequestRejected(request, "", "initialization", reason)
			http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
			return
		}
		if !accepts(request.Header.Get("Accept"), "text/event-stream") {
			gateway.logRequestRejected(request, "", "request_validation", "invalid_accept")
			http.Error(response, "Accept must include text/event-stream", http.StatusNotAcceptable)
			return
		}
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	case http.MethodDelete:
		if reason := readinessFailure(request, registration); reason != "" {
			gateway.logRequestRejected(request, "", "initialization", reason)
			http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
			return
		}
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
	default:
		gateway.logRequestRejected(request, "", "request_validation", "unsupported_method")
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !accepts(request.Header.Get("Accept"), "application/json") || !accepts(request.Header.Get("Accept"), "text/event-stream") {
		gateway.logRequestRejected(request, "", "request_validation", "invalid_accept")
		http.Error(response, "Accept must include application/json and text/event-stream", http.StatusNotAcceptable)
		return
	}
	if !hasMediaType(request.Header.Get("Content-Type"), "application/json") {
		gateway.logRequestRejected(request, "", "request_validation", "invalid_content_type")
		http.Error(response, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}

	request.Body = http.MaxBytesReader(response, request.Body, gateway.maxBody)
	decoder := json.NewDecoder(request.Body)
	var rpc rpcRequest
	if err := decoder.Decode(&rpc); err != nil {
		status := http.StatusBadRequest
		reason := "invalid_json"
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
			reason = "request_too_large"
		}
		gateway.logRequestRejected(request, "", "request_validation", reason)
		http.Error(response, "invalid JSON-RPC request", status)
		return
	}
	reason := ""
	switch {
	case decoder.Decode(&struct{}{}) != io.EOF:
		reason = "trailing_json"
	case rpc.JSONRPC != "2.0":
		reason = "invalid_jsonrpc_version"
	case rpc.Method == "":
		reason = "missing_method"
	}
	if reason != "" {
		gateway.logRequestRejected(request, "", "request_validation", reason)
		http.Error(response, "invalid JSON-RPC request", http.StatusBadRequest)
		return
	}
	if len(rpc.ID) != 0 && !validRequestID(rpc.ID) {
		gateway.logRequestRejected(request, "", "request_validation", "invalid_request_id")
		writeRPCError(response, json.RawMessage("null"), -32600, "invalid request")
		return
	}

	switch rpc.Method {
	case "initialize":
		gateway.initialize(response, request, registration, rpc)
	case "notifications/initialized":
		gateway.completeInitialization(response, request, registration, rpc)
	case "tools/list":
		gateway.listTools(response, request, registration, rpc)
	case "tools/call":
		gateway.callTool(response, request, registration, rpc)
	default:
		if reason := readinessFailure(request, registration); reason != "" {
			gateway.logRequestRejected(request, "", "initialization", reason)
			http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
			return
		}
		if len(rpc.ID) == 0 {
			response.WriteHeader(http.StatusAccepted)
			return
		}
		gateway.logRequestRejected(request, "", "request_validation", "unknown_method")
		writeRPCError(response, rpc.ID, -32601, "method not found")
	}
}

func (gateway *Gateway) callTool(response http.ResponseWriter, request *http.Request, registration *grant, rpc rpcRequest) {
	if reason := readinessFailure(request, registration); reason != "" {
		gateway.logRequestRejected(request, "", "initialization", reason)
		http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
		return
	}
	if len(rpc.ID) == 0 {
		gateway.logRequestRejected(request, "", "request_validation", "missing_request_id")
		http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
		return
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Metadata  json.RawMessage `json:"_meta"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(rpc.Params)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&params) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		gateway.logRequestRejected(request, "", "request_validation", "invalid_call_parameters")
		writeRPCError(response, rpc.ID, -32602, "invalid tool call")
		return
	}
	if !validRequestMetadata(params.Metadata) {
		gateway.logRequestRejected(request, params.Name, "request_validation", "invalid_metadata")
		writeRPCError(response, rpc.ID, -32602, "invalid tool call")
		return
	}
	tool, granted := registration.granted[params.Name]
	capability, known := gateway.capabilities[params.Name]
	if !granted || !known {
		reason := "disallowed_tool"
		if !known {
			reason = "unknown_tool"
		}
		gateway.logRequestRejected(request, params.Name, "tool_authorization", reason)
		writeRPCError(response, rpc.ID, -32602, "invalid tool call")
		return
	}
	arguments := params.Arguments
	if withoutNUL, err := jsonStringsWithoutNUL(arguments); err == nil {
		arguments = withoutNUL
	}
	if ValidateArguments(arguments, tool.InputSchema) != nil {
		gateway.logRequestRejected(request, tool.Name, "argument_validation", "invalid_arguments")
		writeRPCError(response, rpc.ID, -32602, "invalid tool arguments")
		return
	}
	canonicalArguments, err := CanonicalJSON(arguments)
	if err != nil {
		gateway.logRequestRejected(request, tool.Name, "argument_validation", "invalid_json")
		writeRPCError(response, rpc.ID, -32602, "invalid tool arguments")
		return
	}
	invocation := Invocation{
		Name: params.Name, Arguments: append(json.RawMessage(nil), canonicalArguments...),
		Scope: registration.scope.Clone(), Class: tool.Class, Ports: registration.ports,
	}
	if authorizer, ok := capability.(CallAuthorizer); ok {
		if err := authorizer.AuthorizeCall(cloneInvocation(invocation)); err != nil {
			gateway.logRequestRejected(request, tool.Name, "tool_authorization", "missing_turn_context")
			writeToolError(response, rpc.ID, callRejectionMessage(err, "tool is unavailable in this turn"))
			return
		}
	}
	if tool.Class == MutationTool {
		gateway.callMutation(response, request, registration, rpc.ID, capability, invocation)
		return
	}
	if !registration.admit() {
		gateway.logRequestRejected(request, tool.Name, "admission", "stale_authorization")
		writeRPCError(response, rpc.ID, -32001, "tool authorization is stale")
		return
	}
	defer registration.finishCall(true)
	toolCtx, operation := startToolOperation(request.Context(), invocation)
	request = request.WithContext(toolCtx)
	var operationErr error
	defer operation.Finish(&operationErr)
	started := gateway.now()
	evidence := ReadEvidence{ToolName: invocation.Name, Request: append(json.RawMessage(nil), invocation.Arguments...)}
	result, err := capability.Execute(request.Context(), invocation)
	succeeded := err == nil && len(result) != 0 && json.Valid(result)
	if succeeded {
		var normalizationErr error
		result, normalizationErr = jsonStringsWithoutNUL(result)
		succeeded = normalizationErr == nil
	}
	if !succeeded {
		operationErr = err
		telemetry.SetOutcome(toolCtx, telemetry.Failure, "read_failed")
		observeToolError(toolCtx, err)
		if err != nil {
			gateway.logCallFailure(request.Context(), "MCP read failed", invocation.Name, safeReadFailure(err))
		} else {
			gateway.logCallFailure(request.Context(), "MCP read failed", invocation.Name, readFailure{code: "backend_result_invalid", stage: "backend_result_validation", reason: "invalid_result"})
		}
	}
	evidence.StartedAt, evidence.FinishedAt = started, gateway.now()
	if succeeded {
		evidence.Result = append(json.RawMessage(nil), result...)
	} else {
		evidence.LastError = "read tool failed"
	}
	if err := registration.ledger.RecordRead(context.WithoutCancel(request.Context()), evidence); err != nil {
		telemetry.SetOutcome(toolCtx, telemetry.Failure, "read_recording_failed")
		reason := contextReason(err)
		if reason == "" {
			reason = "recording_failed"
		}
		gateway.logCallFailure(request.Context(), "MCP read failed", invocation.Name, readFailure{code: "read_recording_failed", stage: "read_recording", reason: reason})
		writeToolError(response, rpc.ID, "tool call could not be recorded")
		return
	}
	if !succeeded {
		writeToolError(response, rpc.ID, readFailureMessage(err))
		return
	}
	writeToolResult(response, rpc.ID, result)
}

func validRequestMetadata(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var metadata map[string]json.RawMessage
	return json.Unmarshal(raw, &metadata) == nil && metadata != nil
}

func callRejectionMessage(err error, fallback string) string {
	var rejection *CallRejection
	if errors.As(err, &rejection) && rejection.Message != "" {
		return rejection.Message
	}
	return fallback
}

func cloneInvocation(invocation Invocation) Invocation {
	invocation.Arguments = append(json.RawMessage(nil), invocation.Arguments...)
	invocation.Scope = invocation.Scope.Clone()
	return invocation
}

type mutationOutcome struct {
	result          json.RawMessage
	message         string
	durablyResolved bool
}

func (gateway *Gateway) callMutation(response http.ResponseWriter, request *http.Request, registration *grant, id json.RawMessage, capability Capability, invocation Invocation) {
	operationID, err := OperationIDArgument(invocation.Arguments)
	if err != nil {
		writeRPCError(response, id, -32602, "invalid tool arguments")
		return
	}
	invocation.OperationID = operationID
	if preparer, ok := capability.(ArgumentPreparer); ok {
		prepared, err := preparer.PrepareArguments(cloneInvocation(invocation))
		if err == nil {
			prepared, err = CanonicalJSON(prepared)
		}
		if err != nil {
			writeToolError(response, id, callRejectionMessage(err, "invalid tool arguments"))
			return
		}
		invocation.Arguments = prepared
	}
	gate := registration.gate.channel
	select {
	case gate <- struct{}{}:
	case <-request.Context().Done():
		return
	}

	if err := registration.ledger.Validate(request.Context()); err != nil {
		<-gate
		writeRPCError(response, id, -32001, "tool authorization is stale")
		return
	}
	if !gateway.grantLive(registration) {
		<-gate
		writeRPCError(response, id, -32001, "tool authorization is stale")
		return
	}
	if !registration.admit() {
		<-gate
		writeRPCError(response, id, -32001, "tool authorization is stale")
		return
	}
	// Preserve observability from the request without inheriting its cancellation.
	operationParent := trace.ContextWithSpanContext(registration.operationCtx, trace.SpanContextFromContext(request.Context()))
	operationParent = baggage.ContextWithBaggage(operationParent, baggage.FromContext(request.Context()))
	operationContext, cancelOperation := context.WithTimeout(operationParent, gateway.mutationOperationTimeout)
	operationContext, operation := startToolOperation(operationContext, invocation)
	telemetry.SetOutcome(operationContext, telemetry.Failure, "mutation_failed")
	handedOff := false
	finished := false
	finishOperation := func() {
		if finished {
			return
		}
		finished = true
		operationErr := operationContext.Err()
		observeToolError(operationContext, operationErr)
		operation.Finish(&operationErr)
	}
	finishCall := func(durablyResolved bool) {
		finishOperation()
		cancelOperation()
		registration.finishCall(durablyResolved)
		<-gate
	}
	defer func() {
		if !handedOff {
			finishOperation()
			cancelOperation()
		}
	}()
	if planner, ok := capability.(MutationPlanner); ok {
		invocation.Mutation, err = planner.PlanMutation(operationContext, cloneInvocation(invocation))
		if err != nil {
			observeToolError(operationContext, err)
			finishCall(true)
			writeToolError(response, id, callRejectionMessage(err, "mutation planning failed"))
			return
		}
	}
	mutation := MutationRequest{
		OperationID: operationID, ToolName: invocation.Name, Arguments: append(json.RawMessage(nil), invocation.Arguments...),
		Metadata: invocation.Mutation,
	}
	if admitter, ok := capability.(MutationAdmitter); ok {
		found := false
		if finder, ok := registration.ledger.(MutationFinder); ok {
			_, found, err = finder.FindMutation(operationContext, mutation)
			if err != nil {
				observeToolError(operationContext, err)
				finishCall(true)
				writeToolError(response, id, "mutation was not admitted")
				return
			}
		}
		if !found {
			if err := admitter.AdmitMutation(operationContext, cloneInvocation(invocation)); err != nil {
				observeToolError(operationContext, err)
				finishCall(true)
				writeToolError(response, id, callRejectionMessage(err, "mutation was not admitted"))
				return
			}
		}
	}
	reservation, err := registration.ledger.ReserveMutation(operationContext, mutation)
	if err != nil {
		observeToolError(operationContext, err)
		var rejection *MutationRejection
		provenNotAdmitted := errors.As(err, &rejection) && !IsOutcomeUnknown(err)
		finishCall(provenNotAdmitted)
		switch {
		case provenNotAdmitted && len(rejection.Result) != 0 && json.Valid(rejection.Result):
			writeToolResult(response, id, rejection.Result)
		case errors.Is(err, ErrMutationOperationConflict):
			writeToolError(response, id, "mutation operation identity conflict")
		case provenNotAdmitted && rejection.Message != "":
			writeToolError(response, id, rejection.Message)
		case errors.Is(err, ErrMutationAdmissionClosed):
			writeToolError(response, id, "mutation admission is closed")
		default:
			writeToolError(response, id, "mutation was not admitted")
		}
		return
	}
	current := MutationProvenance{AgentTurnID: registration.scope.AgentTurnID, ExecutionEpoch: registration.scope.ExecutionEpoch}
	switch reservation.State {
	case MutationSucceeded:
		if reservation.Provenance != current {
			restorer, ok := capability.(MutationReplayRestorer)
			if !ok {
				finishCall(true)
				writeToolError(response, id, "cached mutation replay failed")
				return
			}
			replayInvocation := cloneInvocation(invocation)
			replayInvocation.OperationID = reservation.ID
			// Retain the source operation's original arguments on replay,
			// including any rendered signature from reservation time.
			replayInvocation.Arguments = append(json.RawMessage(nil), reservation.Arguments...)
			replayInvocation.Mutation = reservation.Metadata
			replayErr := restorer.RestoreMutationReplay(operationContext, replayInvocation, cloneReservation(reservation))
			if replayErr == nil {
				replayErr = registration.ledger.AcknowledgeReplay(operationContext, reservation.ID, mutation)
			}
			if replayErr != nil {
				observeToolError(operationContext, replayErr)
				finishCall(true)
				writeToolError(response, id, "cached mutation replay failed")
				return
			}
		}
		// The recorded result is returned in the canonical form in which
		// the first call returned it, whatever form the ledger stores.
		cached, err := CanonicalJSON(reservation.Result)
		if len(reservation.Result) == 0 || err != nil {
			finishCall(true)
			writeToolError(response, id, "cached mutation result is unavailable")
			return
		}
		toolSucceeded(operationContext)
		finishCall(true)
		writeToolResult(response, id, cached)
		return
	case MutationFailed:
		if reservation.Provenance != current {
			if replayErr := registration.ledger.AcknowledgeReplay(operationContext, reservation.ID, mutation); replayErr != nil {
				observeToolError(operationContext, replayErr)
				finishCall(true)
				writeToolError(response, id, "cached mutation replay failed")
				return
			}
		}
		finishCall(true)
		writeToolError(response, id, cachedFailureMessage(capability, reservation.LastError))
		return
	case MutationUnknown, MutationReconciling, MutationInFlight:
		telemetry.SetOutcome(operationContext, telemetry.Failure, "mutation_unresolved")
		finishCall(true)
		writeToolError(response, id, "mutation outcome is unresolved")
		return
	case MutationReserved:
		invocation.OperationID = reservation.ID
		// Execute exactly what the reservation recorded. A reused RESERVED
		// mutation carries its original persisted arguments; the capability
		// may normalize them for execution.
		invocation.Arguments = append(json.RawMessage(nil), reservation.Arguments...)
		if restorer, ok := capability.(ReservedArgumentsRestorer); ok {
			invocation.Arguments = restorer.ReservedArguments(cloneInvocation(invocation), reservation.Arguments)
		}
	default:
		finishCall(true)
		writeToolError(response, id, "mutation state is invalid")
		return
	}

	outcome := make(chan mutationOutcome, 1)
	handedOff = true
	go func() {
		defer func() { <-gate }()
		defer cancelOperation()
		defer finishOperation()
		completed := gateway.executeMutation(operationContext, registration.ledger, capability, reservation, invocation)
		if completed.message == "" {
			toolSucceeded(operationContext)
		}
		// Publish telemetry before signalling drain completion, so provider
		// shutdown cannot race the last admitted operation's span/metrics.
		finishOperation()
		registration.finishCall(completed.durablyResolved)
		outcome <- completed
	}()
	select {
	case completed := <-outcome:
		if completed.message != "" {
			writeToolError(response, id, completed.message)
			return
		}
		writeToolResult(response, id, completed.result)
	case <-request.Context().Done():
		return
	}
}

func cloneReservation(reservation MutationReservation) MutationReservation {
	reservation.Arguments = append(json.RawMessage(nil), reservation.Arguments...)
	reservation.Result = append(json.RawMessage(nil), reservation.Result...)
	return reservation
}

func (registration *grant) admit() bool {
	registration.mutex.Lock()
	defer registration.mutex.Unlock()
	if registration.closed {
		return false
	}
	registration.admitted++
	return true
}

func (registration *grant) finishCall(durablyResolved bool) {
	registration.mutex.Lock()
	defer registration.mutex.Unlock()
	if !durablyResolved {
		registration.unresolved = true
	}
	registration.admitted--
	if registration.closed && registration.admitted == 0 {
		close(registration.drained)
	}
}

func (registration *grant) drainResult() error {
	registration.mutex.Lock()
	defer registration.mutex.Unlock()
	if registration.unresolved {
		return ErrMutationDrainUnresolved
	}
	return nil
}

func (gateway *Gateway) executeMutation(operationContext context.Context, ledger Ledger, capability Capability, reservation MutationReservation, invocation Invocation) mutationOutcome {
	if err := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
		return ledger.StartMutation(ctx, reservation.ID)
	}); err != nil {
		if failErr := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
			return ledger.FailMutation(ctx, reservation.ID, errors.New("mutation could not start"))
		}); failErr != nil {
			return mutationOutcome{message: "mutation durable state is unresolved"}
		}
		return mutationOutcome{message: "mutation could not start", durablyResolved: true}
	}
	if operationContext.Err() != nil {
		if markErr := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
			return ledger.MarkMutationUnknown(ctx, reservation.ID, errors.New("backend outcome is ambiguous"))
		}); markErr != nil {
			return mutationOutcome{message: "mutation durable state is unresolved"}
		}
		return mutationOutcome{message: "mutation outcome is unresolved", durablyResolved: true}
	}

	executionContext, cancelExecution := context.WithCancel(operationContext)
	watcherContext, cancelWatcher := context.WithCancel(executionContext)
	watcherDone := make(chan struct{})
	var watcherMutex sync.Mutex
	stoppingWatcher := false
	fenceLost := false
	go func() {
		defer close(watcherDone)
		ticker := time.NewTicker(gateway.mutationFenceCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watcherContext.Done():
				return
			case <-ticker.C:
				if err := ledger.Validate(watcherContext); err != nil {
					watcherMutex.Lock()
					if !stoppingWatcher {
						fenceLost = true
						cancelExecution()
					}
					watcherMutex.Unlock()
					return
				}
			}
		}
	}()

	result, err := capability.Execute(executionContext, invocation)
	watcherMutex.Lock()
	stoppingWatcher = true
	cancelWatcher()
	watcherMutex.Unlock()
	<-watcherDone
	operationCanceled := executionContext.Err() != nil
	cancelExecution()

	if operationCanceled || err != nil && (IsOutcomeUnknown(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		telemetry.SetOutcome(operationContext, telemetry.Failure, "mutation_unresolved")
		if errors.Is(err, context.DeadlineExceeded) {
			telemetry.SetOutcome(operationContext, telemetry.Timeout, "deadline_exceeded")
		} else if operationCanceled || errors.Is(err, context.Canceled) {
			telemetry.SetOutcome(operationContext, telemetry.Cancelled, "cancelled")
		}
		if fenceLost {
			telemetry.SetOutcome(operationContext, telemetry.Cancelled, "fence_lost")
		}
		if markErr := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
			return ledger.MarkMutationUnknown(ctx, reservation.ID, errors.New("backend outcome is ambiguous"))
		}); markErr != nil {
			return mutationOutcome{message: "mutation durable state is unresolved"}
		}
		return mutationOutcome{message: "mutation outcome is unresolved", durablyResolved: true}
	}
	if err != nil || len(result) == 0 || !json.Valid(result) {
		failure := safeMutationFailure(err)
		if err == nil {
			failure = failureInvalidResult
		}
		if failErr := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
			return ledger.FailMutation(ctx, reservation.ID, failure)
		}); failErr != nil {
			return mutationOutcome{message: "mutation durable state is unresolved"}
		}
		gateway.logMutationFailure(operationContext, invocation, reservation, failure)
		return mutationOutcome{message: failure.ToolMessage(), durablyResolved: true}
	}
	result, err = CanonicalJSON(result)
	if err != nil {
		if failErr := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
			return ledger.FailMutation(ctx, reservation.ID, failureInvalidResult)
		}); failErr != nil {
			return mutationOutcome{message: "mutation durable state is unresolved"}
		}
		gateway.logMutationFailure(operationContext, invocation, reservation, failureInvalidResult)
		return mutationOutcome{message: "mutation returned an invalid result", durablyResolved: true}
	}
	if err := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
		return ledger.CompleteMutation(ctx, reservation.ID, result)
	}); err != nil {
		if markErr := gateway.finalizeMutation(operationContext, func(ctx context.Context) error {
			return ledger.MarkMutationUnknown(ctx, reservation.ID, errors.New("mutation completion is uncertain"))
		}); markErr != nil {
			return mutationOutcome{message: "mutation durable state is unresolved"}
		}
		return mutationOutcome{message: "mutation outcome is unresolved", durablyResolved: true}
	}
	return mutationOutcome{result: result, durablyResolved: true}
}

func (gateway *Gateway) logMutationFailure(ctx context.Context, invocation Invocation, reservation MutationReservation, failure MutationFailure) {
	if gateway.logger == nil {
		return
	}
	fields := append(invocation.Scope.Correlation.ownerFields(),
		"agent_turn_id", invocation.Scope.AgentTurnID,
		"execution_epoch", invocation.Scope.ExecutionEpoch,
		"mutation_id", reservation.ID,
		"operation_id", reservation.OperationID,
		"tool_name", invocation.Name,
		"failure_code", failure.FailureCode(),
	)
	gateway.logger.WarnContext(ctx, "MCP mutation failed", append(fields, failure.FailureDetails()...)...)
}

func (gateway *Gateway) finalizeMutation(parent context.Context, operation func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(telemetry.CopyContext(context.WithoutCancel(gateway.lifecycle), parent), gateway.mutationFinalizationTimeout)
	defer cancel()
	return operation(ctx)
}

// OperationIDArgument returns the valid caller operation_id argument of a mutation request.
func OperationIDArgument(arguments json.RawMessage) (string, error) {
	var values map[string]json.RawMessage
	if json.Unmarshal(arguments, &values) != nil {
		return "", errors.New("invalid arguments")
	}
	var value string
	if json.Unmarshal(values["operation_id"], &value) != nil || !ValidOperationID(value) {
		return "", errors.New("missing argument")
	}
	return value, nil
}

// ValidOperationID reports whether value is a well-formed operation identity.
func ValidOperationID(value string) bool {
	if len(value) == 0 || len(value) > 128 || !asciiAlphaNumeric(value[0]) {
		return false
	}
	for index := 1; index < len(value); index++ {
		if !asciiAlphaNumeric(value[index]) && !strings.ContainsRune("-_.:", rune(value[index])) {
			return false
		}
	}
	return true
}

func asciiAlphaNumeric(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

// CanonicalJSON is the canonical encoding of a JSON value. The gateway
// reserves, persists, and executes canonical arguments, so a capability that
// prepares or compares arguments uses the same encoding.
func CanonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("invalid JSON")
	}
	return json.Marshal(value)
}

// jsonStringsWithoutNUL removes NUL from JSON string values without changing
// member names or numeric precision. The gateway uses it before validating and
// executing arguments, and before recording and returning successful reads.
// This keeps agent-visible values equal to evidence on every store, including
// PostgreSQL, whose jsonb cannot hold NUL. Callers validate JSON first when the
// no-NUL fast path would otherwise bypass decoding.
func jsonStringsWithoutNUL(raw json.RawMessage) (json.RawMessage, error) {
	if !bytes.Contains(raw, []byte(`\u0000`)) {
		return raw, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("invalid JSON")
	}
	return json.Marshal(stringsWithoutNUL(value))
}

// stringsWithoutNUL returns a decoded JSON value without the NUL characters
// of its string values.
func stringsWithoutNUL(value any) any {
	switch typed := value.(type) {
	case string:
		return strings.ReplaceAll(typed, "\x00", "")
	case []any:
		for index, item := range typed {
			typed[index] = stringsWithoutNUL(item)
		}
	case map[string]any:
		for name, item := range typed {
			typed[name] = stringsWithoutNUL(item)
		}
	}
	return value
}

func writeToolResult(response http.ResponseWriter, id json.RawMessage, result json.RawMessage) {
	writeRPCResult(response, id, map[string]any{
		"content": []map[string]string{{"type": "text", "text": string(result)}},
	})
}

func writeToolError(response http.ResponseWriter, id json.RawMessage, message string) {
	writeRPCResult(response, id, map[string]any{
		"content": []map[string]string{{"type": "text", "text": message}},
		"isError": true,
	})
}

func (gateway *Gateway) completeInitialization(response http.ResponseWriter, request *http.Request, registration *grant, rpc rpcRequest) {
	reason := ""
	switch {
	case len(rpc.ID) != 0:
		reason = "unexpected_request_id"
	case request.Header.Get("MCP-Protocol-Version") != ProtocolVersion:
		reason = "invalid_protocol_version"
	case !emptyParams(rpc.Params):
		reason = "invalid_parameters"
	}
	if reason != "" {
		gateway.logRequestRejected(request, "", "initialization", reason)
		http.Error(response, "MCP initialization is invalid", http.StatusBadRequest)
		return
	}
	registration.mutex.Lock()
	valid := registration.initializing
	if valid {
		registration.initializing = false
		registration.initialized = true
	}
	registration.mutex.Unlock()
	if !valid {
		gateway.logRequestRejected(request, "", "initialization", "not_initializing")
		http.Error(response, "MCP initialization is invalid", http.StatusBadRequest)
		return
	}
	response.WriteHeader(http.StatusAccepted)
}

func (gateway *Gateway) listTools(response http.ResponseWriter, request *http.Request, registration *grant, rpc rpcRequest) {
	if reason := readinessFailure(request, registration); reason != "" {
		gateway.logRequestRejected(request, "", "initialization", reason)
		http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
		return
	}
	if len(rpc.ID) == 0 {
		gateway.logRequestRejected(request, "", "request_validation", "missing_request_id")
		http.Error(response, "MCP client is not initialized", http.StatusBadRequest)
		return
	}
	var params struct {
		Cursor string `json:"cursor"`
	}
	if len(rpc.Params) != 0 {
		decoder := json.NewDecoder(strings.NewReader(string(rpc.Params)))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&params) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			gateway.logRequestRejected(request, "", "request_validation", "invalid_list_parameters")
			writeRPCError(response, rpc.ID, -32602, "invalid tools/list params")
			return
		}
	}
	writeRPCResult(response, rpc.ID, map[string]any{"tools": registration.tools})
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (gateway *Gateway) initialize(response http.ResponseWriter, request *http.Request, registration *grant, rpc rpcRequest) {
	if len(rpc.ID) == 0 || (request.Header.Get("MCP-Protocol-Version") != "" && request.Header.Get("MCP-Protocol-Version") != ProtocolVersion) {
		reason := "missing_request_id"
		if len(rpc.ID) != 0 {
			reason = "invalid_protocol_version"
		}
		gateway.logRequestRejected(request, "", "initialization", reason)
		writeRPCError(response, rpc.ID, -32600, "invalid initialize request")
		return
	}
	var params struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(rpc.Params)))
	decoder.DisallowUnknownFields()
	reason := ""
	switch {
	case decoder.Decode(&params) != nil || decoder.Decode(&struct{}{}) != io.EOF:
		reason = "invalid_parameters"
	case params.ProtocolVersion != ProtocolVersion:
		reason = "invalid_protocol_version"
	case params.Capabilities == nil:
		reason = "missing_capabilities"
	case params.ClientInfo.Name == "":
		reason = "missing_client_name"
	case params.ClientInfo.Version == "":
		reason = "missing_client_version"
	}
	if reason != "" {
		gateway.logRequestRejected(request, "", "initialization", reason)
		writeRPCError(response, rpc.ID, -32602, "invalid initialize params")
		return
	}
	registration.mutex.Lock()
	registration.initializing = true
	registration.initialized = false
	registration.mutex.Unlock()
	writeRPCResult(response, rpc.ID, map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{"tools": map[string]bool{"listChanged": false}},
		"serverInfo":      map[string]string{"name": "omnigrex", "version": "1.0.0"},
	})
}

func validRequestID(raw json.RawMessage) bool {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return false
	}
	switch id := value.(type) {
	case string:
		return true
	case json.Number:
		_, err := id.Int64()
		return err == nil
	default:
		return false
	}
}

func emptyParams(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var params map[string]json.RawMessage
	return json.Unmarshal(raw, &params) == nil && len(params) == 0
}

func (gateway *Gateway) authenticate(request *http.Request) (*grant, bool) {
	if len(request.Header.Values("Authorization")) != 1 {
		return nil, false
	}
	header := request.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || strings.Contains(header[len("Bearer "):], " ") || len(header) <= len("Bearer ") {
		return nil, false
	}
	hash := sha256.Sum256([]byte(header[len("Bearer "):]))
	gateway.mutex.RLock()
	registration := gateway.registrations[hash]
	gateway.mutex.RUnlock()
	if registration == nil || subtle.ConstantTimeCompare(hash[:], registration.tokenHash[:]) != 1 || !gateway.grantLive(registration) {
		return nil, false
	}
	return registration, true
}

func (gateway *Gateway) grantLive(registration *grant) bool {
	if registration == nil {
		return false
	}
	gateway.mutex.RLock()
	current := gateway.registrations[registration.tokenHash]
	gateway.mutex.RUnlock()
	if current != registration {
		return false
	}
	registration.mutex.Lock()
	defer registration.mutex.Unlock()
	return !registration.closed && gateway.now().Before(registration.expiresAt)
}

func parsedPath(endpointURL string) string {
	parsed, _ := url.Parse(endpointURL)
	if parsed.Path == "" {
		return "/"
	}
	return parsed.Path
}

func accepts(header, wanted string) bool {
	for value := range strings.SplitSeq(header, ",") {
		mediaType, parameters, err := mime.ParseMediaType(strings.TrimSpace(value))
		if err != nil || !strings.EqualFold(mediaType, wanted) {
			continue
		}
		quality := 1.0
		if text, present := parameters["q"]; present {
			quality, err = strconv.ParseFloat(text, 64)
			if err != nil {
				continue
			}
		}
		if quality > 0 && quality <= 1 {
			return true
		}
	}
	return false
}

func hasMediaType(header, wanted string) bool {
	mediaType, _, err := mime.ParseMediaType(header)
	return err == nil && strings.EqualFold(mediaType, wanted)
}

func writeRPCResult(response http.ResponseWriter, id json.RawMessage, result any) {
	writeRPCJSON(response, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func writeRPCError(response http.ResponseWriter, id json.RawMessage, code int, message string) {
	writeRPCJSON(response, map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func writeRPCJSON(response http.ResponseWriter, payload any) {
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(payload)
}
