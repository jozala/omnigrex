package scriptedagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/repoenvironment"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/workspace"
)

// runtimeImage is the exact image the scripted Runtime Profile binds. No
// image is ever pulled or run.
const runtimeImage = "registry.example/scripted-agent@sha256:5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c"

// RuntimeConfig binds the scripted Runtime to one target.
type RuntimeConfig struct {
	// Gateway is the MCP gateway that the registered endpoint URL names.
	Gateway http.Handler
	// Intents binds the intent vocabulary to the target's tools.
	Intents Binding
	// Profile resolves the Agent Profile of a launched Turn.
	Profile func(execution.Key) (string, error)
	// Cancelled, if set, reports whether the platform holds a cancellation
	// request for the Turn of key: the state that a real backend's
	// execution worker observes at its next lease heartbeat, which then
	// cancels the prompt's context. The heartbeat ticks in real time, so
	// the scripted runtime observes the same state before each intent
	// instead: in stepped time a stop reaches the live prompt
	// deterministically, at its next step.
	Cancelled func(context.Context, execution.Key) (bool, error)
}

// Runtime is the scripted Runtime Process backend below the real Launcher:
// Runtime Profile resolution, the execution engine and its processes, the
// workspace and its captures, retained state, and the agent adapter. It
// creates no process, file, or container.
//
// A scripted workspace has no files. Its committed history is a commit of
// the repository: the checkout revision it was prepared at, moved by each
// publication of the workspace that Publishing records, because a scripted
// agent never commits anything it does not publish. A capture seals the
// commit its workspace is at, and CaptureTreesEqual compares that commit
// with an observed revision: in the scenario repository every publication
// commit has a tree of its own, so equal trees are equal commits.
type Runtime struct {
	agent   *Agent
	config  RuntimeConfig
	profile runtimeprofile.Profile

	mutex    sync.Mutex
	captures map[execution.Key]execution.CaptureRef
	heads    map[execution.Key]string
	sealed   map[execution.CaptureRequest]string
	// live are the keys with a prompt in progress, stopped the keys whose
	// live prompt a stop ended, stoppedByTarget those of them that the
	// target stopped, and outlasting those whose script outlasts the
	// platform's cancellation (OutlastStop).
	live, stopped, stoppedByTarget, outlasting map[execution.Key]bool
	// built is the Runtime Profile contract of the latest Runtime Process
	// built for each Agent Turn, which its scripted Turn records.
	built map[string]runtimeprofile.Contract
	// environments are the Runtime Profiles derived from the runtime's
	// profile for repository environments (WithEnvironment), by binding.
	environments map[runtimeprofile.Binding]runtimeprofile.Profile
}

// Runtime returns the scripted Runtime backend of this agent for one target.
func (agent *Agent) Runtime(config RuntimeConfig) (*Runtime, error) {
	if config.Gateway == nil || config.Intents == nil || config.Profile == nil {
		return nil, errors.New("scriptedagent: the runtime needs a gateway, an intent binding, and a Profile resolver")
	}
	profile, err := runtimeprofile.NewPiV2(runtimeImage, runtimeprofile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		return nil, fmt.Errorf("scriptedagent: Runtime Profile: %w", err)
	}
	return &Runtime{
		agent: agent, config: config, profile: profile, captures: map[execution.Key]execution.CaptureRef{},
		heads: map[execution.Key]string{}, sealed: map[execution.CaptureRequest]string{}, live: map[execution.Key]bool{}, stopped: map[execution.Key]bool{}, stoppedByTarget: map[execution.Key]bool{},
		outlasting: map[execution.Key]bool{}, built: map[string]runtimeprofile.Contract{},
		environments: map[runtimeprofile.Binding]runtimeprofile.Profile{},
	}, nil
}

// Binding is the Runtime Profile binding of Agent Sessions on this runtime.
func (runtime *Runtime) Binding() runtimeprofile.Binding { return runtime.profile.Binding() }

// AdapterReference is the Launcher's agent adapter key of this runtime.
func (runtime *Runtime) AdapterReference() string {
	contract := runtime.profile.Contract()
	return contract.Name + "/" + contract.Version
}

