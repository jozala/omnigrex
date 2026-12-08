package retention

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

)

const maximumWorkerDuration = 365 * 24 * time.Hour

var (
	// ErrInvalidCleanupTargets means deletion cannot be safely authorized for the captured target set.
	ErrInvalidCleanupTargets = errors.New("invalid Assignment collection cleanup targets")
	// ErrCollectionFenceLost classifies loss of the collection job or of its
	// immutable generation fence; the job is no longer this Worker's.
	ErrCollectionFenceLost = errors.New("assignment collection authority lost")
	// ErrCollectionPermanent classifies a collection failure that retrying
	// the same generation cannot fix.
	ErrCollectionPermanent = errors.New("permanent assignment collection failure")
	// ErrCollectionDeferred classifies a durable wait for Agent Turn
	// evidence that collection must not delete yet.
	ErrCollectionDeferred = errors.New("assignment collection deferred")
)

// Classified marks cause with one of the collection failure classes. The
// marked error keeps the text and identity of cause.
func Classified(cause, class error) error {
	if cause == nil {
		return nil
	}
	return classifiedFailure{cause: cause, class: class}
}

type classifiedFailure struct{ cause, class error }

func (failure classifiedFailure) Error() string   { return failure.cause.Error() }
func (failure classifiedFailure) Unwrap() []error { return []error{failure.cause, failure.class} }

// CleanupTarget is one immutable Runtime State deletion target. SessionID is
// empty for the Assignment-level target.
type CleanupTarget struct {
	AssignmentID       string
	SessionID          string
	RuntimeStatePath   string
	RuntimeImageDigest string
}

// Collections is the durable Assignment collection boundary used by Worker.
type Collections interface {
	// ClaimCollection claims the next due collection job, if any.
	ClaimCollection(ctx context.Context, owner string, leaseDuration time.Duration) (CollectionJob, bool, error)
}

// CollectionJob is the durable authority of one claimed collection job. The
// binding keeps the job lease private and classifies its failures with
// Classified.
type CollectionJob interface {
	Heartbeat(context.Context, time.Duration) error
	// Authorize grants physical deletion authority for the job's immutable
	// target generation.
	Authorize(context.Context) ([]CleanupTarget, error)
	// Finalize records that every authorized target is absent.
	Finalize(context.Context, []CleanupTarget) error
	// AcknowledgeFailure records the failure and reports whether a retry was scheduled.
	AcknowledgeFailure(ctx context.Context, cause error, retryable bool, retryDelay time.Duration) (bool, error)
}

// Cleaner collects an authorized Participant's logical retained resources.
type Cleaner interface {
	CollectParticipant(context.Context, string) error
}

// WorkerConfig controls collection claims, heartbeats, retries, and idle polling.
type WorkerConfig struct {
	ClaimOwner        string
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
	IdlePollInterval  time.Duration
	RetryDelay        time.Duration
	OnError           func(error)
}

// Worker garbage-collects authorized Assignment runtime state while retaining database history.
type Worker struct {
	collections       Collections
	cleaner           Cleaner
	claimOwner        string
	leaseDuration     time.Duration
	heartbeatInterval time.Duration
	idlePollInterval  time.Duration
	retryDelay        time.Duration
	onError           func(error)
}

// NewWorker creates an Assignment retention worker with explicit lease timing.
func NewWorker(collections Collections, cleaner Cleaner, config WorkerConfig) (*Worker, error) {
	if nilDependency(collections) || nilDependency(cleaner) {
		return nil, errors.New("Assignment retention Worker dependency is nil")
	}
	if strings.TrimSpace(config.ClaimOwner) == "" {
		return nil, errors.New("Assignment retention Worker claim owner is empty")
	}
	if !validDuration(config.LeaseDuration) || !validDuration(config.HeartbeatInterval) ||
		config.HeartbeatInterval >= config.LeaseDuration {
		return nil, errors.New("Assignment retention Worker heartbeat must be positive and shorter than its lease")
	}
	if !validDuration(config.IdlePollInterval) || !validDuration(config.RetryDelay) {
		return nil, errors.New("Assignment retention Worker polling and retry timing is invalid")
	}
	return &Worker{
		collections: collections, cleaner: cleaner, claimOwner: config.ClaimOwner,
		leaseDuration: config.LeaseDuration, heartbeatInterval: config.HeartbeatInterval,
		idlePollInterval: config.IdlePollInterval, retryDelay: config.RetryDelay,
		onError: config.OnError,
	}, nil
}

