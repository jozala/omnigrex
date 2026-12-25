// Package pi owns Pi's correlated JSONL protocol, never Workflow policy.
package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

const maxRecordBytes = 1 << 20
const queueCapacity = 128
const maxRequests = 32

type Options struct {
	StepBudget        *stepbudget.Limit
	EventContext      agentevent.Context
	Logger            *slog.Logger
	ExpectedSessionID string
	RequestTimeout    time.Duration
	StartupTimeout    time.Duration
	// DeferStartupCompletion leaves the readiness observation open until the
	// durable Session coordinator completes its fence and binding checks.
	DeferStartupCompletion bool
	PromptTimeout          time.Duration
	// CallerDeadlineOnly requires a finite caller budget instead of imposing
	// the standalone protocol probe's adapter timeout.
	CallerDeadlineOnly  bool
	CancellationTimeout time.Duration
	CloseTimeout        time.Duration
	Selection           *agent.ModelSelection
	RequireMCP          bool
	RequirePersistence  bool
}

type connection struct {
	transport       io.ReadWriteCloser
	options         Options
	mu              sync.Mutex
	nextID          uint64
	pending         map[string]*pendingRequest
	active          *turn
	cancelling      int
	ready           bool
	startupPending  bool
	startupRPCReady bool
	startupStarted  time.Time
	startupDeadline time.Time
	sessionID       string
	persistedReady  *agent.Ready
	replaying       bool
	failure         error
	done            chan struct{}
	writes          chan writeJob
	closeOnce       sync.Once
	closed          chan struct{}
	closeErr        error
	// One optional delivery across the entire connection lifetime, including
	// later prompts if a sink ignores cancellation. Never reset on prompt exit.
	temporaryDelivery atomic.Bool
}

type pendingRequest struct {
	command string
	result  chan response
}
type response struct {
	acknowledged bool
	success      bool
	data         json.RawMessage
}
type writeJob struct {
	content []byte
	done    chan error
}
type turn struct {
	budget                *stepbudget.Observation
	budgetSummary         string
	events                chan agentevent.AgentEvent
	observations          chan agentevent.AgentEvent
	temporaryObservations chan agentevent.AgentEvent
	settled               chan struct{}
	settledOK             bool
	lastReason            string
	lastFailure           string
	lastGeneration        string
	lastDiagnostic        *agent.ProviderDiagnostic
	lastLoggedAttempt     string
	outcome               agent.Outcome
	retryBackoff          bool
	cancelRequested       bool
	retryCancelled        bool
	compactionFailed      bool
	compactionAborted     bool
	usageDropped          bool
}

