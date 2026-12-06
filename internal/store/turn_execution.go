package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/uuidtext"
	"go.opentelemetry.io/otel/attribute"
)

// The PostgreSQL bindings of the technical execution platform's authority and
// resource ports. Each binding keeps its lease, including the owner and job
// lease tokens, private and classifies loss of authority as
// execution.ErrAuthorityLost without changing the concrete error or message.

var (
	_ turnexecution.Turn     = (*agentTurnExecution)(nil)
	_ turnexecution.StopJobs = (*Store)(nil)
	_ turnexecution.StopJob  = (*staleRuntimeStop)(nil)
)

// AgentTurnExecution binds the execution platform to one claimed Agent Turn
// lease: the same fence that AgentTurnSession and AgentTurnAuthority bind.
func (store *Store) AgentTurnExecution(lease AgentTurnLease) (turnexecution.Turn, error) {
	if lease.OwnerID == "" || lease.OwnerToken == "" || lease.LeaseExpiresAt.IsZero() {
		return nil, fmt.Errorf("%w: Agent Turn lease", turnexecution.ErrInvalidLaunchRequest)
	}
	fence, err := newAgentTurnFence(store, lease, lease.ExecutionKey())
	if err != nil {
		return nil, err
	}
	return &agentTurnExecution{agentTurnFence: fence}, nil
}

type agentTurnExecution struct{ agentTurnFence }

func (e *agentTurnExecution) String() string { return "Agent Turn execution" }
func (e *agentTurnExecution) GoString() string {
	return "store.agentTurnExecution{<lease redacted>}"
}

func (e *agentTurnExecution) Attributes() []attribute.KeyValue {
	return jobAttributes(e.lease.JobLease)
}

func (e *agentTurnExecution) Correlation() session.Correlation {
	return session.Correlation{WorkflowID: e.lease.JobLease.WorkflowID, RetryOfTurnID: e.lease.RetryOfTurnID}
}

// Refresh extends the execution lease. After a successful extension it
// reports a recorded cancellation request of the Turn's request: the
// execution keeps its authority to drain and publish its cancelled result.
func (e *agentTurnExecution) Refresh(ctx context.Context, extension time.Duration) (time.Time, error) {
	refreshed, err := e.store.RefreshAgentTurnLease(ctx, e.lease, extension)
	if err != nil {
		return time.Time{}, TurnExecutionError(err)
	}
	if refreshed.CancellationRequested {
		return refreshed.LeaseExpiresAt, turnexecution.ErrCancellationRequested
	}
	return refreshed.LeaseExpiresAt, nil
}

func (e *agentTurnExecution) WithFence(ctx context.Context, operation func(context.Context) error) error {
	return TurnExecutionError(e.store.WithAgentTurnFence(ctx, e.lease, operation))
}

func (e *agentTurnExecution) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	return TurnExecutionError(e.store.WithAgentTurnCleanupFence(ctx, e.lease, operation))
}

func (e *agentTurnExecution) State(ctx context.Context) (execution.StateRef, error) {
	ref, err := e.store.AgentTurnState(ctx, e.lease)
	return ref, TurnExecutionError(err)
}

func (e *agentTurnExecution) MarkStateInitialized(ctx context.Context, ref execution.StateRef) error {
	return TurnExecutionError(e.store.MarkAgentTurnStateInitialized(ctx, e.lease, ref))
}

func (e *agentTurnExecution) Ledger() execution.Ledger {
	return authorityLedger{ledger: e.store.ExecutionLedger(e.lease)}
}

func (e *agentTurnExecution) Session(key execution.Key) (session.TurnSession, error) {
	return e.store.AgentTurnSession(e.lease, key)
}

func (e *agentTurnExecution) RecordRuntimeOOM(ctx context.Context, resourceRef string, exitCode int) error {
	return TurnExecutionError(e.store.RecordAgentTurnRuntimeOOM(ctx, e.lease, resourceRef, exitCode))
}

func (e *agentTurnExecution) RecordUnpromptedCleanup(ctx context.Context) error {
	return TurnExecutionError(e.store.RecordAgentTurnUnpromptedCleanup(ctx, e.lease))
}

func (e *agentTurnExecution) OpenMutationAdmission(ctx context.Context) error {
	return TurnExecutionError(e.store.OpenMutationAdmission(ctx, e.lease))
}

