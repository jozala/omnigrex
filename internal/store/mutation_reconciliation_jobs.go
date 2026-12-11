package store

import (
	"context"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel/attribute"
)

// MutationRecoveries rebuilds the credential-free recovery scope and ports of
// one mutation of a recovered execution. The coordinator that owns the
// execution implements it; a mutation that the scope does not authorize is
// mcp.ErrInvalidMutationReconciliation.
type MutationRecoveries interface {
	Recovery(context.Context, RecoveredExecution, mcp.MutationReservation) (mcp.MutationRecovery, error)
}

var _ turnexecution.MutationReconciliationJob = (*mutationReconciliationJob)(nil)

// MutationReconciliationJobs binds the mutation recovery Worker to the
// mutation reconciliation jobs of every owner; recoveries rebuilds each
// mutation's recovery scope.
func (store *Store) MutationReconciliationJobs(recoveries MutationRecoveries) turnexecution.MutationReconciliationJobs {
	return mutationReconciliationJobs{store: store, recoveries: recoveries}
}

// recoveredRuntimeStopped is the readiness of a mutation reconciliation
// job: the stop of its recovered execution's stale Runtime Process is
// durable (requireRecoveredRuntimeStopped). Until then the job is not
// claimed, so no worker waits for a stop that keeps failing, and the wait
// spends none of the job's attempts.
const recoveredRuntimeStopped = `EXISTS (
    SELECT 1 FROM agent_turns AS turn
    JOIN jobs AS stop ON stop.id = turn.stop_runtime_job_id
    WHERE turn.id = jobs.agent_turn_id AND turn.execution_epoch = jobs.execution_epoch
      AND turn.runtime_stopped_at IS NOT NULL AND stop.status = 'SUCCEEDED')`

type mutationReconciliationJobs struct {
	store      *Store
	recoveries MutationRecoveries
}

func (jobs mutationReconciliationJobs) ClaimMutationReconciliation(ctx context.Context, owner string, leaseDuration time.Duration) (turnexecution.MutationReconciliationJob, bool, error) {
	if jobs.recoveries == nil {
		return nil, false, errors.New("claim mutation reconciliation: no mutation recoveries")
	}
	lease, err := jobs.store.claimJobKind(ctx, AgentTurnRecoveryQueue, ReconcileAgentTurnMutationsJobKind, owner, leaseDuration, recoveredRuntimeStopped)
	if err != nil || lease == nil {
		return nil, false, err
	}
	return &mutationReconciliationJob{store: jobs.store, recoveries: jobs.recoveries, lease: *lease}, true, nil
}

type mutationReconciliationJob struct {
	store      *Store
	recoveries MutationRecoveries
	lease      JobLease
	recovered  RecoveredExecution
	mutations  map[string]MutationReservation
	previous   int64
}

func (job *mutationReconciliationJob) String() string { return "mutation reconciliation job" }
func (job *mutationReconciliationJob) GoString() string {
	return "store.mutationReconciliationJob{<lease redacted>}"
}

func (job *mutationReconciliationJob) Attributes() []attribute.KeyValue {
	return jobAttributes(job.lease)
}

func (job *mutationReconciliationJob) Heartbeat(ctx context.Context, extension time.Duration) error {
	return recoveryJobError(job.store.HeartbeatJob(ctx, job.lease, extension))
}

func (job *mutationReconciliationJob) Prepare(ctx context.Context) ([]attribute.KeyValue, error) {
	recovered, err := job.store.GetRecoveredExecution(ctx, job.lease)
	if err != nil {
		return nil, recoveryJobError(err)
	}
	job.recovered = recovered
	return []attribute.KeyValue{
		attribute.String("owner_kind", recovered.Owner.Kind), attribute.String("agent_participant_id", recovered.Key.AssignmentID),
	}, nil
}