// Connect starts reading immediately, including events emitted before a waiter.
// No raw protocol objects, messages, provider errors, or stderr escape the adapter.
func Connect(transport io.ReadWriteCloser, options Options) agent.Connection {
	if options.StepBudget != nil {
		copy := *options.StepBudget
		options.StepBudget = &copy
	}
	if options.Selection != nil {
		selection := *options.Selection
		options.Selection = &selection
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.RequestTimeout <= 0 {
		options.RequestTimeout = 30 * time.Second
	}
	if options.StartupTimeout <= 0 {
		options.StartupTimeout = 10 * time.Minute
	}
	if options.PromptTimeout <= 0 {
		options.PromptTimeout = 5 * time.Minute
	}
	if options.CancellationTimeout <= 0 {
		options.CancellationTimeout = 2 * time.Second
	}
	if options.CloseTimeout <= 0 {
		options.CloseTimeout = 2 * time.Second
	}
	started := time.Now()
	c := &connection{transport: transport, options: options, pending: make(map[string]*pendingRequest), done: make(chan struct{}), writes: make(chan writeJob, maxRequests), closed: make(chan struct{}), startupPending: true, startupStarted: started, startupDeadline: started.Add(options.StartupTimeout)}
	options.Logger.Info("Pi startup readiness started", "agent_turn_id", options.EventContext.TurnID, "agent_session_id", options.EventContext.AgentSessionID, "startup_budget", options.StartupTimeout)
	go c.read()
	go c.write()
	return c
}

func (c *connection) Prepare(ctx context.Context) (agent.Ready, error) {
	c.mu.Lock()
	initial := c.startupPending && !c.startupRPCReady
	preparingStartup := c.startupPending
	c.mu.Unlock()
	if preparingStartup {
		var cancel context.CancelFunc
		ctx, cancel = c.startupContext(ctx)
		defer cancel()
	}
	c.mu.Lock()
	if c.active != nil || c.replaying || c.cancelling != 0 && (c.options.Selection != nil || c.options.RequireMCP) {
		c.mu.Unlock()
		return agent.Ready{}, agent.ErrBusy
	}
	c.ready = false
	c.cancelling++ // Hold the prompt barrier through checked preparation.
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.cancelling--; c.mu.Unlock() }()
	var result response
	var err error
	if initial {
		result, err = c.exchange(ctx, "get_state", nil)
	} else {
		result, err = c.request(ctx, "get_state", nil)
	}
	if err != nil {
		if initial {
			err = c.startupError(err)
			c.fail(err)
		}
		return agent.Ready{}, err
	}
	var state struct {
		SessionID  string `json:"sessionId"`
		Streaming  *bool  `json:"isStreaming"`
		Compacting bool   `json:"isCompacting"`
		Pending    int    `json:"pendingMessageCount"`
	}
	if json.Unmarshal(result.data, &state) != nil || state.SessionID == "" || len(state.SessionID) > 128 || state.Streaming == nil {
		c.fail(agent.ErrProtocol)
		return agent.Ready{}, agent.ErrProtocol
	}
	if c.options.ExpectedSessionID != "" && state.SessionID != c.options.ExpectedSessionID {
		c.fail(agent.ErrSession)
		return agent.Ready{}, agent.ErrSession
	}
	if err := ctx.Err(); err != nil {
		if preparingStartup {
			err = c.startupError(err)
			c.fail(err)
		}
		return agent.Ready{}, err
	}
	if initial {
		c.mu.Lock()
		c.startupRPCReady = true
		c.mu.Unlock()
	}
	if *state.Streaming || state.Compacting || state.Pending != 0 {
		return agent.Ready{}, agent.ErrBusy
	}
	if err := c.configure(ctx); err != nil {
		if preparingStartup {
			err = c.startupError(err)
			c.fail(err)
		}
		return agent.Ready{}, err
	}
	if err := ctx.Err(); err != nil {
		if preparingStartup {
			err = c.startupError(err)
			c.fail(err)
		}
		return agent.Ready{}, err
	}
	c.mu.Lock()
	if c.failure != nil {
		err := c.failure
		c.mu.Unlock()
		return agent.Ready{}, err
	}
	if c.options.RequirePersistence && (c.persistedReady == nil || c.persistedReady.RuntimeSessionID != state.SessionID) {
		c.mu.Unlock()
		if preparingStartup {
			c.fail(agent.ErrSession)
		}
		return agent.Ready{}, agent.ErrSession
	}
	c.ready = true
	c.sessionID = state.SessionID
	ready := agent.Ready{RuntimeSessionID: state.SessionID}
	if c.persistedReady != nil {
		ready = *c.persistedReady
	}
	c.mu.Unlock()
	if preparingStartup && !c.options.DeferStartupCompletion {
		c.finishStartup(nil)
	}
	return ready, nil
}

// CompletePreparation records the result of both protocol and durable Session
// preparation. Only the first completion is emitted, including failure paths
// already reported by the reader or initial configuration delivery.
func (c *connection) CompletePreparation(err error) error {
	if err != nil {
		err = c.startupError(err)
	}
	c.finishStartup(err)
	return err
}

// One deadline is established at attachment, before the initial frame is sent.
// Caller deadlines may shorten it, but repeated Prepare calls never reset it.
func (c *connection) startupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithDeadline(ctx, c.startupDeadline)
}

// PreparationDeadline lets neutral coordination retain the same startup
// ceiling through durable fencing and binding after protocol preparation.
// An already initialized connection has only its ordinary caller budget.
func (c *connection) PreparationDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.startupPending {
		return time.Time{}
	}
	return c.startupDeadline
}

func (c *connection) startupError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) && !time.Now().Before(c.startupDeadline) {
		return fmt.Errorf("Pi startup readiness deadline exceeded: %w", err)
	}
	return err
}

func (c *connection) finishStartup(err error) {
	c.mu.Lock()
	if !c.startupPending {
		c.mu.Unlock()
		return
	}
	c.startupPending = false
	duration := time.Since(c.startupStarted)
	owner, budget := c.options.EventContext, c.options.StartupTimeout
	c.mu.Unlock()
	outcome := "ready"
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			outcome = "timeout"
		case errors.Is(err, ErrConfiguration), errors.Is(err, agent.ErrSession), errors.Is(err, agent.ErrProtocol):
			outcome = "configuration_failure"
		case errors.Is(err, agent.ErrRuntime):
			outcome = "runtime_rejection"
		case errors.Is(err, context.Canceled):
			outcome = "cancelled"
		case errors.Is(err, agent.ErrTransport):
			outcome = "transport_failure"
		default:
			outcome = "preparation_failure"
		}
	}
	c.options.Logger.Info("Pi startup readiness completed", "agent_turn_id", owner.TurnID, "agent_session_id", owner.AgentSessionID, "startup_budget", budget, "duration", duration, "outcome", outcome)
}

