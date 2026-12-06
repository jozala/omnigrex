package store

import (
	"context"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
)

var (
	_ session.TurnSession          = (*agentTurnSession)(nil)
	_ session.HumanPromptAdmission = humanPromptAdmission{}
	_ session.HumanPromptLease     = (*boundHumanPromptLease)(nil)
)

// SessionRecord projects the durable Agent Session onto the neutral state that
// Session coordination checks.
func (s AgentSession) SessionRecord() session.Record {
	return session.Record{
		ID: s.ID, ParticipantID: s.AgentParticipantID, RuntimeSessionID: s.RuntimeSessionID,
		RuntimeCapabilities: s.RuntimeCapabilities, RuntimeProfileContentSHA256: s.RuntimeProfileContentSHA256,
		RuntimeImageDigest: s.RuntimeImageDigest, Status: session.Status(s.Status),
		ControlOwner: session.ControlOwner(s.ControlOwner), ControlRevision: s.ControlRevision,
		NextExecutionEpoch: s.NextExecutionEpoch,
	}
}

// agentTurnFence binds one claimed Agent Turn lease to its credential-free
// execution authority. The lease, including its owner and job lease tokens,
// stays private to the adapter.
type agentTurnFence struct {
	store     *Store
	lease     AgentTurnLease
	authority execution.TurnAuthority
}

func newAgentTurnFence(store *Store, lease AgentTurnLease, key execution.Key) (agentTurnFence, error) {
	job := lease.JobLease
	if key.AgentTurnID != lease.ID || key.AgentSessionID != lease.AgentSessionID || key.AssignmentID != lease.AgentParticipantID || key.ExecutionEpoch != lease.ExecutionEpoch ||
		job.AgentTurnID != lease.ID || job.AgentSessionID != lease.AgentSessionID || job.AgentParticipantID != lease.AgentParticipantID || job.ExecutionEpoch != lease.ExecutionEpoch {
		return agentTurnFence{}, session.ErrTurnIdentityMismatch
	}
	return agentTurnFence{store: store, lease: lease, authority: execution.TurnAuthority{Key: key, ControlRevision: lease.ControlRevision}}, nil
}

func (f agentTurnFence) Authority() execution.TurnAuthority { return f.authority }

// Validate is the standalone check of the complete current authority chain.
func (f agentTurnFence) Validate(ctx context.Context) error {
	return authorityError(f.store.ValidateTurnFence(ctx, f.lease))
}

func (f agentTurnFence) String() string   { return "Agent Turn authority" }
func (f agentTurnFence) GoString() string { return "store.agentTurnFence{<lease redacted>}" }

// AgentTurnSession binds neutral Session coordination to one claimed Agent Turn
// lease and its execution identity. Every operation re-checks the complete
// authority inside its own transaction.
func (store *Store) AgentTurnSession(lease AgentTurnLease, key execution.Key) (session.TurnSession, error) {
	fence, err := newAgentTurnFence(store, lease, key)
	if err != nil {
		return nil, err
	}
	return &agentTurnSession{agentTurnFence: fence}, nil
}

type agentTurnSession struct{ agentTurnFence }

func (s *agentTurnSession) ReserveRuntime(ctx context.Context) (session.Record, error) {
	reserved, err := s.store.ReserveAgentSessionRuntime(ctx, s.lease)
	if err != nil {
		return session.Record{}, authorityError(err)
	}
	return reserved.SessionRecord(), nil
}

func (s *agentTurnSession) BindRuntime(ctx context.Context, ready agent.Ready) (session.Record, error) {
	bound, err := s.store.BindAgentSessionRuntime(ctx, s.lease, ready)
	if err != nil {
		return session.Record{}, authorityError(err)
	}
	return bound.SessionRecord(), nil
}

func (s *agentTurnSession) MarkStateInitialized(ctx context.Context, ref execution.StateRef) error {
	return authorityError(s.store.MarkAgentTurnStateInitialized(ctx, s.lease, ref))
}

func (s *agentTurnSession) ValidatePromptFence(ctx context.Context, runtimeSessionID string) error {
	return authorityError(s.store.ValidateRuntimeSessionPromptFence(ctx, s.lease, runtimeSessionID))
}

// HumanPromptAdmission admits human prompts through the exact durable Session
// control fence. Each admitted lease keeps its token private.
func (store *Store) HumanPromptAdmission() session.HumanPromptAdmission {
	return humanPromptAdmission{store: store}
}

type humanPromptAdmission struct{ store *Store }

func (a humanPromptAdmission) AcquireHumanPromptLease(ctx context.Context, sessionID string, controlRevision int64, runtimeSessionID string, duration time.Duration) (session.HumanPromptLease, error) {
	lease, err := a.store.AcquireHumanPromptLease(ctx, sessionID, controlRevision, runtimeSessionID, duration)
	if err != nil {
		return nil, err
	}
	return &boundHumanPromptLease{store: a.store, lease: lease}, nil
}

type boundHumanPromptLease struct {
	store *Store
	lease HumanPromptLease
}

func (l *boundHumanPromptLease) Heartbeat(ctx context.Context, extension time.Duration) error {
	return humanPromptLeaseError(l.store.HeartbeatHumanPromptLease(ctx, l.lease, extension))
}

func (l *boundHumanPromptLease) Release(ctx context.Context) error {
	return humanPromptLeaseError(l.store.ReleaseHumanPromptLease(ctx, l.lease))
}

func (*boundHumanPromptLease) String() string { return "human prompt lease" }
func (*boundHumanPromptLease) GoString() string {
	return "store.boundHumanPromptLease{<token redacted>}"
}

// classifiedError adds a neutral classification to a concrete fence error
// without changing its message or hiding the concrete cause.
type classifiedError struct{ err, class error }

func (e classifiedError) Error() string   { return e.err.Error() }
func (e classifiedError) Unwrap() []error { return []error{e.err, e.class} }

func authorityError(err error) error {
	if errors.Is(err, ErrAgentTurnFenceLost) && !errors.Is(err, execution.ErrAuthorityLost) {
		return classifiedError{err: err, class: execution.ErrAuthorityLost}
	}
	return err
}

func humanPromptLeaseError(err error) error {
	if errors.Is(err, ErrHumanPromptLeaseLost) && !errors.Is(err, session.ErrHumanPromptLeaseLost) {
		return classifiedError{err: err, class: session.ErrHumanPromptLeaseLost}
	}
	return err
}
