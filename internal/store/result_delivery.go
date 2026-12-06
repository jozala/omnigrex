package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

var (
	_ turnexecution.ResultDeliveries = (*Store)(nil)
	_ turnexecution.ResultDelivery   = (*agentTurnResultDelivery)(nil)
)

// ErrLegacyResultConsumption reports a neutral acknowledgment of a legacy
// result: the legacy consumer commits its settlement, terminal corroboration
// hand-off, or recovery policy together with the consumption receipt.
var ErrLegacyResultConsumption = errors.New("a legacy result is consumed by its settlement transaction")

// ResultDeliveries returns the Store as the result-ready delivery of every
// registered route.
func (store *Store) ResultDeliveries() turnexecution.ResultDeliveries {
	return store
}

// ClaimResult implements turnexecution.ResultDeliveries. Every route shares
// one result-ready job kind; a claim selects only its own route.
func (store *Store) ClaimResult(ctx context.Context, route turnexecution.ResultRoute, owner string, leaseDuration time.Duration) (turnexecution.ResultDelivery, bool, error) {
	if !store.resultRoutes[AgentTurnResultRoute(route)] {
		return nil, false, fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(owner) != owner {
		return nil, false, errors.New("claim Agent Turn result delivery: owner is invalid")
	}
	if err := validatePositiveDuration("claim Agent Turn result delivery lease", leaseDuration); err != nil {
		return nil, false, err
	}
	token, err := randomUUID()
	if err != nil {
		return nil, false, fmt.Errorf("claim Agent Turn result delivery: %w", err)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, false, fmt.Errorf("begin Agent Turn result delivery claim: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := reclaimExpiredJobsTx(ctx, tx, jobClaimReclaimLimit, AgentTurnResultQueue, ConsumeAgentTurnResultJobKind); err != nil {
		return nil, false, fmt.Errorf("reclaim before Agent Turn result delivery claim: %w", err)
	}
	var jobID string
	err = tx.QueryRow(ctx, `
SELECT id::text
FROM jobs
WHERE queue = $1
  AND kind = $2
  AND payload->>'route' = $3
  AND status = 'AVAILABLE'
  AND available_at <= clock_timestamp()
  AND attempt_count < max_attempts
ORDER BY priority DESC, available_at, id
FOR UPDATE SKIP LOCKED
LIMIT 1`, AgentTurnResultQueue, ConsumeAgentTurnResultJobKind, string(route)).Scan(&jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return nil, false, fmt.Errorf("commit empty Agent Turn result delivery claim: %w", err)
		}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("select claimable Agent Turn result delivery: %w", err)
	}
	lease, err := leaseJobTx(ctx, tx, jobID, owner, token, leaseDuration)
	if err != nil {
		return nil, false, err
	}
	record, err := readAgentTurnResultTx(ctx, tx, `WHERE result_job_id = $1`, jobID)
	if err != nil {
		return nil, false, err
	}
	if string(record.Route) != string(route) || record.AgentTurnID != lease.AgentTurnID || record.ExecutionEpoch != lease.ExecutionEpoch {
		return nil, false, fmt.Errorf("%w: result-ready job does not match its checkpoint", ErrAgentTurnResultInvalid)
	}
	var requestID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM agent_turn_requests WHERE agent_turn_id = $1), '')`,
		record.AgentTurnID).Scan(&requestID); err != nil {
		return nil, false, fmt.Errorf("read Agent Turn request of result: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("commit Agent Turn result delivery claim: %w", err)
	}
	return &agentTurnResultDelivery{store: store, lease: *lease, result: publishedResult(requestID, record.AgentTurnResult)}, true, nil
}

// publishedResult projects a checkpoint onto the neutral result.
func publishedResult(requestID string, result AgentTurnResult) turnexecution.PublishedResult {
	technical := result.Technical
	published := turnexecution.PublishedResult{
		RequestID: requestID, AgentTurnID: result.AgentTurnID, ExecutionEpoch: result.ExecutionEpoch,
		Route: turnexecution.ResultRoute(result.Route), Digest: result.Digest,
		Technical: turnexecution.TechnicalResult{
			PromptResponse: technical.PromptResponse, PromptError: turnexecution.PromptErrorClassification(technical.PromptError),
			PromptDiagnostic: technical.PromptDiagnostic, PromptProviderDiagnostic: technical.PromptProviderDiagnostic,
			Capture: technical.Capture, PrerequisiteConflict: technical.PublicationConflict,
		},
	}
	if recovery := technical.Recovery; recovery != nil {
		published.Technical.Recovery = &turnexecution.RecoveryEnding{
			RuntimeOOM: recovery.RuntimeOOM, MutationReconciliationExhausted: recovery.MutationReconciliationExhausted,
			MutationReconciliationDiagnostic: recovery.MutationReconciliationDiagnostic,
		}
	}
	return published
}

// AgentTurnResultDeliveryLease returns the result-ready job lease of a
// delivery claimed from this Store. The legacy consumer fences its reads and
// its consumption transaction with it; its settlement, terminal corroboration
// hand-off, or recovery policy records the consumption receipt atomically.
func (store *Store) AgentTurnResultDeliveryLease(delivery turnexecution.ResultDelivery) (JobLease, error) {
	claimed, ok := delivery.(*agentTurnResultDelivery)
	if !ok || claimed.store != store {
		return JobLease{}, fmt.Errorf("%w: the delivery was not claimed from this Store", ErrJobLeaseLost)
	}
	return claimed.lease, nil
}

// AgentTurnResultDeliveryRelease reports how Release ended a delivery
// claimed from this Store; it is zero until Release succeeded. The legacy
// consumer treats a release while Issue closure owns the Turn as a durable
// wait, not a delivery failure.
func (store *Store) AgentTurnResultDeliveryRelease(delivery turnexecution.ResultDelivery) (AgentTurnResultDeliveryAcknowledgement, error) {
	claimed, ok := delivery.(*agentTurnResultDelivery)
	if !ok || claimed.store != store {
		return AgentTurnResultDeliveryAcknowledgement{}, fmt.Errorf("%w: the delivery was not claimed from this Store", ErrJobLeaseLost)
	}
	claimed.mutex.Lock()
	defer claimed.mutex.Unlock()
	return claimed.released, nil
}

// agentTurnResultDelivery is one claimed delivery attempt bound to its
// result-ready job lease.
type agentTurnResultDelivery struct {
	store  *Store
	lease  JobLease
	result turnexecution.PublishedResult

	mutex    sync.Mutex
	released AgentTurnResultDeliveryAcknowledgement
}

func (delivery *agentTurnResultDelivery) Result() turnexecution.PublishedResult {
	return delivery.result
}

func (delivery *agentTurnResultDelivery) Heartbeat(ctx context.Context, extension time.Duration) error {
	return deliveryAuthorityError(delivery.store.HeartbeatJob(ctx, delivery.lease, extension))
}

// Release ends a failed delivery attempt through the delivery failure
// acknowledgment shared by every route: the result stays pending.
func (delivery *agentTurnResultDelivery) Release(ctx context.Context, cause error, retryDelay time.Duration) error {
	if cause == nil {
		cause = errors.New("result delivery released")
	}
	acknowledgement, err := delivery.store.AcknowledgeAgentTurnResultDeliveryFailure(ctx, delivery.lease, cause, retryDelay)
	if err != nil {
		return deliveryAuthorityError(err)
	}
	delivery.mutex.Lock()
	delivery.released = acknowledgement
	delivery.mutex.Unlock()
	return nil
}

// Acknowledge implements turnexecution.ResultDelivery for every non-legacy
// route. Under the exact delivery lease it records the receipt, ends
// delivery, and finishes the Turn, so its Session admits the next request.
func (delivery *agentTurnResultDelivery) Acknowledge(ctx context.Context, receipt turnexecution.ConsumptionReceipt) error {
	if delivery.result.Route == turnexecution.ResultRoute(LegacyAgentTurnResultRoute) {
		return ErrLegacyResultConsumption
	}
	return deliveryAuthorityError(delivery.store.acknowledgeAgentTurnResult(ctx, delivery.lease, receipt.ID))
}

func (store *Store) acknowledgeAgentTurnResult(ctx context.Context, lease JobLease, receiptID string) error {
	if receiptID == "" || strings.TrimSpace(receiptID) != receiptID || len(receiptID) > maximumConsumptionReceiptBytes {
		return fmt.Errorf("%w: consumption receipt identity", ErrAgentTurnResultInvalid)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Agent Turn result acknowledgment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	replayed, err := replayAgentTurnResultReceiptTx(ctx, tx, lease, receiptID)
	if err != nil {
		return err
	}
	if replayed {
		return tx.Commit(ctx)
	}
	delivery, err := lockAgentTurnResultDeliveryTx(ctx, tx, lease)
	if err != nil {
		return err
	}
	if delivery.result.Route == LegacyAgentTurnResultRoute {
		return ErrLegacyResultConsumption
	}
	if delivery.result.recovered() {
		err = settleConsumedRecoveredAgentTurnTx(ctx, tx, delivery)
	} else {
		err = finishConsumedAgentTurnTx(ctx, tx, delivery)
	}
	if err != nil {
		return err
	}
	jobResult, err := json.Marshal(map[string]any{"consumption_receipt": receiptID})
	if err != nil {
		return err
	}
	if err := completeAgentTurnResultDeliveryTx(ctx, tx, delivery.job, receiptID, jobResult); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Agent Turn result acknowledgment: %w", err)
	}
	return nil
}

// replayAgentTurnResultReceiptTx resolves an acknowledgment of an already
// consumed result: the consuming delivery attempt replays its own receipt,
// any other receipt conflicts, and any other attempt has lost authority.
func replayAgentTurnResultReceiptTx(ctx context.Context, tx pgx.Tx, lease JobLease, receiptID string) (bool, error) {
	var recordedReceipt string
	var consumingAttempt bool
	err := tx.QueryRow(ctx, `