// WithEnvironment returns the binding of the runtime's profile with a
// repository environment folded in (decision 0012), which ResolveBinding
// resolves from then on, as the platform records the contract of an
// environment's Runtime Profile.
func (runtime *Runtime) WithEnvironment(environment repoenvironment.Definition) (runtimeprofile.Binding, error) {
	derived, err := environment.Apply(runtime.profile)
	if err != nil {
		return runtimeprofile.Binding{}, fmt.Errorf("scriptedagent: repository environment Runtime Profile: %w", err)
	}
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	runtime.environments[derived.Binding()] = derived
	return derived.Binding(), nil
}

func (runtime *Runtime) ResolveBinding(binding runtimeprofile.Binding) (runtimeprofile.Profile, error) {
	if binding == runtime.Binding() {
		return runtime.profile, nil
	}
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if derived, found := runtime.environments[binding]; found {
		return derived, nil
	}
	return runtimeprofile.Profile{}, fmt.Errorf("scriptedagent: unknown Runtime Profile binding %#v", binding)
}

func (runtime *Runtime) CheckRequirements([]execution.Requirement) error { return nil }

func (runtime *Runtime) New(_ execution.Request, ledger execution.Ledger) (execution.Engine, error) {
	return engine{agent: runtime.agent, ledger: ledger}, nil
}

func (runtime *Runtime) WithParticipantStorageWriter(ctx context.Context, _ string, operation func(context.Context) error) error {
	return operation(ctx)
}

func (runtime *Runtime) Prepare(ctx context.Context, preparation workspace.Preparation) (execution.WorkspaceRef, error) {
	if err := preparation.Checkout.Fence(ctx, func(context.Context) error { return nil }); err != nil {
		return execution.WorkspaceRef{}, err
	}
	runtime.agent.mutex.Lock()
	runtime.agent.launches++
	runtime.agent.mutex.Unlock()
	revision := strings.ToLower(preparation.Checkout.Revision)
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	runtime.heads[preparation.Key] = revision
	return execution.WorkspaceRef{Key: preparation.Key, Seed: revision}, nil
}

func (runtime *Runtime) Capture(_ context.Context, request execution.CaptureRequest) (execution.CaptureRef, error) {
	ref := execution.CaptureRef{Request: request, SHA256: strings.Repeat("c", 64)}
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	runtime.captures[request.Workspace.Key] = ref
	runtime.sealed[request] = runtime.heads[request.Workspace.Key]
	return ref, nil
}

// CaptureTreesEqual reports whether the commit that ref sealed is the
// observed revision.
func (runtime *Runtime) CaptureTreesEqual(_ context.Context, ref execution.CaptureRef, observation workspace.PublicationObservation) (bool, error) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	head, found := runtime.sealed[ref.Request]
	if !found || head == "" {
		return false, errors.New("scriptedagent: no sealed workspace capture")
	}
	return head == strings.ToLower(observation.Revision), nil
}

// Publisher publishes a workspace's committed history, as the GitHub
// capability group's publish_changes does.
type Publisher interface {
	Publish(context.Context, workspace.Publication) (workspace.PublicationResult, error)
}

// Publishing returns publisher recording each successful publication as
// the committed history of the published workspace.
func (runtime *Runtime) Publishing(publisher Publisher) Publisher {
	return recordingPublisher{runtime: runtime, publisher: publisher}
}

type recordingPublisher struct {
	runtime   *Runtime
	publisher Publisher
}

func (recording recordingPublisher) Publish(ctx context.Context, publication workspace.Publication) (workspace.PublicationResult, error) {
	result, err := recording.publisher.Publish(ctx, publication)
	if err != nil {
		return result, err
	}
	recording.runtime.mutex.Lock()
	defer recording.runtime.mutex.Unlock()
	recording.runtime.heads[publication.Capture.Workspace.Key] = strings.ToLower(result.Head)
	return result, nil
}

func (runtime *Runtime) TerminalCapture(_ context.Context, key execution.Key) (execution.CaptureRef, error) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	ref, found := runtime.captures[key]
	if !found {
		return execution.CaptureRef{}, errors.New("scriptedagent: no terminal capture")
	}
	return ref, nil
}

func (runtime *Runtime) PrepareTurnPaths(context.Context, string, string, turnconfig.Configuration, workspace.WorkspaceFence) (map[string]string, error) {
	return map[string]string{}, nil
}

func (runtime *Runtime) CleanupTurnPaths(context.Context, string, string, workspace.WorkspaceFence) error {
	return nil
}

func (runtime *Runtime) Discard(context.Context, execution.WorkspaceRef, workspace.WorkspaceFence) error {
	return nil
}

