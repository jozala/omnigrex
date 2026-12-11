package turnexecution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

var (
	// ErrInvalidMutationRecoveryWorker reports an invalid mutation recovery Worker composition.
	ErrInvalidMutationRecoveryWorker = errors.New("invalid mutation recovery Worker configuration")
	// ErrMutationReconciliationUnresolved reports that a mutation's outcome
	// remained unproven, so the recovered Turn cannot settle yet.
	ErrMutationReconciliationUnresolved = errors.New("mutation reconciliation is unresolved")
	// ErrMutationReconciliationDependency reports that reconciling a mutation
	// failed before it proved any disposition.
	ErrMutationReconciliationDependency = errors.New("mutation reconciliation dependency failed")
	// ErrRecoveryUnsettled reports that the recovered Turn's stop or result
	// is not yet durable. Bindings classify their concrete error with it.
	ErrRecoveryUnsettled = errors.New("Agent Turn recovery is unsettled")
)

// MutationReconciler reconciles one reservation of a fenced Turn execution
// through the capability that owns its tool. *mcp.Gateway implements it.
type MutationReconciler interface {
	ReconcileMutation(context.Context, mcp.MutationRecovery, mcp.MutationReservation) (mcp.MutationReconciliation, error)
}

var _ MutationReconciler = (*mcp.Gateway)(nil)

// MutationReconciliationJobs claims mutation reconciliation jobs of expired
// Turn executions whose Runtime Process stop is durable; a job whose stop is
// not durable yet is not claimable.
type MutationReconciliationJobs interface {
	ClaimMutationReconciliation(ctx context.Context, owner string, leaseDuration time.Duration) (MutationReconciliationJob, bool, error)
}

// MutationReconciliationJob is the durable authority of one claimed mutation
// reconciliation job. The binding keeps the job lease private and classifies
// loss of the job or recovery fence as execution.ErrAuthorityLost, and an
// unsettled stop or result as ErrRecoveryUnsettled.
type MutationReconciliationJob interface {
	// Attributes are the owner's opaque telemetry attributes of the claim.
	Attributes() []attribute.KeyValue
	Heartbeat(context.Context, time.Duration) error
	// Prepare reads the recovered execution's durable state once its stop is
	// durable and returns the owner's opaque telemetry attributes of it.
	Prepare(context.Context) ([]attribute.KeyValue, error)
	// Mutations returns the execution's mutations that need reconciliation,
	// in invocation order: unknown ones, and successful ones whose effect
	// recovery must verify again.
	Mutations(context.Context) ([]mcp.MutationReservation, error)
	// Recovery rebuilds the execution's credential-free recovery scope and
	// ports for the next mutation. A mutation that the scope does not
	// authorize is mcp.ErrInvalidMutationReconciliation; any other error,
	// such as one out of invocation order, ends the attempt as returned.
	Recovery(context.Context, mcp.MutationReservation) (mcp.MutationRecovery, error)
	// RecordOutcome durably records the proven outcome of an unknown mutation.
	RecordOutcome(context.Context, string, mcp.MutationReconciliation) error
	// Complete completes the reconciliation barrier once every mutation is proven.
	Complete(context.Context) error
	// CompleteRecovery completes the Turn recovery that the barrier gated.
	CompleteRecovery(context.Context) error
	// AcknowledgeFailure records an inconclusive attempt; exhaustion
	// escalates the unprovable mutations.
	AcknowledgeFailure(context.Context, error, time.Duration) (MutationReconciliationFailure, error)
	// Release releases the job's lease without spending its attempt, for an
	// attempt that found the recovered execution unsettled.
	Release(context.Context) error
}

// MutationReconciliationFailure is the durable outcome of one inconclusive
// reconciliation attempt.
type MutationReconciliationFailure struct {
	// Escalated means reconciliation exhausted and the recovery is settled
	// without the unprovable outcomes.
	Escalated bool
	// Attributes are the owner's opaque telemetry attributes of the attempt.
	Attributes []attribute.KeyValue
}

// MutationRecoveryWorkerConfig controls mutation reconciliation claims, heartbeats, retries, and idle polling.
type MutationRecoveryWorkerConfig struct {
	ClaimOwner        string
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
	IdlePollInterval  time.Duration
	RetryDelay        time.Duration
	OnError           func(error)
}

