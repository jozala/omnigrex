package session

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// RuntimeConnect installs exact ephemeral inputs only after durable admission.
// Environment stop/removal and exclusive state attachment belong to its owner.
type RuntimeConnect func(context.Context, agent.SessionIdentity) (agent.Connection, error)

type RuntimePrepareRequest struct {
	Session Record
	State   execution.StateRef
	Connect RuntimeConnect
}

type RuntimeResult struct {
	Session     Record
	Connection  agent.Connection
	Disposition Disposition
}

type RuntimePromptRequest struct {
	Session    Record
	Connection agent.Connection
	Text       string
	Sink       agentevent.Sink
}

type RuntimeHumanPromptRequest struct {
	Session           Record
	Connect           RuntimeConnect
	Text              string
	Sink              agentevent.Sink
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
}

// RuntimeCoordinator coordinates the runtime Session of one Turn execution
// under the authority its TurnSession is bound to. Agent implementations never
// receive these durable operations or the authority.
type RuntimeCoordinator struct {
	turn        TurnSession
	correlation Correlation
}

func NewRuntimeCoordinator(turn TurnSession, correlation Correlation) *RuntimeCoordinator {
	return &RuntimeCoordinator{turn: turn, correlation: correlation}
}

// Prepare reserves identity before calling the adapter, and revalidates the
// fence before adopting its result. It never authorizes or submits a prompt.
func (c *RuntimeCoordinator) Prepare(ctx context.Context, request RuntimePrepareRequest) (result RuntimeResult, err error) {
	if c == nil || c.turn == nil || request.Connect == nil {
		return RuntimeResult{}, errors.New("prepare Agent Session: dependency is nil")
	}
	s, authority, ref := request.Session, c.turn.Authority(), request.State
	if !runtimeTurnIdentity(s, authority) || s.NextExecutionEpoch-1 != authority.Key.ExecutionEpoch || s.Status != StatusCreating && s.Status != StatusActive {
		return RuntimeResult{}, ErrTurnIdentityMismatch
	}
	if ref.Validate() != nil || ref.ParticipantID != s.ParticipantID || ref.SessionID != s.ID || ref.RuntimeProfileSHA256 != s.RuntimeProfileContentSHA256 || ref.Image != s.RuntimeImageDigest {
		return RuntimeResult{}, ErrStatePathMismatch
	}
	reserved, err := c.turn.ReserveRuntime(ctx)
	if err != nil {
		return RuntimeResult{}, err
	}
	if reserved.ID != s.ID || reserved.RuntimeSessionID == "" {
		return RuntimeResult{}, agent.ErrSession
	}
	if err := c.turn.Validate(ctx); err != nil {
		return RuntimeResult{}, err
	}
	connection, err := request.Connect(ctx, agent.SessionIdentity{AgentSessionID: reserved.ID, RuntimeSessionID: reserved.RuntimeSessionID, MustExist: len(reserved.RuntimeCapabilities) != 0})
	if err != nil {
		if connection != nil {
			_ = connection.Close()
		}
		return RuntimeResult{}, err
	}
	if connection == nil {
		return RuntimeResult{}, agent.ErrNotReady
	}
	// A runtime may impose one deadline spanning protocol initialization and
	// durable binding. Only the attached connection knows its absolute start
	// time; a fresh timeout here would incorrectly restart that budget.
	if timed, ok := connection.(interface{ PreparationDeadline() time.Time }); ok {
		if deadline := timed.PreparationDeadline(); !deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
	}
	adopted := false
	defer func() {
		if completing, ok := connection.(interface{ CompletePreparation(error) error }); ok {
			err = completing.CompletePreparation(err)
		}
		if !adopted {
			_ = connection.Close()
		}
	}()
	connection.SetAgentEventContext(c.eventContext(authority, reserved))
	ready, err := connection.Prepare(ctx)
	if err != nil {
		return RuntimeResult{}, err
	}
	if ready.RuntimeSessionID != reserved.RuntimeSessionID {
		return RuntimeResult{}, agent.ErrSession
	}
	if err := c.turn.Validate(ctx); err != nil {
		return RuntimeResult{}, err
	}
	bound, err := c.turn.BindRuntime(ctx, ready)
	if err != nil {
		return RuntimeResult{}, err
	}
	if err := c.turn.MarkStateInitialized(ctx, ref); err != nil {
		return RuntimeResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return RuntimeResult{}, err
	}
	adopted = true
	return RuntimeResult{Session: bound, Connection: connection, Disposition: Disposition(ready.Disposition)}, nil
}

func (c *RuntimeCoordinator) Prompt(ctx context.Context, request RuntimePromptRequest) (agent.Outcome, error) {
	if c == nil || c.turn == nil || request.Connection == nil {
		return agent.Outcome{Status: agent.Rejected}, agent.ErrNotReady
	}
	if _, bounded := ctx.Deadline(); !bounded {
		return agent.Outcome{Status: agent.Rejected}, errors.New("Agent Turn prompt requires a deadline")
	}
	authority := c.turn.Authority()
	if !runtimeTurnIdentity(request.Session, authority) || request.Session.Status != StatusActive || request.Session.RuntimeSessionID == "" {
		return agent.Outcome{Status: agent.Rejected}, ErrTurnIdentityMismatch
	}
	if request.Connection.PreparedSessionID() != request.Session.RuntimeSessionID {
		return agent.Outcome{Status: agent.Rejected}, agent.ErrSession
	}
	if err := c.turn.ValidatePromptFence(ctx, request.Session.RuntimeSessionID); err != nil {
		return agent.Outcome{Status: agent.Rejected}, err
	}
	request.Connection.SetAgentEventContext(c.eventContext(authority, request.Session))
	return request.Connection.Prompt(ctx, request.Text, request.Sink)
}