func (e *agentTurnExecution) CloseMutationAdmission(ctx context.Context) error {
	return TurnExecutionError(e.store.CloseMutationAdmission(ctx, e.lease))
}

func (e *agentTurnExecution) CloseMutationAdmissionWithPromptEvidence(ctx context.Context, stopReason string, errorClass turnexecution.PromptErrorClassification) error {
	return TurnExecutionError(e.store.CloseMutationAdmissionWithPromptEvidence(ctx, e.lease, stopReason, string(errorClass)))
}

func (e *agentTurnExecution) ListUnsettledMutations(ctx context.Context) ([]turnexecution.UnsettledMutation, error) {
	reservations, err := e.store.ListUnsettledMutations(ctx, e.lease)
	if err != nil {
		return nil, TurnExecutionError(err)
	}
	return UnsettledMutations(reservations), nil
}

func (e *agentTurnExecution) FailMutation(ctx context.Context, mutationID string, cause error) error {
	return TurnExecutionError(e.store.FailMutation(ctx, e.lease, mutationID, cause))
}

func (e *agentTurnExecution) MarkMutationUnknown(ctx context.Context, mutationID string, cause error) error {
	return TurnExecutionError(e.store.MarkMutationUnknown(ctx, e.lease, mutationID, cause))
}

func (e *agentTurnExecution) BeginRecovery(ctx context.Context) error {
	_, err := e.store.BeginAgentTurnRecovery(ctx, e.lease)
	return TurnExecutionError(err)
}

func (e *agentTurnExecution) PublishResult(ctx context.Context, technical turnexecution.TechnicalResult) error {
	_, err := e.store.PublishAgentTurnResult(ctx, e.lease, TechnicalResult(technical))
	return TurnExecutionError(err)
}

// TechnicalResult projects the platform's technical result onto the
// published live checkpoint.
func TechnicalResult(technical turnexecution.TechnicalResult) AgentTurnTechnicalResult {
	return AgentTurnTechnicalResult{
		PromptResponse: technical.PromptResponse, PromptError: string(technical.PromptError),
		PromptDiagnostic: technical.PromptDiagnostic, PromptProviderDiagnostic: technical.PromptProviderDiagnostic,
		Capture: technical.Capture, PublicationConflict: technical.PrerequisiteConflict,
	}
}

// UnsettledMutations projects unsettled reservations onto their neutral state.
func UnsettledMutations(reservations []MutationReservation) []turnexecution.UnsettledMutation {
	mutations := make([]turnexecution.UnsettledMutation, 0, len(reservations))
	for _, reservation := range reservations {
		mutations = append(mutations, turnexecution.UnsettledMutation{ID: reservation.ID, State: mcp.MutationState(reservation.State)})
	}
	return mutations
}

// TurnExecutionError classifies a lost Agent Turn fence as
// execution.ErrAuthorityLost and unsettled mutations as
// turnexecution.ErrMutationsUnsettled, keeping the concrete error.
func TurnExecutionError(err error) error {
	err = AuthorityError(err)
	if errors.Is(err, ErrAgentTurnMutationsUnsettled) && !errors.Is(err, turnexecution.ErrMutationsUnsettled) {
		return classifiedError{err: err, class: turnexecution.ErrMutationsUnsettled}
	}
	if errors.Is(err, ErrAgentTurnResultConflict) && !errors.Is(err, turnexecution.ErrResultConflict) {
		return classifiedError{err: err, class: turnexecution.ErrResultConflict}
	}
	return err
}

// ClaimStaleRuntimeStop claims the next stale-runtime stop job and binds the
// stop platform to its job lease and recovery fence.
func (store *Store) ClaimStaleRuntimeStop(ctx context.Context, owner string, leaseDuration time.Duration) (turnexecution.StopJob, bool, error) {
	lease, err := store.ClaimJobKind(ctx, AgentTurnRecoveryQueue, StopStaleRuntimeJobKind, owner, leaseDuration)
	if err != nil || lease == nil {
		return nil, false, err
	}
	return &staleRuntimeStop{store: store, lease: *lease}, true, nil
}

type staleRuntimeStop struct {
	store *Store
	lease JobLease
}

func (s *staleRuntimeStop) String() string   { return "stale Runtime Process stop job" }
func (s *staleRuntimeStop) GoString() string { return "store.staleRuntimeStop{<lease redacted>}" }