func (runtime *Runtime) Ensure(context.Context, execution.StateRef) error  { return nil }
func (runtime *Runtime) Inspect(context.Context, execution.StateRef) error { return nil }
func (runtime *Runtime) Collect(context.Context, execution.StateRef) error { return nil }

func (runtime *Runtime) BuildProcess(profile runtimeprofile.Profile, key execution.Key, _ string, memoryBytes int64, _ map[string]string) (execution.Request, error) {
	runtime.mutex.Lock()
	runtime.built[key.AgentTurnID] = profile.Contract()
	runtime.mutex.Unlock()
	return execution.Request{Key: key, Image: profile.Contract().Image, MemoryBytes: memoryBytes, PIDsLimit: 64}, nil
}

// Configure returns the connection to the scripted agent of one launch.
func (runtime *Runtime) Configure(_ context.Context, preparation turnlaunch.Preparation) (agent.Connect, error) {
	return func(_ context.Context, identity agent.SessionIdentity) (agent.Connection, error) {
		return &connection{
			runtime: runtime, key: preparation.Key, endpoint: preparation.MCP, identity: identity, instructions: preparation.Inputs.Instructions,
		}, nil
	}, nil
}

// engine admits one scripted Runtime Process through the execution ledger,
// as a real backend does before it creates a resource.
type engine struct {
	agent  *Agent
	ledger execution.Ledger
}

func (engine engine) Create(ctx context.Context, spec execution.Request, _ io.Writer) (execution.Process, error) {
	if _, _, err := engine.ledger.ReserveExecution(ctx, spec.Key, strings.Repeat("d", 64)); err != nil {
		return nil, err
	}
	if err := engine.ledger.BeginExecutionPhase(ctx, spec.Key, execution.Main); err != nil {
		return nil, err
	}
	if err := engine.ledger.BindExecution(ctx, spec.Key, execution.Ref("scripted-"+spec.Key.AgentTurnID)); err != nil {
		return nil, err
	}
	return process{cleanupFailure: engine.agent.takeCleanupFailure()}, nil
}

func (engine) EnsureAbsent(context.Context) error { return nil }

// ObserveKeyExit observes the scripted process of key as exited: it never
// outlives its prompt.
func (runtime *Runtime) ObserveKeyExit(_ context.Context, key execution.Key) (execution.ExitObservation, error) {
	return execution.ExitObservation{Resource: execution.Ref("scripted-" + key.AgentTurnID), Exited: true}, nil
}

// EnsureKeyStopped stops the scripted Runtime Process of key: a live
// prompt of key performs none of its remaining intents and ends with
// ErrStopped. While Agent.FailRuntimeStops fails stops, it fails with
// ErrStopFailed and stops nothing.
func (runtime *Runtime) EnsureKeyStopped(_ context.Context, key execution.Key) error {
	if runtime.agent.failStop() {
		return ErrStopFailed
	}
	runtime.stop(key, true)
	return nil
}

// EnsureKeyAbsent removes the scripted Runtime Process of key, which stops
// it as EnsureKeyStopped does.
func (runtime *Runtime) EnsureKeyAbsent(_ context.Context, key execution.Key) error {
	runtime.stop(key, true)
	return nil
}

// StoppedByTarget reports whether the target, through EnsureKeyStopped or
// EnsureKeyAbsent, stopped a live prompt of the Agent Turn agentTurnID, as
// opposed to a stop from outside (StopLiveTurn) or a cleanup after the
// prompt ended.
func (runtime *Runtime) StoppedByTarget(agentTurnID string) bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	for key := range runtime.stoppedByTarget {
		if key.AgentTurnID == agentTurnID {
			return true
		}
	}
	return false
}

// stop stops the live prompt of key, if there is one and nothing stopped it
// yet, and records whether the target did.
func (runtime *Runtime) stop(key execution.Key, byTarget bool) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if !runtime.live[key] || runtime.stopped[key] {
		return
	}
	runtime.stopped[key] = true
	if byTarget {
		runtime.stoppedByTarget[key] = true
	}
}

func (runtime *Runtime) isStopped(key execution.Key) bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	return runtime.stopped[key]
}

// setLive marks key's prompt as in progress, whose script may outlast the
// platform's cancellation, or ended.
func (runtime *Runtime) setLive(key execution.Key, live, outlasting bool) {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if live {
		runtime.live[key] = true
		runtime.outlasting[key] = outlasting
	} else {
		delete(runtime.live, key)
		delete(runtime.outlasting, key)
	}
}

