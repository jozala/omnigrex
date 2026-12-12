package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel/attribute"
)

var (
	_ turnexecution.ResultDelivery = (*resultDelivery)(nil)
	_ turnexecution.StopJob        = (*stopJob)(nil)
)

// resultState is the immutable published checkpoint of one Turn/epoch.
type resultState struct {
	published turnexecution.PublishedResult
	// claim is the execution claim that published it; zero for a result
	// published without a live execution.
	claim uint64
}

// deliveryState is the result-ready delivery of one published checkpoint.
type deliveryState struct {
	jobState
	turn        *turnState
	lease       uint64
	expiresAt   time.Time
	availableAt time.Time
	consumed    bool
	receipt     string
	// consumedBy is the delivery lease that acknowledged consumption.
	consumedBy uint64
}

// stopJobState is the stale-runtime stop job of one execution fenced into
// recovery.
type stopJobState struct {
	jobState
	turn        *turnState
	lease       uint64
	expiresAt   time.Time
	availableAt time.Time
	done        bool
}

// publication builds the checkpoint of technical for turn with its digest.
func publication(turn *turnState, technical turnexecution.TechnicalResult) (turnexecution.PublishedResult, error) {
	published := turnexecution.PublishedResult{
		RequestID: turn.request.request.ID, AgentTurnID: turn.id, ExecutionEpoch: turn.key.ExecutionEpoch,
		Route: turn.request.request.Route, Technical: technical,
	}
	encoded, err := json.Marshal(struct {
		RequestID      string                        `json:"request_id"`
		AgentTurnID    string                        `json:"agent_turn_id"`
		ExecutionEpoch int64                         `json:"execution_epoch"`
		Route          turnexecution.ResultRoute     `json:"route"`
		Technical      turnexecution.TechnicalResult `json:"technical"`
	}{published.RequestID, published.AgentTurnID, published.ExecutionEpoch, published.Route, technical})
	if err != nil {
		return turnexecution.PublishedResult{}, fmt.Errorf("%w: %v", turnexecution.ErrResultInvalid, err)
	}
	digest := sha256.Sum256(encoded)
	published.Digest = hex.EncodeToString(digest[:])
	return published, nil
}

// publishLocked records the checkpoint and its result-ready delivery, and
// transfers the Turn out of execution. Callers hold the mutex.
func (platform *Platform) publishLocked(turn *turnState, published turnexecution.PublishedResult, claim uint64) error {
	// The published result ends the execution's authority, so a retry of
	// its request may continue its operation lineage.
	if turn.ledger != nil {
		if err := platform.ledgers.Revoke(turn.key); err != nil {
			return err
		}
	}
	turn.result = &resultState{published: published, claim: claim}
	turn.phase = phasePublished
	platform.deliveries = append(platform.deliveries, &deliveryState{jobState: platform.newJob(), turn: turn, availableAt: platform.now()})
	return nil
}