func (c *connection) SetAgentEventContext(owner agentevent.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.options.EventContext = owner
}

func (c *connection) PreparedSessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready || c.failure != nil {
		return ""
	}
	return c.sessionID
}

func (c *connection) Prompt(ctx context.Context, text string, sink agentevent.Sink) (outcome agent.Outcome, err error) {
	if c.options.CallerDeadlineOnly {
		if _, bounded := ctx.Deadline(); !bounded {
			return agent.Outcome{Status: agent.Rejected}, agent.ErrDeadlineRequired
		}
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.options.PromptTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return agent.Outcome{Status: agent.Rejected}, err
	}
	c.mu.Lock()
	if c.failure != nil {
		err = c.failure
	} else if !c.ready {
		err = agent.ErrNotReady
	} else if c.active != nil || c.cancelling != 0 {
		err = agent.ErrBusy
	}
	if err != nil {
		c.mu.Unlock()
		return agent.Outcome{Status: agent.Rejected}, err
	}
	t := &turn{events: make(chan agentevent.AgentEvent, queueCapacity), observations: make(chan agentevent.AgentEvent, 1), temporaryObservations: make(chan agentevent.AgentEvent, 1), settled: make(chan struct{})}
	if c.options.StepBudget != nil {
		t.budget = &stepbudget.Observation{Limit: *c.options.StepBudget}
	}
	c.active = t
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if t.budget != nil {
			copy := *t.budget
			outcome.StepBudget = &copy
			outcome.BudgetSummary = t.budgetSummary
		}
	}()
	defer func() { c.mu.Lock(); c.active = nil; c.mu.Unlock() }()
	if sink == nil {
		sink = agentevent.NoopSink{}
	}
	// Critical and budget sink delivery remains serial. Optional filesystem
	// delivery is independently single-flight and never waits on this emitter.
	// Neither path blocks the RPC reader or command correlation.
	emitJobs := make(chan agentevent.AgentEvent)
	emitResults := make(chan error, 1)
	emitCtx, stopEmitter := context.WithCancel(ctx)
	defer stopEmitter()
	emitterStopped := make(chan struct{})
	go func() {
		defer close(emitterStopped)
		for {
			select {
			case event := <-emitJobs:
				emitResults <- sink.Emit(emitCtx, event)
			case <-emitCtx.Done():
				return
			}
		}
	}()
	emit := func(event agentevent.AgentEvent) error {
		done := c.done
		for {
			select {
			case emitJobs <- event:
				goto sent
			case <-ctx.Done():
				return ctx.Err()
			case <-done:
				select {
				case <-t.settled:
					done = nil
				default:
					return c.failureValue()
				}
			}
		}
	sent:
		for {
			select {
			case err := <-emitResults:
				if err != nil {
					return agent.ErrBackpressure
				}
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-done:
				select {
				case <-t.settled:
					done = nil
				default:
					return c.failureValue()
				}
			}
		}
	}

	// A Turn that is cancelled, or that fails, keeps what its calls used until
	// then: event is the one whose delivery that interrupted, and the runtime
	// reports the call that it aborts after the last delivery.
	var event agentevent.AgentEvent
	defer func() {
		stopEmitter()
		c.deliverRemainingUsage(ctx, sink, t, event, emitterStopped)
	}()

	// Pi may summarize retained context before acknowledging admission. The
	// existing Turn deadline, not the ordinary command timeout, bounds this work.
	result, err := c.exchange(ctx, "prompt", map[string]string{"message": text})
	var tooLarge recordTooLargeError
	if errors.As(err, &tooLarge) {
		// Nothing was sent, so the runtime holds no work to cancel and the
		// connection stays usable; the error names the sizes, so the Human
		// Handoff that ends the Turn says why.
		return agent.Outcome{Status: agent.Rejected, FailureClass: "prompt_too_large"}, fmt.Errorf("the prompt is too large for the agent runtime: %w", err)
	}
	if err != nil {
		if result.acknowledged && errors.Is(err, agent.ErrRuntime) {
			return agent.Outcome{Status: agent.Rejected, FailureClass: "runtime_rejection"}, err
		}
		return c.interrupted(ctx, false, err)
	}
	var admission struct {
		Disposition string `json:"disposition"`
	}
	if json.Unmarshal(result.data, &admission) != nil || admission.Disposition != "started" {
		c.fail(agent.ErrProtocol)
		return agent.Outcome{Status: agent.Unknown, FailureClass: "protocol_failure"}, agent.ErrProtocol
	}
	if err := emit(c.event("prompt_admitted", "running", "")); err != nil {
		return c.interrupted(ctx, true, err)
	}
	for {
		// Drain queued observations before considering EOF or settlement.
		event = agentevent.AgentEvent{}
		select {
		case event = <-t.events:
		default:
			select {
			case event = <-t.events:
			case event = <-t.observations:
			case event = <-t.temporaryObservations:
				c.deliverTemporary(emitCtx, sink, event)
				continue
			case <-c.done:
				// Settlement enqueues the terminal event before closing its signal.
				// Continue through that event so neither EOF nor a queue-empty race
				// can return an outcome while discarding terminal diagnostics.
				select {
				case <-t.settled:
					continue
				default:
				}
				return agent.Outcome{Admitted: true, Status: agent.Unknown, FailureClass: failureClass(c.failureValue())}, c.failureValue()
			case <-ctx.Done():
				return c.interrupted(ctx, true, ctx.Err())
			}
		}
		if err := emit(event); err != nil {
			return c.interrupted(ctx, true, err)
		}
		if event.Kind == "prompt_settled" {
			c.mu.Lock()
			outcome = t.outcome
			c.mu.Unlock()
			return outcome, nil
		}
	}
}