func (runtime *Runtime) isOutlasting(key execution.Key) bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	return runtime.outlasting[key]
}

// liveTurn is the context value through which a hook reaches the Runtime
// Process of the live Turn that runs it.
type liveTurn struct {
	runtime *Runtime
	key     execution.Key
}

type liveTurnKey struct{}

// StopLiveTurn stops the Runtime Process of the live Turn whose hook
// received ctx from outside the target, as an operator removing its
// container would: the prompt performs none of its remaining intents and
// ends with ErrStopped, and StoppedByTarget does not report it. Outside a
// hook's context it returns an error.
func StopLiveTurn(ctx context.Context) error {
	turn, ok := ctx.Value(liveTurnKey{}).(liveTurn)
	if !ok {
		return errors.New("scriptedagent: StopLiveTurn outside a hook of a live Turn")
	}
	turn.runtime.stop(turn.key, false)
	return nil
}

func (engine) Close() error { return nil }

// process is a Runtime Process that exists only as its lifecycle. Its
// cleanup failure, set by Agent.FailCleanup, fails its stop and removal.
type process struct{ cleanupFailure error }

func (process) Start(context.Context) error                       { return nil }
func (process) Transport() io.ReadWriteCloser                     { return transport{} }
func (process process) Stop(context.Context, time.Duration) error { return process.cleanupFailure }
func (process process) Remove(context.Context) error              { return process.cleanupFailure }
func (process) ObserveExit(context.Context) (execution.ExitObservation, error) {
	return execution.ExitObservation{}, nil
}

type transport struct{}

func (transport) Read([]byte) (int, error)    { return 0, io.EOF }
func (transport) Write(p []byte) (int, error) { return len(p), nil }
func (transport) Close() error                { return nil }