func (c *RuntimeCoordinator) eventContext(authority execution.TurnAuthority, s Record) agentevent.Context {
	return agentevent.Context{WorkflowID: c.correlation.WorkflowID, RetryOfTurnID: c.correlation.RetryOfTurnID, AssignmentID: s.ParticipantID, AgentSessionID: s.ID, TurnID: authority.Key.AgentTurnID, ExecutionEpoch: uint64(authority.Key.ExecutionEpoch), ControlRevision: uint64(authority.ControlRevision)}
}

func runtimeTurnIdentity(s Record, authority execution.TurnAuthority) bool {
	return s.ID != "" && s.ID == authority.Key.AgentSessionID && s.ParticipantID != "" && s.ParticipantID == authority.Key.AssignmentID && s.ControlOwner == ControlAutomation && s.ControlRevision > 0 && s.ControlRevision == authority.ControlRevision && authority.Key.ExecutionEpoch > 0
}

// HumanPromptCoordinator admits human prompts to retained Sessions under human
// control through a durable HumanPromptAdmission.
type HumanPromptCoordinator struct{ admission HumanPromptAdmission }

func NewHumanPromptCoordinator(admission HumanPromptAdmission) *HumanPromptCoordinator {
	return &HumanPromptCoordinator{admission: admission}
}

// HumanPrompt holds one durable admission from exact reopening through complete
// replay and prompt settlement. Uncertain execution preserves its token, denying
// another writer until the execution owner establishes a stopped boundary.
func (c *HumanPromptCoordinator) HumanPrompt(ctx context.Context, request RuntimeHumanPromptRequest) (agent.Outcome, error) {
	s := request.Session
	if c == nil || c.admission == nil || request.Connect == nil || request.Sink == nil || s.ID == "" || s.RuntimeSessionID == "" || s.ControlRevision <= 0 || s.ControlOwner != ControlHuman || s.Status != StatusActive && s.Status != StatusRetained {
		return agent.Outcome{Status: agent.Rejected}, ErrHumanPromptIdentityMismatch
	}
	if _, bounded := ctx.Deadline(); !bounded {
		return agent.Outcome{Status: agent.Rejected}, errors.New("human prompt requires a deadline")
	}
	duration, interval, err := humanPromptTiming(request)
	if err != nil {
		return agent.Outcome{Status: agent.Rejected}, err
	}
	lease, err := c.admission.AcquireHumanPromptLease(ctx, s.ID, s.ControlRevision, s.RuntimeSessionID, duration)
	if err != nil {
		return agent.Outcome{Status: agent.Rejected}, err
	}
	if lease == nil {
		return agent.Outcome{Status: agent.Rejected}, errors.New("human prompt admission returned no lease")
	}
	workCtx, cancel := context.WithCancelCause(ctx)
	heartbeatCtx, stopHeartbeat := context.WithCancel(workCtx)
	done := make(chan error, 1)
	go func() {
		err := heartbeatHumanPromptLease(heartbeatCtx, lease, duration, interval)
		if err != nil {
			cancel(err)
		}
		done <- err
	}()
	outcome := agent.Outcome{Status: agent.Rejected}
	connection, operationErr := request.Connect(workCtx, agent.SessionIdentity{AgentSessionID: s.ID, RuntimeSessionID: s.RuntimeSessionID, MustExist: true})
	if connection != nil {
		defer func() { _ = connection.Close() }()
	}
	if operationErr == nil && connection == nil {
		operationErr = agent.ErrNotReady
	}
	if operationErr == nil {
		connection.SetAgentEventContext(agentevent.Context{AssignmentID: s.ParticipantID, AgentSessionID: s.ID, ControlRevision: uint64(s.ControlRevision)})
		var ready agent.Ready
		ready, operationErr = connection.Prepare(workCtx)
		if operationErr == nil && ready.RuntimeSessionID != s.RuntimeSessionID {
			operationErr = agent.ErrSession
		}
		if operationErr == nil {
			actual, err := canonicalJSON(ready.Capabilities)
			expected, expectedErr := canonicalJSON(s.RuntimeCapabilities)
			if err != nil || expectedErr != nil || !bytes.Equal(actual, expected) {
				operationErr = ErrCapabilityMismatch
			}
		}
		if operationErr == nil {
			_, operationErr = connection.Replay(workCtx, agent.HistoryCursor{}, request.Sink)
		}
		if operationErr == nil {
			operationErr = lease.Heartbeat(workCtx, duration)
		}
		if operationErr == nil {
			outcome, operationErr = connection.Prompt(workCtx, request.Text, request.Sink)
		}
		_ = connection.Close()
	}
	stopHeartbeat()
	heartbeatErr := <-done
	cancel(nil)
	operationErr = errors.Join(operationErr, heartbeatErr)
	if outcome.Status == agent.Unknown {
		return outcome, errors.Join(operationErr, ErrHumanPromptOutcomeUncertain)
	}
	releaseCtx, stopRelease := context.WithTimeout(context.WithoutCancel(ctx), humanPromptReleaseTimeout)
	defer stopRelease()
	if err := lease.Release(releaseCtx); err != nil {
		operationErr = errors.Join(operationErr, err, ErrHumanPromptOutcomeUncertain)
	}
	return outcome, operationErr
}