// deliverRemainingUsage delivers the usage of last and of the events of t that
// were not delivered. After an ordinary settlement there are none, and last is
// the settlement, which has no usage. It keeps the delivery serial: it starts once
// emitterStopped says that the last ordinary one returned. A sink that ignores
// its context delays the end of the prompt by no more than the time of a
// cancellation.
func (c *connection) deliverRemainingUsage(ctx context.Context, sink agentevent.Sink, t *turn, last agentevent.AgentEvent, emitterStopped <-chan struct{}) {
	var remaining []agentevent.AgentEvent
	for queued := true; queued; {
		if last.Metadata.ModelUsage != nil {
			remaining = append(remaining, last)
		}
		select {
		case last = <-t.events:
		default:
			queued = false
		}
	}
	if len(remaining) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.options.CancellationTimeout)
	defer cancel()
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		select {
		case <-emitterStopped:
		case <-ctx.Done():
			return
		}
		for _, event := range remaining {
			if ctx.Err() == nil {
				_ = sink.Emit(ctx, event)
			}
		}
	}()
	select {
	case <-delivered:
	case <-ctx.Done():
	}
}

// Optional filesystem delivery has no acknowledgement or settlement authority.
// A sink may ignore its cancelled context: retain the slot until it really
// returns, so stalled callbacks cannot accumulate across prompts. Critical
// delivery may run concurrently and keeps its existing failure semantics.
func (c *connection) deliverTemporary(ctx context.Context, sink agentevent.Sink, event agentevent.AgentEvent) {
	if ctx.Err() != nil || !c.temporaryDelivery.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.temporaryDelivery.Store(false)
		if ctx.Err() == nil {
			_ = sink.Emit(ctx, event)
		}
	}()
}

func (c *connection) interrupted(ctx context.Context, admitted bool, cause error) (agent.Outcome, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.options.CancellationTimeout)
	defer cancel()
	_ = c.Cancel(cleanup)
	// The timed-out caller cannot reuse this transport to overlap unknown work.
	c.fail(cause)
	return agent.Outcome{Admitted: admitted, Status: agent.Unknown, FailureClass: failureClass(cause)}, cause
}

func (c *connection) Cancel(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.options.CancellationTimeout)
	defer cancel()
	c.mu.Lock()
	active := c.active
	if active == nil {
		c.mu.Unlock()
		return nil
	}
	c.cancelling++
	active.cancelRequested = true
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.cancelling--; c.mu.Unlock() }()
	_, err := c.request(ctx, "abort", nil)
	if err != nil {
		c.fail(err)
		return err
	}
	select {
	case <-active.settled:
		return nil
	case <-ctx.Done():
		select {
		case <-active.settled:
			return nil
		default:
		}
		return ctx.Err()
	case <-c.done:
		select {
		case <-active.settled:
			return nil
		default:
		}
		return c.failureValue()
	}
}

func (c *connection) Close() error {
	c.fail(agent.ErrTransport)
	select {
	case <-c.closed:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.closeErr
	case <-time.After(c.options.CloseTimeout):
		return agent.ErrCleanup
	}
}

func (c *connection) request(ctx context.Context, command string, fields map[string]string) (result response, failure error) {
	ctx, cancel := context.WithTimeout(ctx, c.options.RequestTimeout)
	defer cancel()
	return c.exchange(ctx, command, fields)
}