SELECT receipt.receipt_id,
       attempt.attempt_number = $2 AND attempt.lease_owner = $3 AND attempt.lease_token = $4
FROM agent_turn_result_receipts AS receipt
JOIN job_attempts AS attempt ON attempt.job_id = receipt.result_job_id
    AND attempt.attempt_number = receipt.result_job_attempt_number
WHERE receipt.result_job_id = $1`, lease.ID, lease.Attempt, lease.LeaseOwner, lease.LeaseToken).Scan(&recordedReceipt, &consumingAttempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Agent Turn result consumption receipt: %w", err)
	}
	if !consumingAttempt {
		return false, ErrJobLeaseLost
	}
	if recordedReceipt != receiptID {
		return false, turnexecution.ErrResultConflict
	}
	return true, nil
}

// finishConsumedAgentTurnTx finishes a Turn whose live or unclaimed result
// was consumed. Its terminal status reflects only the technical ending.
func finishConsumedAgentTurnTx(ctx context.Context, tx pgx.Tx, delivery lockedAgentTurnResultDelivery) error {
	if err := delivery.requirePending(); err != nil {
		return err
	}
	technical, turn := delivery.result.Technical, delivery.turn
	status := AgentTurnFailed
	switch {
	case technical.PromptResponse != nil:
		status = AgentTurnSucceeded
	case technical.PromptError == string(turnexecution.PromptErrorCancellation):
		status = AgentTurnInterrupted
	case technical.PromptError == string(turnexecution.PromptErrorDeadline):
		status = AgentTurnTimedOut
	}
	finished, err := tx.Exec(ctx, `