// MutationRecoveryWorker resolves the unknown mutations of expired Turn
// executions after their Runtime Process stop and before a successor Turn,
// dispatching each mutation to the capability that owns its tool.
type MutationRecoveryWorker struct {
	jobs              MutationReconciliationJobs
	reconciler        MutationReconciler
	claimOwner        string
	leaseDuration     time.Duration
	heartbeatInterval time.Duration
	idlePollInterval  time.Duration
	retryDelay        time.Duration
	onError           func(error)
}

// NewMutationRecoveryWorker creates a mutation recovery Worker with explicit lease timing.
func NewMutationRecoveryWorker(jobs MutationReconciliationJobs, reconciler MutationReconciler, config MutationRecoveryWorkerConfig) (*MutationRecoveryWorker, error) {
	if nilDependency(jobs) || nilDependency(reconciler) || strings.TrimSpace(config.ClaimOwner) == "" {
		return nil, ErrInvalidMutationRecoveryWorker
	}
	if !validWorkerDuration(config.LeaseDuration) || !validWorkerDuration(config.HeartbeatInterval) ||
		config.HeartbeatInterval >= config.LeaseDuration || !validWorkerDuration(config.IdlePollInterval) ||
		!validWorkerDuration(config.RetryDelay) {
		return nil, ErrInvalidMutationRecoveryWorker
	}
	return &MutationRecoveryWorker{
		jobs: jobs, reconciler: reconciler, claimOwner: config.ClaimOwner,
		leaseDuration: config.LeaseDuration, heartbeatInterval: config.HeartbeatInterval,
		idlePollInterval: config.IdlePollInterval, retryDelay: config.RetryDelay, onError: config.OnError,
	}, nil
}

func validWorkerDuration(duration time.Duration) bool {
	return duration >= time.Microsecond && duration <= maximumWorkerDuration
}

var errRecoveryCompletion = errors.New("complete Agent Turn recovery")