// ProcessNext claims and durably handles at most one due COLLECT_ASSIGNMENTS job.
func (worker *Worker) ProcessNext(ctx context.Context) (bool, error) {
	job, claimed, err := worker.collections.ClaimCollection(ctx, worker.claimOwner, worker.leaseDuration)
	if err != nil {
		return false, fmt.Errorf("claim Assignment collection: %w", err)
	}
	if !claimed {
		return false, nil
	}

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

	operationErr := worker.collect(workCtx, job)
	stopHeartbeat()
	heartbeatErr := <-heartbeatDone
	cancelWork()
	if operationErr == nil {
		return true, nil
	}
	if heartbeatErr != nil {
		return true, errors.Join(fmt.Errorf("heartbeat Assignment collection: %w", heartbeatErr), operationErr)
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if errors.Is(operationErr, ErrCollectionFenceLost) {
		return true, operationErr
	}
	retryable := !errors.Is(operationErr, ErrInvalidCleanupTargets) &&
		!errors.Is(operationErr, ErrCollectionPermanent)
	retryScheduled, failErr := job.AcknowledgeFailure(ctx, operationErr, retryable, worker.retryDelay)
	if failErr != nil {
		return true, errors.Join(operationErr, fmt.Errorf("record Assignment collection failure: %w", failErr))
	}
	if errors.Is(operationErr, ErrCollectionDeferred) && retryScheduled {
		// Pending Agent Turn recovery or an uninterpreted live result is a
		// durable wait, not a collection failure.
		return true, nil
	}
	return true, operationErr
}

func (worker *Worker) collect(ctx context.Context, job CollectionJob) error {
	targets, err := job.Authorize(ctx)
	if err != nil {
		return fmt.Errorf("authorize Assignment collection: %w", err)
	}
	participants, err := cleanupParticipants(targets)
	if err != nil {
		return err
	}
	for _, participant := range participants {
		if err := worker.cleaner.CollectParticipant(ctx, participant); err != nil {
			return fmt.Errorf("ensure Assignment runtime state absent: %w", err)
		}
	}
	if err := job.Finalize(ctx, targets); err != nil {
		return fmt.Errorf("finalize Assignment collection: %w", err)
	}
	return nil
}

func cleanupParticipants(targets []CleanupTarget) ([]string, error) {
	if err := ValidateCleanupTargets(targets); err != nil {
		return nil, err
	}
	assignments := make(map[string]bool)
	for _, target := range targets {
		assignments[target.AssignmentID] = true
	}

	participants := make([]string, 0, len(assignments))
	for assignmentID := range assignments {
		participants = append(participants, assignmentID)
	}
	sort.Strings(participants)
	return participants, nil
}

func (worker *Worker) heartbeat(ctx context.Context, job CollectionJob) error {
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

// Run processes Assignment collection jobs until its context ends.
func (worker *Worker) Run(ctx context.Context) error {
	for {
		processed, err := worker.ProcessNext(ctx)
		if err != nil && ctx.Err() == nil && worker.onError != nil {
			worker.onError(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && processed {
			continue
		}
		if err := wait(ctx, worker.idlePollInterval); err != nil {
			return err
		}
	}
}

func validDuration(duration time.Duration) bool {
	return duration >= time.Microsecond && duration <= maximumWorkerDuration
}

func nilDependency(dependency any) bool {
	if dependency == nil {
		return true
	}
	value := reflect.ValueOf(dependency)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func wait(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