// sessionCapabilities are the Agent Session capabilities of the Pi v2
// Runtime Profile contract that the scripted runtime binds.
var sessionCapabilities = json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"` + runtimeprofile.PiStateContractVersion + `"}`)

// connection is the scripted agent of one launched Turn.
type connection struct {
	runtime  *Runtime
	key      execution.Key
	endpoint agent.MCPEndpoint
	identity agent.SessionIdentity
	// instructions are the composed instructions that the launch configured.
	instructions string
	nextID       int
	// events is the context of the Agent Events of the live Turn.
	events agentevent.Context
}

func (connection *connection) Prepare(context.Context) (agent.Ready, error) {
	return agent.Ready{RuntimeSessionID: connection.identity.RuntimeSessionID, Capabilities: sessionCapabilities}, nil
}

func (connection *connection) PreparedSessionID() string { return connection.identity.RuntimeSessionID }

func (connection *connection) Replay(_ context.Context, cursor agent.HistoryCursor, _ agentevent.Sink) (agent.HistoryCursor, error) {
	return cursor, nil
}

func (connection *connection) SetAgentEventContext(events agentevent.Context) {
	connection.events = events
}

// report gives events to sink as those of the Turn that the connection runs now.
func (connection *connection) report(ctx context.Context, sink agentevent.Sink, events []agentevent.AgentEvent) error {
	owner := connection.events
	for _, event := range events {
		event.WorkflowID, event.RetryOfTurnID, event.AssignmentID, event.AgentSessionID = owner.WorkflowID, owner.RetryOfTurnID, owner.AssignmentID, owner.AgentSessionID
		event.TurnID, event.ExecutionEpoch, event.ControlRevision = owner.TurnID, owner.ExecutionEpoch, owner.ControlRevision
		event.ObservedAt = time.Now().UTC()
		if err := sink.Emit(ctx, event); err != nil {
			return err
		}
	}
	return nil
}

// Cancel stops the live prompt, as a real backend aborts it: it performs
// none of its remaining intents, unless its script outlasts the stop
// (OutlastStop).
func (connection *connection) Cancel(context.Context) error {
	if connection.runtime.isOutlasting(connection.key) {
		return nil
	}
	connection.runtime.stop(connection.key, false)
	return nil
}
func (connection *connection) Close() error { return nil }

// Prompt performs the next script of the Turn's Agent Profile and completes,
// unless the Turn's Runtime Process is stopped while it is live.
func (connection *connection) Prompt(ctx context.Context, prompt string, sink agentevent.Sink) (agent.Outcome, error) {
	scripted := connection.runtime.agent
	profile, err := connection.runtime.config.Profile(connection.key)
	if err != nil {
		return agent.Outcome{Status: agent.Unknown}, scripted.fail(fmt.Errorf("scriptedagent: Profile of Turn %s: %w", connection.key.AgentTurnID, err))
	}
	intents, found := scripted.next(profile)
	if !found {
		return agent.Outcome{Status: agent.Unknown}, scripted.fail(fmt.Errorf("scriptedagent: no script queued for Profile %q", profile))
	}
	if err := connection.initialize(ctx); err != nil {
		return agent.Outcome{Status: agent.Unknown}, scripted.fail(err)
	}
	connection.runtime.mutex.Lock()
	turn := Turn{Profile: profile, Prompt: prompt, Instructions: connection.instructions}
	if contract, built := connection.runtime.built[connection.key.AgentTurnID]; built {
		turn.Runtime = &contract
	}
	checkout := connection.runtime.heads[connection.key]
	connection.runtime.mutex.Unlock()
	scripted.recordTurn(turn, checkout)
	outlasting := intents[0].Kind == KindOutlastStop
	if outlasting {
		intents = intents[1:]
	}
	connection.runtime.setLive(connection.key, true, outlasting)
	defer connection.runtime.setLive(connection.key, false, false)
	hookContext := context.WithValue(ctx, liveTurnKey{}, liveTurn{runtime: connection.runtime, key: connection.key})
	for _, intent := range intents {
		if connection.runtime.isStopped(connection.key) {
			return agent.Outcome{Admitted: true, Status: agent.Unknown}, ErrStopped
		}
		if err := connection.cancellation(ctx, outlasting); err != nil {
			// A real backend whose prompt context is cancelled aborts the
			// prompt and issues no further call.
			connection.runtime.stop(connection.key, false)
			return agent.Outcome{Admitted: true, Status: agent.Aborted}, err
		}
		if ending, found := endings[intent.Kind]; found {
			return agent.Outcome{Admitted: true, Status: agent.Unknown}, ending
		}
		if intent.Kind == KindExhaustStepBudget {
			observation, err := exhaustedStepBudget(intent.Steps)
			if err != nil {
				return agent.Outcome{Admitted: true, Status: agent.Unknown}, scripted.fail(err)
			}
			return agent.Outcome{Admitted: true, Status: agent.Completed, StepBudget: &observation}, nil
		}
		if intent.Kind == KindHook {
			if err := intent.Action(hookContext); err != nil {
				return agent.Outcome{Admitted: true, Status: agent.Unknown}, scripted.fail(fmt.Errorf("scriptedagent: hook: %w", err))
			}
			continue
		}
		if intent.Kind == KindReport || intent.Kind == KindModelCall {
			events := intent.Events
			if intent.Kind == KindModelCall {
				events = []agentevent.AgentEvent{{Kind: "model_usage", Metadata: agentevent.OperationalMetadata{Status: "running", ModelUsage: &intent.Usage}}}
			}
			if err := connection.report(ctx, sink, events); err != nil {
				return agent.Outcome{Admitted: true, Status: agent.Unknown}, scripted.fail(fmt.Errorf("scriptedagent: report: %w", err))
			}
			continue
		}
		if intent.Compose != nil {
			// A composed Finish declares what it composes now, after the
			// intents before it ran.
			intent.Outcome, intent.Summary, intent.Output = intent.Compose()
			intent.Compose = nil
		}
		calls, err := connection.runtime.config.Intents(turn, intent)
		if err != nil {
			return agent.Outcome{Admitted: true, Status: agent.Unknown}, scripted.fail(fmt.Errorf("scriptedagent: bind %s intent: %w", intent.Kind, err))
		}
		for _, call := range calls {
			status, text, err := connection.call(ctx, call)
			if err != nil {
				return agent.Outcome{Admitted: true, Status: agent.Unknown}, scripted.fail(err)
			}
			scripted.record(Call{Profile: profile, Tool: call.Name, Status: status}, text)
		}
	}
	return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
}

// cancellation is the reason the live prompt must abort before its next
// intent: its context is done, or the platform holds a cancellation
// request for its Turn (RuntimeConfig.Cancelled) and its script does not
// outlast it.
func (connection *connection) cancellation(ctx context.Context, outlasting bool) error {
	if ctx.Err() != nil {
		return ErrCancelled
	}
	probe := connection.runtime.config.Cancelled
	if probe == nil || outlasting {
		return nil
	}
	cancelled, err := probe(ctx, connection.key)
	if err != nil {
		return connection.runtime.agent.fail(fmt.Errorf("scriptedagent: read the cancellation of Turn %s: %w", connection.key.AgentTurnID, err))
	}
	if cancelled {
		return ErrCancelled
	}
	return nil
}

func (connection *connection) initialize(ctx context.Context) error {
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + mcp.ProtocolVersion +
		`","capabilities":{},"clientInfo":{"name":"scripted-agent","version":"1"}}}`
	if status, body := connection.rpc(ctx, "", []byte(initialize)); status != http.StatusOK {
		return fmt.Errorf("scriptedagent: MCP initialize answered %d: %s", status, body)
	}
	initialized := `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`
	if status, body := connection.rpc(ctx, mcp.ProtocolVersion, []byte(initialized)); status != http.StatusAccepted && status != http.StatusOK {
		return fmt.Errorf("scriptedagent: MCP initialized notification answered %d: %s", status, body)
	}
	connection.nextID = 1
	return nil
}