func (s *staleRuntimeStop) Attributes() []attribute.KeyValue { return jobAttributes(s.lease) }

func (s *staleRuntimeStop) Key() (execution.Key, error) {
	lease := s.lease
	if lease.Queue != AgentTurnRecoveryQueue || lease.Kind != StopStaleRuntimeJobKind ||
		!uuidtext.Valid(lease.AgentParticipantID) || !uuidtext.Valid(lease.AgentSessionID) ||
		!uuidtext.Valid(lease.AgentTurnID) || lease.ExecutionEpoch <= 0 {
		return execution.Key{}, errors.New("stale Runtime Process stop job has invalid identity")
	}
	return execution.Key{
		AssignmentID: lease.AgentParticipantID, AgentSessionID: lease.AgentSessionID,
		AgentTurnID: lease.AgentTurnID, ExecutionEpoch: lease.ExecutionEpoch,
	}, nil
}

func (s *staleRuntimeStop) Heartbeat(ctx context.Context, extension time.Duration) error {
	return StopJobError(s.store.HeartbeatJob(ctx, s.lease, extension))
}

func (s *staleRuntimeStop) CleanupContext(ctx context.Context) (turnexecution.StopCleanup, error) {
	cleanup, err := s.store.GetAgentTurnRuntimeCleanupContext(ctx, s.lease)
	if err != nil {
		return turnexecution.StopCleanup{}, StopJobError(err)
	}
	return turnexecution.StopCleanup{
		AssignmentID: cleanup.AssignmentID, RuntimeProfileName: cleanup.RuntimeProfileName,
		RuntimeProfileVersion: cleanup.RuntimeProfileVersion, DiscardWorkspace: cleanup.DiscardWorkspace,
		Attributes: []attribute.KeyValue{attribute.String("role", string(cleanup.Role))},
	}, nil
}

func (s *staleRuntimeStop) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	return StopJobError(s.store.WithRecoveredRuntimeCleanupFence(ctx, s.lease, operation))
}

func (s *staleRuntimeStop) RecordRuntimeOOM(ctx context.Context, resourceRef string, exitCode int) error {
	return StopJobError(s.store.RecordRecoveredRuntimeOOM(ctx, s.lease, resourceRef, exitCode))
}

func (s *staleRuntimeStop) RecordNeverStarted(ctx context.Context, resourceRef string) error {
	return StopJobError(s.store.RecordRecoveredRuntimeNeverStarted(ctx, s.lease, resourceRef))
}

func (s *staleRuntimeStop) TerminalCaptureRequired(ctx context.Context) (bool, error) {
	required, err := s.store.AgentTurnTerminalCaptureRequired(ctx, s.lease)
	return required, StopJobError(err)
}

func (s *staleRuntimeStop) AcknowledgeStopped(ctx context.Context) error {
	_, err := s.store.AcknowledgeRecoveredRuntimeStopped(ctx, s.lease)
	return StopJobError(err)
}

func (s *staleRuntimeStop) AcknowledgeStopFailure(ctx context.Context, cause error, retryDelay time.Duration) error {
	_, err := s.store.AcknowledgeRecoveredRuntimeStopFailure(ctx, s.lease, cause, retryDelay)
	return StopJobError(err)
}

// StopJobError classifies a lost stop-job lease or recovery fence as
// execution.ErrAuthorityLost, keeping the concrete error and its message.
func StopJobError(err error) error {
	if (errors.Is(err, ErrJobLeaseLost) || errors.Is(err, ErrAgentTurnRecoveryFenceLost)) && !errors.Is(err, execution.ErrAuthorityLost) {
		return classifiedError{err: err, class: execution.ErrAuthorityLost}
	}
	return err
}

func jobAttributes(lease JobLease) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("workflow_id", lease.WorkflowID),
		attribute.String("agent_participant_id", lease.AgentParticipantID),
		attribute.String("agent_session_id", lease.AgentSessionID),
		attribute.String("agent_turn_id", lease.AgentTurnID),
	}
}

// authorityLedger classifies a lost Agent Turn fence observed by execution
// admission as execution.ErrAuthorityLost, keeping the concrete error.
type authorityLedger struct{ ledger execution.Ledger }