func (c *connection) exchange(ctx context.Context, command string, fields map[string]string) (result response, failure error) {
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	c.mu.Lock()
	if c.failure != nil {
		err := c.failure
		c.mu.Unlock()
		return response{}, err
	}
	if len(c.pending) >= maxRequests {
		c.mu.Unlock()
		return response{}, agent.ErrBackpressure
	}
	c.nextID++
	id := fmt.Sprintf("omnigrex-%d", c.nextID)
	pending := &pendingRequest{command: command, result: make(chan response, 1)}
	c.pending[id] = pending
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	// Correlated responses are authoritative even if the transport reports EOF
	// or its write acknowledgement arrives later than the peer's response.
	defer func() {
		if failure != nil {
			select {
			case result = <-pending.result:
				failure = nil
				if !result.success {
					failure = agent.ErrRuntime
				}
			default:
			}
		}
	}()
	record := map[string]string{"id": id, "type": command}
	for key, value := range fields {
		record[key] = value
	}
	content, _ := json.Marshal(record)
	if len(content) > maxRecordBytes {
		return response{}, recordTooLargeError{command: command, size: len(content)}
	}
	job := writeJob{content: append(content, '\n'), done: make(chan error, 1)}
	select {
	case c.writes <- job:
	case <-ctx.Done():
		return response{}, ctx.Err()
	case <-c.done:
		return response{}, c.failureValue()
	}
	return c.awaitResponse(ctx, pending, job.done)
}

// recordTooLargeError reports a command record over maxRecordBytes, which
// is never sent: the runtime would reject the line. It is no protocol
// failure of the runtime, so it does not wrap agent.ErrProtocol.
type recordTooLargeError struct {
	command string
	size    int
}

func (failure recordTooLargeError) Error() string {
	return fmt.Sprintf("the %s record is %d bytes, over the %d-byte limit of a Pi protocol record, and was not sent", failure.command, failure.size, maxRecordBytes)
}

func (c *connection) awaitResponse(ctx context.Context, pending *pendingRequest, written <-chan error) (response, error) {
	for {
		select {
		case result := <-pending.result:
			if !result.success {
				return result, agent.ErrRuntime
			}
			return result, nil
		case err := <-written:
			if err != nil {
				return response{}, c.failureValue()
			}
			written = nil
		case <-ctx.Done():
			if written != nil {
				c.mu.Lock()
				startup := c.startupPending
				c.mu.Unlock()
				if startup {
					c.fail(ctx.Err())
				} else {
					c.fail(agent.ErrTransport)
				}
			}
			return response{}, ctx.Err()
		case <-c.done:
			return response{}, c.failureValue()
		}
	}
}

func (c *connection) write() {
	for {
		select {
		case job := <-c.writes:
			n, err := c.transport.Write(job.content)
			if err != nil || n != len(job.content) {
				c.fail(agent.ErrTransport)
				job.done <- agent.ErrTransport
				return
			}
			job.done <- nil
		case <-c.done:
			return
		}
	}
}

func (c *connection) read() {
	scanner := bufio.NewScanner(c.transport)
	scanner.Buffer(make([]byte, 4096), maxRecordBytes)
	for scanner.Scan() {
		if err := c.record(scanner.Bytes()); err != nil {
			c.fail(err)
			return
		}
	}
	if errors.Is(scanner.Err(), bufio.ErrTooLong) {
		c.fail(agent.ErrProtocol)
	} else {
		c.fail(agent.ErrTransport)
	}
}