func (job *mutationReconciliationJob) Mutations(ctx context.Context) ([]mcp.MutationReservation, error) {
	mutations, err := job.store.ListAgentTurnMutationsForReconciliation(ctx, job.lease)
	if err != nil {
		return nil, recoveryJobError(err)
	}
	job.mutations = make(map[string]MutationReservation, len(mutations))
	reservations := make([]mcp.MutationReservation, 0, len(mutations))
	for _, mutation := range mutations {
		job.mutations[mutation.ID] = mutation
		reservations = append(reservations, publicationRecord(mutation).MutationReservation)
	}
	return reservations, nil
}

// Recovery rebuilds the recovery of the next mutation, which must follow the
// previous one in invocation order, for the prepared execution.
func (job *mutationReconciliationJob) Recovery(ctx context.Context, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	mutation, ok := job.mutations[reservation.ID]
	if !ok || mutation.InvocationNumber <= job.previous || job.recovered.Key.AgentTurnID == "" {
		return mcp.MutationRecovery{}, errors.New("mutation reconciliation order is invalid")
	}
	job.previous = mutation.InvocationNumber
	recovered := job.recovered
	recovered.Publication = publicationRecord(mutation)
	return job.recoveries.Recovery(ctx, recovered, recovered.Publication.MutationReservation)
}

func (job *mutationReconciliationJob) RecordOutcome(ctx context.Context, id string, reconciled mcp.MutationReconciliation) error {
	var outcome RecoveredMutationOutcome
	switch reconciled.Disposition {
	case mcp.ReconciliationFound:
		outcome = RecoveredMutationOutcome{State: MutationSucceeded, Result: reconciled.Result}
	case mcp.ReconciliationDefinitelyFailed:
		outcome = RecoveredMutationOutcome{State: MutationFailed, LastError: reconciled.LastError}
	}
	_, err := job.store.ReconcileRecoveredMutation(ctx, job.lease, id, outcome)
	return recoveryJobError(err)
}

func (job *mutationReconciliationJob) Complete(ctx context.Context) error {
	_, err := job.store.CompleteAgentTurnMutationReconciliation(ctx, job.lease)
	return recoveryJobError(err)
}

// CompleteRecovery completes the recovery of the job's Turn execution.
func (job *mutationReconciliationJob) CompleteRecovery(ctx context.Context) error {
	_, err := job.store.CompleteAgentTurnRecovery(ctx, job.lease.AgentTurnID, job.lease.ExecutionEpoch)
	return recoveryJobError(err)
}

// Release releases the job's lease without spending its attempt.
func (job *mutationReconciliationJob) Release(ctx context.Context) error {
	return recoveryJobError(job.store.ReleaseAgentTurnMutationReconciliation(ctx, job.lease))
}

func (job *mutationReconciliationJob) AcknowledgeFailure(ctx context.Context, cause error, retryDelay time.Duration) (turnexecution.MutationReconciliationFailure, error) {
	acknowledgement, err := job.store.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, job.lease, cause, retryDelay)
	if err != nil {
		return turnexecution.MutationReconciliationFailure{}, recoveryJobError(err)
	}
	return turnexecution.MutationReconciliationFailure{
		Escalated: acknowledgement.Escalated,
		Attributes: []attribute.KeyValue{
			attribute.Int("unresolved_mutation_count", acknowledgement.UnresolvedMutationCount),
			attribute.Int("successful_verification_count", acknowledgement.SuccessfulVerificationCount),
			attribute.Int("verification_candidate_count", acknowledgement.VerificationCandidateCount),
		},
	}, nil
}

// recoveryJobError classifies a lost job lease or recovery fence as
// execution.ErrAuthorityLost and an unsettled recovery as
// turnexecution.ErrRecoveryUnsettled, keeping the concrete error.
func recoveryJobError(err error) error {
	err = StopJobError(err)
	if errors.Is(err, ErrAgentTurnRecoveryUnsettled) && !errors.Is(err, turnexecution.ErrRecoveryUnsettled) {
		return classifiedError{err: err, class: turnexecution.ErrRecoveryUnsettled}
	}
	return err
}
