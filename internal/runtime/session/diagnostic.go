package session

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// CheckDiagnostic exercises candidate Session coordination in a disposable
// protocol probe. Its in-memory ledger is not production persistence evidence;
// PostgreSQL fencing is qualified separately. It owns no protected resources,
// Workflow, or MCP mutation authority, and does not launch Turn executions.
func CheckDiagnostic(ctx context.Context, connect RuntimeConnect) error {
	s := Record{ID: uuid.NewString(), ParticipantID: uuid.NewString(), Status: StatusCreating, ControlOwner: ControlAutomation, ControlRevision: 1, NextExecutionEpoch: 2, RuntimeImageDigest: "diagnostic", RuntimeProfileContentSHA256: "diagnostic"}
	ledger := &diagnosticLedger{session: s}
	turn := ledger.turn(execution.TurnAuthority{Key: execution.Key{AssignmentID: s.ParticipantID, AgentSessionID: s.ID, AgentTurnID: uuid.NewString(), ExecutionEpoch: 1}, ControlRevision: 1})
	coordinator := NewRuntimeCoordinator(turn, Correlation{})
	state := execution.StateRef{ID: s.ParticipantID, ParticipantID: s.ParticipantID, SessionID: s.ID, Backend: execution.BackendBinding{Family: "diagnostic", Version: 1, Namespace: uuid.NewString()}, Format: "pi-session/v3", RuntimeProfileSHA256: s.RuntimeProfileContentSHA256, Image: s.RuntimeImageDigest}
	result, err := coordinator.Prepare(ctx, RuntimePrepareRequest{Session: s, State: state, Connect: connect})
	if err != nil {
		return err
	}
	outcome, err := coordinator.Prompt(ctx, RuntimePromptRequest{Session: result.Session, Connection: result.Connection, Text: "configuration-audit"})
	if err != nil || outcome.Status != agent.Completed {
		_ = result.Connection.Close()
		return errors.Join(err, agent.ErrRuntime)
	}
	ledger.mu.Lock()
	ledger.session.ControlOwner, ledger.session.ControlRevision = ControlHuman, 2
	human := ledger.session
	ledger.mu.Unlock()
	outcome, err = NewHumanPromptCoordinator(ledger).HumanPrompt(ctx, RuntimeHumanPromptRequest{Session: human, Connect: func(context.Context, agent.SessionIdentity) (agent.Connection, error) { return result.Connection, nil }, Text: "configuration-audit", Sink: agentevent.NoopSink{}})
	if err != nil || outcome.Status != agent.Completed {
		return errors.Join(err, agent.ErrRuntime)
	}
	return nil
}

var errDiagnosticHumanPromptRefused = errors.New("diagnostic human prompt admission refused")

// diagnosticLedger is the in-memory durable Session of one diagnostic probe.
// It is the HumanPromptAdmission; turn binds it to one Turn authority.
type diagnosticLedger struct {
	mu      sync.Mutex
	session Record
	token   string
}

func (d *diagnosticLedger) turn(authority execution.TurnAuthority) diagnosticTurn {
	return diagnosticTurn{ledger: d, authority: authority}
}

// diagnosticTurn is the in-memory TurnSession bound to one Turn authority.
type diagnosticTurn struct {
	ledger    *diagnosticLedger
	authority execution.TurnAuthority
}

func (t diagnosticTurn) Authority() execution.TurnAuthority { return t.authority }

func (t diagnosticTurn) Validate(ctx context.Context) error {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	return t.validateLocked(ctx)
}

func (t diagnosticTurn) validateLocked(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s := t.ledger.session
	if s.ID != t.authority.Key.AgentSessionID || s.ControlOwner != ControlAutomation || s.ControlRevision != t.authority.ControlRevision {
		return execution.ErrAuthorityLost
	}
	return nil
}

func (t diagnosticTurn) ReserveRuntime(ctx context.Context) (Record, error) {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	if err := t.validateLocked(ctx); err != nil {
		return Record{}, err
	}
	t.ledger.session.RuntimeSessionID = t.ledger.session.ID
	return t.ledger.session, nil
}

func (t diagnosticTurn) BindRuntime(ctx context.Context, ready agent.Ready) (Record, error) {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	if err := t.validateLocked(ctx); err != nil {
		return Record{}, err
	}
	if ready.RuntimeSessionID != t.ledger.session.ID || !json.Valid(ready.Capabilities) {
		return Record{}, agent.ErrSession
	}
	t.ledger.session.RuntimeCapabilities, t.ledger.session.Status = ready.Capabilities, StatusActive
	return t.ledger.session, nil
}

func (t diagnosticTurn) MarkStateInitialized(ctx context.Context, _ execution.StateRef) error {
	return t.Validate(ctx)
}

func (t diagnosticTurn) ValidatePromptFence(ctx context.Context, id string) error {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	if err := t.validateLocked(ctx); err != nil {
		return err
	}
	if id != t.ledger.session.RuntimeSessionID {
		return agent.ErrSession
	}
	return nil
}

func (d *diagnosticLedger) AcquireHumanPromptLease(ctx context.Context, id string, revision int64, runtimeID string, _ time.Duration) (HumanPromptLease, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if d.session.ID != id || d.session.ControlRevision != revision || d.session.ControlOwner != ControlHuman || d.session.RuntimeSessionID != runtimeID || d.token != "" {
		return nil, errDiagnosticHumanPromptRefused
	}
	d.token = uuid.NewString()
	return diagnosticHumanPromptLease{ledger: d, controlRevision: revision, token: d.token}, nil
}

// diagnosticHumanPromptLease is one exact in-memory human prompt admission.
type diagnosticHumanPromptLease struct {
	ledger          *diagnosticLedger
	controlRevision int64
	token           string
}

func (l diagnosticHumanPromptLease) Heartbeat(ctx context.Context, _ time.Duration) error {
	l.ledger.mu.Lock()
	defer l.ledger.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if l.ledger.token != l.token || l.ledger.session.ControlRevision != l.controlRevision {
		return ErrHumanPromptLeaseLost
	}
	return nil
}

func (l diagnosticHumanPromptLease) Release(context.Context) error {
	l.ledger.mu.Lock()
	defer l.ledger.mu.Unlock()
	if l.ledger.token != l.token {
		return ErrHumanPromptLeaseLost
	}
	l.ledger.token = ""
	return nil
}