func (l authorityLedger) ReserveExecution(ctx context.Context, key execution.Key, digest string) (execution.Reservation, bool, error) {
	reservation, fresh, err := l.ledger.ReserveExecution(ctx, key, digest)
	return reservation, fresh, AuthorityError(err)
}

func (l authorityLedger) BeginExecutionPhase(ctx context.Context, key execution.Key, phase execution.Phase) error {
	return AuthorityError(l.ledger.BeginExecutionPhase(ctx, key, phase))
}

func (l authorityLedger) BindSetupResource(ctx context.Context, key execution.Key, ref execution.Ref) error {
	return AuthorityError(l.ledger.BindSetupResource(ctx, key, ref))
}

func (l authorityLedger) RecordSetupStopped(ctx context.Context, key execution.Key, ref execution.Ref) error {
	return AuthorityError(l.ledger.RecordSetupStopped(ctx, key, ref))
}

func (l authorityLedger) BindExecution(ctx context.Context, key execution.Key, ref execution.Ref) error {
	return AuthorityError(l.ledger.BindExecution(ctx, key, ref))
}

func (l authorityLedger) RecordNoExecution(ctx context.Context, key execution.Key) error {
	return AuthorityError(l.ledger.RecordNoExecution(ctx, key))
}

func (l authorityLedger) RevokeExecution(ctx context.Context, key execution.Key) (execution.Reservation, bool, error) {
	reservation, revoked, err := l.ledger.RevokeExecution(ctx, key)
	return reservation, revoked, AuthorityError(err)
}

// ExecutionRecovery binds the startup reconciler and the expired-execution
// monitor to the Agent Turn ledger.
func (store *Store) ExecutionRecovery() turnexecution.RuntimeAuthority {
	return executionRecovery{store: store}
}

type executionRecovery struct {
	store *Store
}

func (recovery executionRecovery) RecoverNextExpired(ctx context.Context) (bool, error) {
	_, recovered, err := recovery.store.ClaimAndRecoverExpiredAgentTurn(ctx)
	return recovered, err
}

func (recovery executionRecovery) HasRecoverableExpired(ctx context.Context) (bool, error) {
	return recovery.store.HasRecoverableExpiredAgentTurn(ctx)
}

func (recovery executionRecovery) ClassifyRuntime(ctx context.Context, key execution.Key) (turnexecution.RuntimeDisposition, bool, error) {
	state, found, err := recovery.store.ClassifyAgentTurnRuntime(ctx, key)
	if err != nil || !found {
		return "", found, err
	}
	return runtimeDisposition(state.Disposition), true, nil
}

// runtimeDisposition projects the ledger's disposition onto its neutral
// state. An unknown value is kept, so the reconciler rejects it.
func runtimeDisposition(disposition AgentTurnRuntimeDisposition) turnexecution.RuntimeDisposition {
	switch disposition {
	case AgentTurnRuntimeActive:
		return turnexecution.RuntimeActive
	case AgentTurnRuntimeLive:
		return turnexecution.RuntimeLive
	case AgentTurnRuntimeExpired:
		return turnexecution.RuntimeExpired
	case AgentTurnRuntimeRecovery:
		return turnexecution.RuntimeRecovery
	case AgentTurnRuntimeTerminal:
		return turnexecution.RuntimeTerminal
	default:
		return turnexecution.RuntimeDisposition(disposition)
	}
}

func (recovery executionRecovery) FenceDuplicateRuntime(ctx context.Context, key execution.Key) error {
	_, err := recovery.store.FenceDuplicateAgentTurnRuntime(ctx, key)
	return AuthorityError(err)
}

func (recovery executionRecovery) RecoverExpired(ctx context.Context, key execution.Key) error {
	_, err := recovery.store.RecoverExpiredAgentTurn(ctx, key.AgentTurnID, key.ExecutionEpoch)
	return RecoveryError(err)
}

// RecoveryError classifies an execution whose ownership has not expired as
// turnexecution.ErrExecutionNotExpired and lost authority as
// execution.ErrAuthorityLost, keeping the concrete error and its message.
func RecoveryError(err error) error {
	if errors.Is(err, ErrAgentTurnNotExpired) && !errors.Is(err, turnexecution.ErrExecutionNotExpired) {
		return classifiedError{err: err, class: turnexecution.ErrExecutionNotExpired}
	}
	return AuthorityError(err)
}