UPDATE agent_turns SET status = $4, active = FALSE, completed_at = clock_timestamp()
WHERE id = $1 AND execution_epoch = $2 AND control_revision = $3
  AND active AND status = 'SETTLING' AND owner_token IS NULL
  AND NOT mutation_admission_open AND mutation_admission_closed_at IS NOT NULL`,
		turn.ID, turn.ExecutionEpoch, turn.ControlRevision, status)
	if err != nil {
		return fmt.Errorf("finish consumed Agent Turn: %w", err)
	}
	if finished.RowsAffected() != 1 {
		return ErrAgentTurnFenceLost
	}
	return nil
}

// settleConsumedRecoveredAgentTurnTx settles the recovery of a Turn whose
// recovered result was consumed, without any Workflow policy.
func settleConsumedRecoveredAgentTurnTx(ctx context.Context, tx pgx.Tx, delivery lockedAgentTurnResultDelivery) error {
	turn := delivery.turn
	if turn.active {
		return ErrAgentTurnFenceLost
	}
	state, err := readRecoveredAgentTurnStateTx(ctx, tx, turn.ID, turn.ExecutionEpoch)
	if err != nil {
		return err
	}
	if state.settled || !state.barriersClosed() || state.continuation != recoveryContinuationPendingInfrastructure {
		return ErrAgentTurnFenceLost
	}
	return settleRecoveredHandoffTx(ctx, tx, turn.ID, turn.ExecutionEpoch, state.continuation, recoveryContinuationResultConsumed)
}

// deliveryAuthorityError classifies lost delivery or Turn authority as
// execution.ErrAuthorityLost, keeping the concrete error.
func deliveryAuthorityError(err error) error {
	if (errors.Is(err, ErrJobLeaseLost) || errors.Is(err, ErrAgentTurnFenceLost)) && !errors.Is(err, execution.ErrAuthorityLost) {
		return classifiedError{err: err, class: execution.ErrAuthorityLost}
	}
	return err
}