func (c *connection) record(content []byte) error {
	var record struct {
		Type         string          `json:"type"`
		ID           string          `json:"id"`
		Command      string          `json:"command"`
		Success      *bool           `json:"success"`
		Data         json.RawMessage `json:"data"`
		Message      json.RawMessage `json:"message"`
		FinalError   string          `json:"finalError"`
		ErrorMessage string          `json:"errorMessage"`
		Diagnostic   json.RawMessage `json:"diagnostic"`
		FailureClass json.RawMessage `json:"failureClass"`
		Aborted      bool            `json:"aborted"`
		SessionID    string          `json:"sessionId"`
		Disposition  string          `json:"disposition"`
		Capabilities json.RawMessage `json:"capabilities"`
		Summary      string          `json:"summary"`
		Usage        json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(content, &record) != nil || record.Type == "" {
		return agent.ErrProtocol
	}
	if record.Type == "omnigrex_configuration_error" {
		return ErrConfiguration
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if record.Type == "omnigrex_session_ready" {
		if c.persistedReady != nil || record.SessionID != c.options.ExpectedSessionID || record.Disposition != "created" && record.Disposition != "recovered" && record.Disposition != "continued" {
			return agent.ErrSession
		}
		c.persistedReady = &agent.Ready{RuntimeSessionID: record.SessionID, Capabilities: record.Capabilities, Disposition: record.Disposition}
		return nil
	}
	if record.Type == "response" {
		if record.ID == "" || record.Success == nil {
			return agent.ErrProtocol
		}
		if pending := c.pending[record.ID]; pending != nil {
			if record.Command != pending.command {
				return agent.ErrProtocol
			}
			select {
			case pending.result <- response{acknowledged: true, success: *record.Success, data: record.Data}:
			default:
				return agent.ErrProtocol
			}
		}
		return nil // Late responses are discarded, never accumulated.
	}
	if record.Type == "extension_error" {
		return agent.ErrRuntime
	}
	t := c.active
	if t == nil {
		return nil
	}
	if record.Type == "omnigrex_temporary_filesystems" {
		if !t.settledOK {
			if samples := temporaryFilesystems(record.Data); samples != nil {
				event := c.eventLocked("temporary_filesystems", "running", "")
				event.Metadata.TemporaryFilesystems = samples
				select {
				case <-t.temporaryObservations:
				default:
				}
				select {
				case t.temporaryObservations <- event:
				default:
				}
			}
		}
		return nil
	}
	if t.settledOK {
		return agent.ErrProtocol
	}
	status := "running"
	switch record.Type {
	case "omnigrex_step_budget":
		observation, err := stepbudget.Decode(record.Data)
		if err != nil || c.options.StepBudget == nil || observation.Limit != *c.options.StepBudget || len(record.Summary) > 2048 {
			return agent.ErrProtocol
		}
		if old := t.budget; old != nil && (old.Complete || observation.Used < old.Used || observation.Responses < old.Responses || old.Summary && !observation.Summary || old.Stopped && !observation.Stopped) {
			return agent.ErrProtocol
		}
		t.budget = &observation
		t.budgetSummary = record.Summary
		event := c.eventLocked("step_budget", "running", "")
		copy := observation
		event.Metadata.StepBudget = &copy
		select {
		case t.observations <- event:
		default:
			// A separate coalescing slot cannot displace critical runtime
			// events. The snapshot above remains authoritative on every exit.
			select {
			case <-t.observations:
			default:
			}
			select {
			case t.observations <- event:
			default:
			}
		}
		return nil
	case "omnigrex_provider_request_failed":
		// Native summary calls do not emit conversational message_end. This
		// owned request observation is diagnostic only, never settlement proof.
		t.lastDiagnostic = agent.ParseProviderDiagnostic(record.Diagnostic)
		// Only the separately validated request marker establishes its category.
		// Do not turn this observation into a prerequisite or retry-policy input.
		t.lastDiagnostic.Category = ""
		failure := "provider_failure"
		var observedClass string
		_ = json.Unmarshal(record.FailureClass, &observedClass)
		switch observedClass {
		case "subscription_quota", "subscription_auth", "subscription_configuration", "subscription_temporary":
			failure = observedClass
			t.lastDiagnostic.Category = observedClass
		}
		select {
		case t.events <- c.runtimeEvent("provider_request_failed", "failed", failure, record.Type, "", false):
			t.lastLoggedAttempt = t.lastDiagnostic.Attempt
		default:
			return agent.ErrBackpressure
		}
		return nil
	case "message_start":
		var message struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(record.Message, &message) != nil || message.Role == "" {
			return agent.ErrProtocol
		}
		if message.Role == "assistant" {
			t.lastReason = ""
			t.compactionFailed = false
			// A cancelled pre-prompt summary can be followed by Pi's synthetic
			// assistant error, not an aborted assistant. Keep that cancellation.
			t.compactionAborted = t.compactionAborted && t.cancelRequested
			t.lastFailure, t.lastGeneration = "", ""
			t.lastDiagnostic = nil
			t.retryBackoff, t.retryCancelled = false, false
		}
	case "message_end":
		var message struct {
			Role         string          `json:"role"`
			StopReason   string          `json:"stopReason"`
			ErrorMessage string          `json:"errorMessage"`
			Generation   string          `json:"omnigrexProviderGeneration"`
			Diagnostic   json.RawMessage `json:"omnigrexProviderDiagnostic"`
		}
		if json.Unmarshal(record.Message, &message) != nil || message.Role == "" {
			return agent.ErrProtocol
		}
		if message.Role == "assistant" {
			switch message.StopReason {
			case "stop", "length", "error", "aborted", "toolUse":
			default:
				return agent.ErrProtocol
			}
			t.lastReason = message.StopReason
			if message.StopReason == "error" || message.StopReason == "aborted" {
				observed := t.lastDiagnostic
				t.lastDiagnostic = agent.ParseProviderDiagnostic(message.Diagnostic)
				if observed != nil && observed.Attempt != "" && observed.Attempt == t.lastDiagnostic.Attempt {
					t.lastDiagnostic.Category = observed.Category
				}
			}
			if message.StopReason == "error" {
				switch message.ErrorMessage {
				case "Omnigrex subscription_quota", "Omnigrex subscription_auth", "Omnigrex subscription_configuration", "Omnigrex subscription_temporary":
					t.lastFailure = strings.TrimPrefix(message.ErrorMessage, "Omnigrex ")
					t.lastDiagnostic.Category = t.lastFailure
					if len(message.Generation) == 36 && !strings.ContainsAny(message.Generation, "\x00\r\n") {
						t.lastGeneration = message.Generation
					}
				}
			}
		}

		if message.Role == "assistant" && (message.StopReason == "error" || message.StopReason == "aborted") && t.lastDiagnostic != nil && (t.lastDiagnostic.Attempt == "" || t.lastDiagnostic.Attempt != t.lastLoggedAttempt) {
			failure := t.lastFailure
			if failure == "" {
				failure = "provider_failure"
			}
			select {
			case t.events <- c.runtimeEvent("provider_request_failed", "failed", failure, record.Type, t.lastReason, false):
			default:
				return agent.ErrBackpressure
			}
		}
	case "auto_retry_start":
		t.retryBackoff, t.retryCancelled = true, false
	case "auto_retry_end":
		if record.Success == nil {
			return agent.ErrProtocol
		}
		// Pi aborts its backoff without appending an aborted assistant
		// message. Recognize its exact cancellation marker only for a requested
		// abort in that backoff; arbitrary provider error text is not evidence.
		t.retryCancelled = t.retryBackoff && t.lastReason == "error" && t.cancelRequested && !*record.Success && record.FinalError == "Retry cancelled"
		t.retryBackoff = false
	case "compaction_start":
		// A summary is a separate request; earlier assistant failure evidence is not
		// evidence of the summary outcome. Its failed-request event is already emitted.
		t.lastDiagnostic = nil
	case "compaction_end":
		t.compactionAborted = record.Aborted
		t.compactionFailed = !record.Aborted && record.ErrorMessage != ""
		failure := ""
		if t.compactionFailed {
			failure = "compaction_failed"
		}
		event := c.runtimeEvent("activity", status, failure, record.Type, "", false)
		event.Metadata.ModelUsage = c.usageLocked(t, record.Usage)
		select {
		case t.events <- event:
		default:
			return agent.ErrBackpressure
		}
		return nil
	case "agent_settled":
		outcome := agent.Outcome{Admitted: true, FailureDiagnostic: t.lastDiagnostic}
		if c.options.StepBudget != nil && (t.budget == nil || !t.budget.Complete) {
			return agent.ErrProtocol
		}
		if t.budget != nil {
			success := t.lastReason == "stop" || t.lastReason == "toolUse"
			if t.budget.Stopped != (t.budget.Summary && success) {
				return agent.ErrProtocol
			}
			copy := *t.budget
			outcome.StepBudget = &copy
			outcome.BudgetSummary = t.budgetSummary
		}
		// A budget stop is not cancellation evidence. Preserve the native
		// receipt's authority even when cancellation races a reserved summary.
		if t.compactionAborted || t.retryCancelled || t.cancelRequested && record.Aborted {
			outcome.Status = agent.Aborted
		} else if t.compactionFailed {
			// Reuse bounded provider-failure handling; compaction is not completion.
			outcome.Status, outcome.FailureClass = agent.Failed, "provider_failure"
		} else {
			switch t.lastReason {
			case "stop", "length":
				outcome.Status = agent.Completed
				outcome.LimitReached = t.lastReason == "length"
			case "toolUse":
				if t.budget == nil || !t.budget.Stopped {
					return agent.ErrProtocol
				}
				outcome.Status = agent.Completed
			case "error":
				outcome.Status, outcome.FailureClass = agent.Failed, "provider_failure"
				if t.lastFailure != "" {
					outcome.FailureClass, outcome.FailureGeneration = t.lastFailure, t.lastGeneration
				}
			case "aborted":
				outcome.Status = agent.Aborted
			default:
				return agent.ErrProtocol
			}
		}
		t.outcome, t.settledOK = outcome, true
		status = string(outcome.Status)
		select {
		case t.events <- c.runtimeEvent("prompt_settled", status, outcome.FailureClass, record.Type, t.lastReason, t.retryCancelled):
		default:
			return agent.ErrBackpressure
		}
		close(t.settled)
		return nil
	case "agent_start", "agent_end", "message_update", "tool_execution_start", "tool_execution_update", "tool_execution_end":
	default:
		return nil
	}
	event := c.runtimeEvent("activity", status, "", record.Type, "", t.retryCancelled)
	switch record.Type {
	case "tool_execution_start":
		event.Metadata.ToolName, event.Metadata.ToolCallID = startedTool(content)
	case "tool_execution_end":
		event.Metadata.ToolObservation, event.Metadata.ToolCallID = terminalTool(content)
	}
	if record.Type == "message_end" {
		event.Metadata.ModelUsage = c.usageLocked(t, record.Usage)
	}
	select {
	case t.events <- event:
	default:
		return agent.ErrBackpressure
	}
	return nil
}

// usageLocked reads the usage of a finished model call, which never fails the
// Turn: what cannot be is dropped, and the log tells it once for each prompt,
// because the runtime decides how often it happens.
func (c *connection) usageLocked(t *turn, content json.RawMessage) *agentevent.ModelUsage {
	usage, valid := modelUsage(content)
	if !valid && !t.usageDropped {
		t.usageDropped = true
		c.options.Logger.Warn("dropped a malformed model usage of the agent runtime, and drops further ones of this prompt without a word", "agent_turn_id", c.options.EventContext.TurnID, "agent_session_id", c.options.EventContext.AgentSessionID)
	}
	return usage
}

// Runtime diagnostics are reconstructed from closed-vocabulary observations,
// never copied from source JSON, provider messages, tool arguments, or stderr.
func (c *connection) runtimeEvent(kind, status, failure, source, reason string, retryCancelled bool) agentevent.AgentEvent {
	event := c.eventLocked(kind, status, failure)
	event.Metadata.Runtime, _ = json.Marshal(struct {
		Runtime         string                    `json:"runtime"`
		Event           string                    `json:"event"`
		Reason          string                    `json:"assistant_stop_reason,omitempty"`
		RetryCancelled  bool                      `json:"retry_cancelled,omitempty"`
		ProviderFailure *agent.ProviderDiagnostic `json:"provider_failure,omitempty"`
		SelectedModel   string                    `json:"selected_model,omitempty"`
	}{"pi-rpc/v2", source, reason, retryCancelled, c.activeDiagnostic(kind), c.selectedModel()})
	return event
}

func (c *connection) event(kind, status, failure string) agentevent.AgentEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eventLocked(kind, status, failure)
}

func (c *connection) eventLocked(kind, status, failure string) agentevent.AgentEvent {
	owner := c.options.EventContext
	return agentevent.AgentEvent{WorkflowID: owner.WorkflowID, RetryOfTurnID: owner.RetryOfTurnID, AssignmentID: owner.AssignmentID, AgentSessionID: owner.AgentSessionID, TurnID: owner.TurnID, ExecutionEpoch: owner.ExecutionEpoch, ControlRevision: owner.ControlRevision, Kind: agentevent.Kind(kind), ObservedAt: time.Now().UTC(), Metadata: agentevent.OperationalMetadata{Status: status, FailureClass: failure}}
}

func (c *connection) failureValue() error { c.mu.Lock(); defer c.mu.Unlock(); return c.failure }

func (c *connection) fail(err error) {
	c.mu.Lock()
	if c.failure == nil {
		c.failure = err
		close(c.done)
	}
	c.mu.Unlock()
	c.finishStartup(err)
	c.closeOnce.Do(func() {
		go func() {
			err := c.transport.Close()
			c.mu.Lock()
			if err != nil {
				c.closeErr = agent.ErrCleanup
			}
			c.mu.Unlock()
			close(c.closed)
		}()
	})
}

func failureClass(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, agent.ErrProtocol):
		return "protocol_failure"
	case errors.Is(err, agent.ErrBackpressure):
		return "backpressure"
	case errors.Is(err, agent.ErrRuntime):
		return "runtime_failure"
	default:
		return "transport_lost"
	}
}

func (c *connection) activeDiagnostic(kind string) *agent.ProviderDiagnostic {
	if (kind == "prompt_settled" || kind == "provider_request_failed") && c.active != nil {
		return c.active.lastDiagnostic
	}
	return nil
}

func (c *connection) selectedModel() string {
	if c.options.Selection != nil {
		return c.options.Selection.Model
	}
	return ""
}