// call issues one tool call. A JSON-RPC error is Rejected, a tool result is
// Succeeded or ToolError, and an HTTP failure without an MCP answer, such as
// a refused credential, is Unanswered.
func (connection *connection) call(ctx context.Context, call ToolCall) (Status, string, error) {
	connection.nextID++
	params, err := json.Marshal(map[string]any{"name": call.Name, "arguments": call.Arguments})
	if err != nil {
		return "", "", fmt.Errorf("scriptedagent: encode %s arguments: %w", call.Name, err)
	}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, connection.nextID, params)
	status, answer := connection.rpc(ctx, mcp.ProtocolVersion, []byte(body))
	if status != http.StatusOK {
		return Unanswered, "", nil
	}
	var payload struct {
		Result *struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(answer, &payload); err != nil || (payload.Result == nil) == (payload.Error == nil) {
		return "", "", fmt.Errorf("scriptedagent: %s answered an invalid JSON-RPC response: %s", call.Name, answer)
	}
	if payload.Error != nil {
		return Rejected, payload.Error.Message, nil
	}
	var texts []string
	for _, content := range payload.Result.Content {
		texts = append(texts, content.Text)
	}
	if payload.Result.IsError {
		// The extension of the Agent Image shows an agent only such a refusal.
		if len(texts) != 1 || texts[0] == "" || len(texts[0]) > mcp.MaxToolMessageLength || strings.ContainsFunc(texts[0], unicode.IsControl) {
			return "", "", fmt.Errorf("scriptedagent: %s was refused with texts that no agent can read: %q", call.Name, texts)
		}
		return ToolError, texts[0], nil
	}
	return Succeeded, strings.Join(texts, "\n"), nil
}

// rpc posts one JSON-RPC message to the gateway with the endpoint's headers.
func (connection *connection) rpc(ctx context.Context, protocol string, body []byte) (int, []byte) {
	request := httptest.NewRequest(http.MethodPost, connection.endpoint.URL, bytes.NewReader(body)).WithContext(ctx)
	for _, header := range connection.endpoint.Headers {
		request.Header.Set(header.Name, header.Value)
	}
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	if protocol != "" {
		request.Header.Set("MCP-Protocol-Version", protocol)
	}
	response := httptest.NewRecorder()
	connection.runtime.config.Gateway.ServeHTTP(response, request)
	return response.Code, response.Body.Bytes()
}

// exhaustedStepBudget is the step budget observation of a Turn that used up
// its budget of steps model iterations, the last one the forced summary.
func exhaustedStepBudget(steps uint32) (agentevent.StepBudgetObservation, error) {
	limit, err := stepbudget.Parse(strconv.FormatUint(uint64(steps), 10))
	if err != nil {
		return agentevent.StepBudgetObservation{}, fmt.Errorf("scriptedagent: step budget %d: %w", steps, err)
	}
	observation := agentevent.StepBudgetObservation{Limit: limit, Used: uint64(steps), Responses: uint64(steps), Summary: true, Stopped: true, Complete: true}
	if !observation.Valid() {
		return agentevent.StepBudgetObservation{}, fmt.Errorf("scriptedagent: invalid exhausted step budget observation %+v", observation)
	}
	return observation, nil
}