// ProcessNext claims and handles at most one mutation reconciliation job.
func (worker *MutationRecoveryWorker) ProcessNext(ctx context.Context) (processed bool, err error) {
	job, claimed, err := worker.jobs.ClaimMutationReconciliation(ctx, worker.claimOwner, worker.leaseDuration)
	if err != nil {
		return false, fmt.Errorf("claim mutation reconciliation: %w", err)
	}
	if !claimed {
		return false, nil
	}
	ctx, operation := telemetry.StartOperation(ctx, telemetry.MutationRecover, job.Attributes()...)
	defer func() {
		if errors.Is(err, execution.ErrAuthorityLost) {
			telemetry.SetOutcome(ctx, telemetry.Cancelled, "fence_lost")
		}
		operation.Finish(&err)
	}()

	workCtx, cancelWork := context.WithCancel(ctx)
	heartbeatCtx, stopHeartbeat := context.WithCancel(workCtx)
	heartbeatDone := make(chan error, 1)
	go func() {
		heartbeatErr := worker.heartbeat(heartbeatCtx, job)
		if heartbeatErr != nil {
			cancelWork()
		}
		heartbeatDone <- heartbeatErr
	}()

	operationErr := worker.reconcileJob(workCtx, ctx, job)
	stopHeartbeat()
	heartbeatErr := <-heartbeatDone
	cancelWork()
	if operationErr == nil {
		return true, nil
	}
	if heartbeatErr != nil {
		return true, errors.Join(fmt.Errorf("heartbeat mutation reconciliation: %w", heartbeatErr), operationErr)
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	// A job whose stop is not durable was never ready: the attempt proves
	// nothing about its mutations, so it is not acknowledged as failed, and
	// its lease is released, so the attempt is not spent through the
	// lease's expiry.
	if errors.Is(operationErr, ErrRecoveryUnsettled) {
		if releaseErr := job.Release(ctx); releaseErr != nil {
			return true, errors.Join(operationErr, fmt.Errorf("release mutation reconciliation: %w", releaseErr))
		}
		return true, operationErr
	}
	if errors.Is(operationErr, execution.ErrAuthorityLost) || errors.Is(operationErr, errRecoveryCompletion) {
		return true, operationErr
	}

	failure, acknowledgeErr := job.AcknowledgeFailure(ctx, errors.New("mutation reconciliation remained unresolved"), worker.retryDelay)
	if acknowledgeErr != nil {
		if errors.Is(acknowledgeErr, execution.ErrAuthorityLost) {
			return true, acknowledgeErr
		}
		return true, errors.Join(operationErr, fmt.Errorf("acknowledge mutation reconciliation failure: %w", acknowledgeErr))
	}
	telemetry.AddAttributes(ctx, failure.Attributes...)
	if failure.Escalated {
		if completeErr := job.CompleteRecovery(ctx); completeErr != nil && !errors.Is(completeErr, ErrRecoveryUnsettled) {
			return true, errors.Join(operationErr, errRecoveryCompletion, completeErr)
		}
	}
	return true, operationErr
}

func (worker *MutationRecoveryWorker) reconcileJob(ctx, completionCtx context.Context, job MutationReconciliationJob) error {
	// The binding claims a job only once its Runtime Process stop is
	// durable, so the worker never waits in-process for a stop that keeps
	// failing (decision 0074): its other work goes on.
	attributes, err := job.Prepare(ctx)
	if err != nil {
		return fmt.Errorf("read mutation reconciliation context: %w", err)
	}
	telemetry.AddAttributes(ctx, attributes...)
	mutations, err := job.Mutations(ctx)
	if err != nil {
		return fmt.Errorf("list mutations for reconciliation: %w", err)
	}
	for _, mutation := range mutations {
		recovery, err := job.Recovery(ctx, mutation)
		if err != nil && !errors.Is(err, mcp.ErrInvalidMutationReconciliation) {
			return err
		}
		var reconciliation mcp.MutationReconciliation
		if err == nil {
			reconciliation, err = worker.reconciler.ReconcileMutation(ctx, recovery, mutation)
		}
		if err != nil {
			return fmt.Errorf("%w: reconcile mutation artifact", ErrMutationReconciliationDependency)
		}
		switch reconciliation.Disposition {
		case mcp.ReconciliationUnresolved:
			return ErrMutationReconciliationUnresolved
		case mcp.ReconciliationFound:
			if len(reconciliation.Result) == 0 || !json.Valid(reconciliation.Result) || reconciliation.LastError != "" {
				return errors.New("mutation reconciler returned an invalid found outcome")
			}
		case mcp.ReconciliationDefinitelyFailed:
			if strings.TrimSpace(reconciliation.LastError) == "" || len(reconciliation.Result) != 0 {
				return errors.New("mutation reconciler returned an invalid failed outcome")
			}
		default:
			return errors.New("mutation reconciler returned an invalid disposition")
		}
		if mutation.State == mcp.MutationSucceeded {
			if reconciliation.Disposition != mcp.ReconciliationFound {
				return ErrMutationReconciliationUnresolved
			}
			continue
		}
		if mutation.State != mcp.MutationUnknown && mutation.State != mcp.MutationReconciling {
			return errors.New("mutation reconciliation state is invalid")
		}
		if err := job.RecordOutcome(ctx, mutation.ID, reconciliation); err != nil {
			return fmt.Errorf("record reconciled mutation: %w", err)
		}
	}
	if err := job.Complete(ctx); err != nil {
		return fmt.Errorf("complete mutation reconciliation barrier: %w", err)
	}
	if err := job.CompleteRecovery(completionCtx); err != nil {
		if errors.Is(err, ErrRecoveryUnsettled) {
			return nil
		}
		return errors.Join(errRecoveryCompletion, err)
	}
	return nil
}

func (worker *MutationRecoveryWorker) heartbeat(ctx context.Context, job MutationReconciliationJob) error {
	ticker := time.NewTicker(worker.heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := job.Heartbeat(ctx, worker.leaseDuration); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}

// Run processes mutation reconciliation jobs until its context ends.
func (worker *MutationRecoveryWorker) Run(ctx context.Context) error {
	for {
		processed, err := worker.ProcessNext(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if worker.onError != nil {
				worker.onError(err)
			}
			if err := waitForPoll(ctx, worker.idlePollInterval); err != nil {
				return err
			}
			continue
		}
		if processed {
			continue
		}
		if err := waitForPoll(ctx, worker.idlePollInterval); err != nil {
			return err
		}
	}
}
