package session

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

func automationSession() (Record, execution.TurnAuthority, execution.StateRef) {
	s := Record{ID: "20000000-0000-4000-8000-000000000001", ParticipantID: "10000000-0000-4000-8000-000000000001", Status: StatusCreating, ControlOwner: ControlAutomation, ControlRevision: 4, NextExecutionEpoch: 3, RuntimeImageDigest: "image", RuntimeProfileContentSHA256: "profile"}
	authority := execution.TurnAuthority{Key: execution.Key{AssignmentID: s.ParticipantID, AgentSessionID: s.ID, AgentTurnID: "30000000-0000-4000-8000-000000000001", ExecutionEpoch: 2, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2"}, ControlRevision: 4}
	ref := execution.StateRef{ID: s.ParticipantID, ParticipantID: s.ParticipantID, SessionID: s.ID, Backend: execution.BackendBinding{Family: "diagnostic", Version: 1, Namespace: "namespace"}, Format: "pi-session/v3", RuntimeProfileSHA256: s.RuntimeProfileContentSHA256, Image: s.RuntimeImageDigest}
	return s, authority, ref
}

type automationConnection struct {
	runtimeSessionID string
	contexts         []agentevent.Context
	prompts, closed  int
}

func (c *automationConnection) Prepare(context.Context) (agent.Ready, error) {
	return agent.Ready{RuntimeSessionID: c.runtimeSessionID, Capabilities: json.RawMessage(`{"history":true}`), Disposition: string(Created)}, nil
}
func (c *automationConnection) PreparedSessionID() string { return c.runtimeSessionID }
func (*automationConnection) Replay(context.Context, agent.HistoryCursor, agentevent.Sink) (agent.HistoryCursor, error) {
	return agent.HistoryCursor{}, nil
}
func (c *automationConnection) SetAgentEventContext(ctx agentevent.Context) {
	c.contexts = append(c.contexts, ctx)
}
func (c *automationConnection) Prompt(context.Context, string, agentevent.Sink) (agent.Outcome, error) {
	c.prompts++
	return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
}
func (*automationConnection) Cancel(context.Context) error { return nil }
func (c *automationConnection) Close() error               { c.closed++; return nil }

func TestRuntimeCoordinatorBindsPreparationAndPromptToItsAuthority(t *testing.T) {
	s, authority, ref := automationSession()
	ledger := &diagnosticLedger{session: s}
	coordinator := NewRuntimeCoordinator(ledger.turn(authority), Correlation{WorkflowID: "workflow", RetryOfTurnID: "retried-turn"})
	connection := &automationConnection{runtimeSessionID: s.ID}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result, err := coordinator.Prepare(ctx, RuntimePrepareRequest{Session: s, State: ref, Connect: func(_ context.Context, identity agent.SessionIdentity) (agent.Connection, error) {
		if identity != (agent.SessionIdentity{AgentSessionID: s.ID, RuntimeSessionID: s.ID}) {
			t.Fatalf("connected wrong reserved identity: %#v", identity)
		}
		return connection, nil
	}})
	if err != nil || result.Connection != connection || result.Disposition != Created || result.Session.Status != StatusActive || result.Session.RuntimeSessionID != s.ID {
		t.Fatalf("Prepare() = %#v, %v", result, err)
	}
	if _, err := coordinator.Prompt(ctx, RuntimePromptRequest{Session: result.Session, Connection: connection, Text: "work"}); err != nil || connection.prompts != 1 {
		t.Fatalf("Prompt() error = %v, prompts = %d", err, connection.prompts)
	}
	want := agentevent.Context{WorkflowID: "workflow", RetryOfTurnID: "retried-turn", AssignmentID: s.ParticipantID, AgentSessionID: s.ID, TurnID: authority.Key.AgentTurnID, ExecutionEpoch: 2, ControlRevision: 4}
	if len(connection.contexts) != 2 || connection.contexts[0] != want || connection.contexts[1] != want {
		t.Fatalf("event contexts = %#v, want authority identity and owner correlation %#v", connection.contexts, want)
	}

	ledger.mu.Lock()
	ledger.session.ControlRevision++
	ledger.mu.Unlock()
	outcome, err := coordinator.Prompt(ctx, RuntimePromptRequest{Session: result.Session, Connection: connection, Text: "must-not-run"})
	if !errors.Is(err, execution.ErrAuthorityLost) || outcome.Status != agent.Rejected || connection.prompts != 1 {
		t.Fatalf("Prompt() after authority loss = %#v, %v, prompts = %d", outcome, err, connection.prompts)
	}
}

func TestRuntimeCoordinatorRejectsSessionOutsideItsAuthorityBeforeReservation(t *testing.T) {
	for name, mutate := range map[string]func(*Record, *execution.TurnAuthority){
		"other Session":          func(_ *Record, a *execution.TurnAuthority) { a.Key.AgentSessionID = "other" },
		"other Participant":      func(_ *Record, a *execution.TurnAuthority) { a.Key.AssignmentID = "other" },
		"stale control revision": func(_ *Record, a *execution.TurnAuthority) { a.ControlRevision-- },
		"stale execution epoch":  func(_ *Record, a *execution.TurnAuthority) { a.Key.ExecutionEpoch-- },
		"human control":          func(s *Record, _ *execution.TurnAuthority) { s.ControlOwner = ControlHuman },
		"retained Session":       func(s *Record, _ *execution.TurnAuthority) { s.Status = StatusRetained },
	} {
		t.Run(name, func(t *testing.T) {
			s, authority, ref := automationSession()
			mutate(&s, &authority)
			ledger := &diagnosticLedger{session: s}
			connected := false
			_, err := NewRuntimeCoordinator(ledger.turn(authority), Correlation{}).Prepare(t.Context(), RuntimePrepareRequest{Session: s, State: ref, Connect: func(context.Context, agent.SessionIdentity) (agent.Connection, error) {
				connected = true
				return nil, agent.ErrNotReady
			}})
			if !errors.Is(err, ErrTurnIdentityMismatch) || connected || ledger.session.RuntimeSessionID != "" {
				t.Fatalf("Prepare() error = %v, connected = %t, reserved = %q", err, connected, ledger.session.RuntimeSessionID)
			}
		})
	}
}