// ClaimResult implements turnexecution.ResultDeliveries.
func (platform *Platform) ClaimResult(_ context.Context, route turnexecution.ResultRoute, owner string, leaseDuration time.Duration) (turnexecution.ResultDelivery, bool, error) {
	if !platform.routes[route] {
		return nil, false, fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	if !validOwner(owner) || !validLease(leaseDuration) {
		return nil, false, errors.New("claim memory result delivery: invalid owner or lease")
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	now := platform.now()
	// The delivery available longest is claimed first, as the PostgreSQL
	// binding claims it, so a delivery retried at once never starves another.
	var next *deliveryState
	for _, delivery := range platform.deliveries {
		if delivery.consumed || delivery.turn.result.published.Route != route ||
			delivery.lease != 0 && now.Before(delivery.expiresAt) {
			continue
		}
		if delivery.lease != 0 {
			delivery.lease, delivery.availableAt = 0, now.Add(platform.expiredLocked(&delivery.jobState, turnexecution.ExhaustedResultDelivery, delivery.turn))
		}
		if !now.Before(delivery.availableAt) && (next == nil || delivery.availableAt.Before(next.availableAt)) {
			next = delivery
		}
	}
	if next == nil {
		return nil, false, nil
	}
	next.attempts++
	next.lease, next.expiresAt = platform.next(), now.Add(leaseDuration)
	return &resultDelivery{platform: platform, delivery: next, lease: next.lease}, true, nil
}

// resultDelivery is one claimed delivery attempt.
type resultDelivery struct {
	platform *Platform
	delivery *deliveryState
	lease    uint64
}

func (claimed *resultDelivery) Result() turnexecution.PublishedResult {
	return claimed.delivery.turn.result.published
}

// live reports whether this attempt still holds the delivery lease. Callers
// hold the mutex.
func (claimed *resultDelivery) live() bool {
	delivery := claimed.delivery
	return !delivery.consumed && delivery.lease == claimed.lease && claimed.platform.now().Before(delivery.expiresAt)
}

func (claimed *resultDelivery) Heartbeat(_ context.Context, extension time.Duration) error {
	if !validLease(extension) {
		return errors.New("heartbeat memory result delivery: invalid extension")
	}
	claimed.platform.mutex.Lock()
	defer claimed.platform.mutex.Unlock()
	if !claimed.live() {
		return execution.ErrAuthorityLost
	}
	claimed.delivery.expiresAt = claimed.platform.now().Add(extension)
	return nil
}

// Release ends a failed delivery attempt; after the delivery exhausted its
// attempts it keeps retrying with backoff, and its first exhaustion records
// its exhaustion notice (decision 0074).
func (claimed *resultDelivery) Release(_ context.Context, cause error, retryDelay time.Duration) error {
	if retryDelay < 0 || cause == nil {
		return errors.New("release memory result delivery: negative retry delay or no cause")
	}
	claimed.platform.mutex.Lock()
	defer claimed.platform.mutex.Unlock()
	if !claimed.live() {
		return execution.ErrAuthorityLost
	}
	delivery := claimed.delivery
	retryDelay = claimed.platform.failedLocked(&delivery.jobState, turnexecution.ExhaustedResultDelivery, delivery.turn, cause.Error(), retryDelay)
	delivery.lease, delivery.availableAt = 0, claimed.platform.now().Add(retryDelay)
	return nil
}

// Acknowledge records consumption and finishes the Turn: its Session admits
// the next request.
func (claimed *resultDelivery) Acknowledge(_ context.Context, receipt turnexecution.ConsumptionReceipt) error {
	if receipt.ID == "" || strings.TrimSpace(receipt.ID) != receipt.ID {
		return errors.New("acknowledge memory result delivery: receipt identity is required")
	}
	claimed.platform.mutex.Lock()
	defer claimed.platform.mutex.Unlock()
	delivery := claimed.delivery
	if delivery.consumed && delivery.consumedBy == claimed.lease {
		if delivery.receipt != receipt.ID {
			return turnexecution.ErrResultConflict
		}
		return nil
	}
	if !claimed.live() {
		return execution.ErrAuthorityLost
	}
	delivery.consumed, delivery.receipt, delivery.consumedBy = true, receipt.ID, claimed.lease
	delivery.turn.phase = phaseConsumed
	return nil
}

// recoverLocked fences the execution into durable recovery: its authority
// and mutation admission end, and a stale-runtime stop job is enqueued.
// Callers hold the Turn's fence exclusively and the mutex.
func (platform *Platform) recoverLocked(turn *turnState) error {
	turn.phase, turn.admissionOpen, turn.admissionClosed = phaseRecovering, false, true
	if turn.ledger != nil {
		if err := platform.ledgers.Revoke(turn.key); err != nil {
			return err
		}
	}
	platform.stops = append(platform.stops, &stopJobState{jobState: platform.newJob(), turn: turn, availableAt: platform.now()})
	return nil
}

// RecoverNextExpired implements turnexecution.ExpiredExecutions. An
// execution whose lease expired is never adopted: it is fenced into
// recovery, which stops its Runtime Process and publishes a recovered result.
func (platform *Platform) RecoverNextExpired(context.Context) (bool, error) {
	for {
		platform.mutex.Lock()
		var expired *turnState
		now := platform.now()
		for _, turn := range platform.turns {
			if turn.phase == phaseExecuting && !now.Before(turn.leaseExpiresAt) {
				expired = turn
				break
			}
		}
		platform.mutex.Unlock()
		if expired == nil {
			return false, nil
		}
		// Revocation waits for fenced operations that already hold the fence.
		expired.fence.Lock()
		platform.mutex.Lock()
		recovered := false
		var err error
		if expired.phase == phaseExecuting && !platform.now().Before(expired.leaseExpiresAt) {
			err, recovered = platform.recoverLocked(expired), true
		}
		platform.mutex.Unlock()
		expired.fence.Unlock()
		if recovered || err != nil {
			return recovered && err == nil, err
		}
	}
}

// ClaimStaleRuntimeStop implements turnexecution.StopJobs.
func (platform *Platform) ClaimStaleRuntimeStop(_ context.Context, owner string, leaseDuration time.Duration) (turnexecution.StopJob, bool, error) {
	if !validOwner(owner) || !validLease(leaseDuration) {
		return nil, false, errors.New("claim memory stale-runtime stop: invalid owner or lease")
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	now := platform.now()
	for _, job := range platform.stops {
		if job.done || job.lease != 0 && now.Before(job.expiresAt) {
			continue
		}
		if job.lease != 0 {
			job.lease, job.availableAt = 0, now.Add(platform.expiredLocked(&job.jobState, turnexecution.ExhaustedRuntimeStop, job.turn))
		}
		if now.Before(job.availableAt) {
			continue
		}
		job.attempts++
		job.lease, job.expiresAt = platform.next(), now.Add(leaseDuration)
		return &stopJob{platform: platform, job: job, lease: job.lease}, true, nil
	}
	return nil, false, nil
}

// stopJob is the authority of one claimed stale-runtime stop job.
type stopJob struct {
	platform *Platform
	job      *stopJobState
	lease    uint64
}

func (claimed *stopJob) locked(operation func(*turnState) error) error {
	claimed.platform.mutex.Lock()
	defer claimed.platform.mutex.Unlock()
	job := claimed.job
	if job.done || job.lease != claimed.lease || !claimed.platform.now().Before(job.expiresAt) || job.turn.phase != phaseRecovering {
		return execution.ErrAuthorityLost
	}
	return operation(job.turn)
}

func (claimed *stopJob) Attributes() []attribute.KeyValue {
	return (&claimedTurn{turn: claimed.job.turn}).Attributes()
}

func (claimed *stopJob) Key() (execution.Key, error) {
	key := claimed.job.turn.key
	key.RuntimeProfileName, key.RuntimeProfileVersion = "", ""
	return key, nil
}

func (claimed *stopJob) Heartbeat(_ context.Context, extension time.Duration) error {
	if !validLease(extension) {
		return errors.New("heartbeat memory stale-runtime stop: invalid extension")
	}
	return claimed.locked(func(*turnState) error {
		claimed.job.expiresAt = claimed.platform.now().Add(extension)
		return nil
	})
}

func (claimed *stopJob) CleanupContext(context.Context) (turnexecution.StopCleanup, error) {
	var cleanup turnexecution.StopCleanup
	err := claimed.locked(func(turn *turnState) error {
		cleanup = turnexecution.StopCleanup{
			AssignmentID: turn.key.AssignmentID, RuntimeProfileName: turn.key.RuntimeProfileName,
			RuntimeProfileVersion: turn.key.RuntimeProfileVersion,
			Attributes:            []attribute.KeyValue{attribute.String("agent_participant_id", turn.key.AssignmentID)},
		}
		return nil
	})
	return cleanup, err
}

// WithCleanupFence runs operation while the stop job holds the recovery
// fence; no other stop of this execution can complete meanwhile.
func (claimed *stopJob) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	turn := claimed.job.turn
	turn.fence.RLock()
	defer turn.fence.RUnlock()
	if err := claimed.locked(func(*turnState) error { return nil }); err != nil {
		return err
	}
	return operation(ctx)
}

func (claimed *stopJob) RecordRuntimeOOM(_ context.Context, resource string, exitCode int) error {
	if resource == "" || exitCode < 0 {
		return errors.New("record memory recovered Runtime Process OOM: invalid evidence")
	}
	return claimed.locked(func(turn *turnState) error {
		turn.runtimeOOM = true
		return nil
	})
}

// RecordNeverStarted records the proof that the execution's exact main
// resource was created and never started, after revoking further dispatch,
// as the PostgreSQL binding does. Only an execution without prompt activity
// has the proof: a Session binding may predate this execution, so it does
// not deny it.
func (claimed *stopJob) RecordNeverStarted(_ context.Context, resource string) error {
	return claimed.locked(func(turn *turnState) error {
		reservation := revokeExecutionLocked(turn)
		if resource == "" || reservation.Phase != execution.Main || reservation.Resource != resource || !reservation.CreationSettled ||
			promptActivity(turn) {
			return execution.ErrConflict
		}
		turn.neverStarted = true
		return nil
	})
}

// TerminalCaptureRequired revokes further dispatch of the execution, then
// exempts only an execution without prompt activity that had no main
// Runtime Process or whose main resource is proven to have stopped without
// a prompt (an unprompted cleanup or a never-started proof).
func (claimed *stopJob) TerminalCaptureRequired(context.Context) (bool, error) {
	required := true
	err := claimed.locked(func(turn *turnState) error {
		reservation := revokeExecutionLocked(turn)
		noMainDispatch := reservation.Phase == execution.Reserved || reservation.Phase == execution.Setup
		noCreationEffects := reservation.Phase == execution.Main && reservation.CreationSettled && reservation.Resource == ""
		proven := turn.unprompted || turn.neverStarted
		required = promptActivity(turn) || !proven && (!(noMainDispatch || noCreationEffects) || reservation.Resource != "")
		return nil
	})
	return required, err
}

// promptActivity reports whether a prompt may have run for the execution:
// mutation admission opened, or prompt evidence other than an
// early-prerequisite subscription failure was recorded.
func promptActivity(turn *turnState) bool {
	early := turn.prompt != nil && turn.prompt.stopReason == "" && turnexecution.SubscriptionPromptFailure(turn.prompt.class)
	return turn.ledger != nil || turn.admissionOpen || turn.prompt != nil && !early
}

// AcknowledgeStopped completes the stop. When every admitted mutation of the
// execution is settled it publishes the recovered result; otherwise the Turn
// stays recovering, because this binding has no mutation reconciliation.
func (claimed *stopJob) AcknowledgeStopped(context.Context) error {
	return claimed.locked(func(turn *turnState) error {
		claimed.job.done = true
		if len(claimed.platform.ledgers.Unsettled(turn.key)) != 0 {
			return nil
		}
		published, err := publication(turn, turnexecution.TechnicalResult{
			Recovery: &turnexecution.RecoveryEnding{RuntimeOOM: turn.runtimeOOM},
		})
		if err != nil {
			return err
		}
		return claimed.platform.publishLocked(turn, published, 0)
	})
}

// AcknowledgeStopFailure ends a failed stop attempt; after the job exhausted
// its attempts it keeps retrying with backoff while the recovery is
// unsettled, and its first exhaustion records its exhaustion notice
// (decision 0074).
func (claimed *stopJob) AcknowledgeStopFailure(_ context.Context, cause error, retryDelay time.Duration) error {
	if retryDelay < 0 || cause == nil {
		return errors.New("acknowledge memory stale-runtime stop failure: negative retry delay or no cause")
	}
	return claimed.locked(func(turn *turnState) error {
		job := claimed.job
		retryDelay = claimed.platform.failedLocked(&job.jobState, turnexecution.ExhaustedRuntimeStop, turn, cause.Error(), retryDelay)
		job.lease, job.availableAt = 0, claimed.platform.now().Add(retryDelay)
		return nil
	})
}
