package turnexecution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
)

// StopJobs claims durable stale-runtime stop jobs of expired or fenced Turn
// executions.
type StopJobs interface {
	ClaimStaleRuntimeStop(ctx context.Context, owner string, leaseDuration time.Duration) (StopJob, bool, error)
}

// StopJob is the PostgreSQL-bound authority of one claimed stale-runtime stop
// job. The binding keeps the job lease private and classifies loss of the job
// or recovery fence as execution.ErrAuthorityLost.
type StopJob interface {
	// Attributes are the owner's opaque telemetry attributes of the claim.
	Attributes() []attribute.KeyValue
	// Key is the stopped execution's identity without its Runtime Profile;
	// a job without a valid identity is rejected.
	Key() (execution.Key, error)
	Heartbeat(context.Context, time.Duration) error
	// CleanupContext reads what the stop needs about the source Participant.
	CleanupContext(context.Context) (StopCleanup, error)
	// WithCleanupFence holds the live recovery fence for a short workspace detachment.
	WithCleanupFence(context.Context, func(context.Context) error) error
	RecordRuntimeOOM(context.Context, string, int) error
	// RecordNeverStarted records a positive no-start observation of the exact resource.
	RecordNeverStarted(context.Context, string) error
	// TerminalCaptureRequired fences further dispatch and exempts only a
	// durably proven preparation-only execution from terminal capture.
	TerminalCaptureRequired(context.Context) (bool, error)
	AcknowledgeStopped(context.Context) error
	AcknowledgeStopFailure(context.Context, error, time.Duration) error
}

// StopCleanup is the source Participant of a stopped execution.
type StopCleanup struct {
	AssignmentID          string
	RuntimeProfileName    string
	RuntimeProfileVersion string
	// DiscardWorkspace removes the workspace after the runtime is removed.
	DiscardWorkspace bool
	// Attributes are opaque telemetry attributes of the Participant.
	Attributes []attribute.KeyValue
}

// ExactRuntimeCleaner confirms stop without destroying the workspace needed for capture.
type ExactRuntimeCleaner interface {
	execution.Cleaner
	EnsureKeyStopped(context.Context, execution.Key) error
}

// WorkspaceDiscarder captures, cleans, and removes a recovered execution's workspace.
type WorkspaceDiscarder interface {
	Capture(context.Context, execution.CaptureRequest) (execution.CaptureRef, error)
	Discard(context.Context, execution.WorkspaceRef, workspace.WorkspaceFence) error
	CleanupTurnPaths(context.Context, string, string, workspace.WorkspaceFence) error
}

// StopWorkerConfig controls stale-runtime recovery claims, heartbeats, retries, and idle polling.
type StopWorkerConfig struct {
	ClaimOwner           string
	LeaseDuration        time.Duration
	HeartbeatInterval    time.Duration
	IdlePollInterval     time.Duration
	CleanupRetryInterval time.Duration
	OnError              func(error)
}

// StopWorker makes stale-runtime stop jobs reachable from the durable queue.
type StopWorker struct {
	jobs                 StopJobs
	cleaner              ExactRuntimeCleaner
	workspaces           WorkspaceDiscarder
	claimOwner           string
	leaseDuration        time.Duration
	heartbeatInterval    time.Duration
	idlePollInterval     time.Duration
	cleanupRetryInterval time.Duration
	onError              func(error)
}

// NewStopWorker creates a stale-runtime recovery worker with explicit lease timing.
func NewStopWorker(jobs StopJobs, cleaner ExactRuntimeCleaner, workspaces WorkspaceDiscarder, config StopWorkerConfig) (*StopWorker, error) {
	if nilDependency(jobs) || nilDependency(cleaner) || nilDependency(workspaces) {
		return nil, errors.New("stale Runtime Process stop Worker dependency is nil")
	}
	if strings.TrimSpace(config.ClaimOwner) == "" {
		return nil, errors.New("stale Runtime Process stop Worker claim owner is empty")
	}
	if !validStopWorkerDuration(config.LeaseDuration) || !validStopWorkerDuration(config.HeartbeatInterval) ||
		config.HeartbeatInterval >= config.LeaseDuration {
		return nil, errors.New("stale Runtime Process stop Worker heartbeat must be positive and shorter than its lease")
	}
	if !validStopWorkerDuration(config.IdlePollInterval) || !validStopWorkerDuration(config.CleanupRetryInterval) {
		return nil, errors.New("stale Runtime Process stop Worker polling and retry timing is invalid")
	}
	return &StopWorker{
		jobs: jobs, cleaner: cleaner, workspaces: workspaces, claimOwner: config.ClaimOwner,
		leaseDuration: config.LeaseDuration, heartbeatInterval: config.HeartbeatInterval,
		idlePollInterval: config.IdlePollInterval, cleanupRetryInterval: config.CleanupRetryInterval,
		onError: config.OnError,
	}, nil
}

// ProcessNext claims and handles at most one stale-runtime stop job.
func (worker *StopWorker) ProcessNext(ctx context.Context) (processed bool, err error) {
	job, claimed, err := worker.jobs.ClaimStaleRuntimeStop(ctx, worker.claimOwner, worker.leaseDuration)
	if err != nil {
		return false, fmt.Errorf("claim stale Runtime Process stop: %w", err)
	}
	if !claimed {
		return false, nil
	}
	ctx, operation := telemetry.StartOperation(ctx, telemetry.RuntimeProcessCleanup, job.Attributes()...)
	defer finishOperation(ctx, operation, &err)
	key, err := job.Key()
	if err != nil {
		return true, err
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

	operationErr := worker.stopRuntime(workCtx, job, key)
	stopHeartbeat()
	heartbeatErr := <-heartbeatDone
	// The acknowledgement ends the lease as it commits, so no heartbeat may run beside it.
	if operationErr == nil && heartbeatErr == nil {
		if err := job.AcknowledgeStopped(workCtx); err != nil {
			operationErr = fmt.Errorf("acknowledge stale Runtime Process stopped: %w", err)
		}
	}
	cancelWork()
	if operationErr == nil && heartbeatErr == nil {
		return true, nil
	}
	if heartbeatErr != nil {
		return true, errors.Join(fmt.Errorf("heartbeat stale Runtime Process stop: %w", heartbeatErr), operationErr)
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if staleStopWorkerFence(operationErr) {
		return true, operationErr
	}
	if acknowledgeErr := job.AcknowledgeStopFailure(ctx, operationErr, worker.cleanupRetryInterval); acknowledgeErr != nil {
		return true, errors.Join(operationErr, fmt.Errorf("acknowledge stale Runtime Process stop failure: %w", acknowledgeErr))
	}
	return true, operationErr
}

func (worker *StopWorker) stopRuntime(ctx context.Context, job StopJob, key execution.Key) error {
	cleanup, err := job.CleanupContext(ctx)
	if err != nil {
		return fmt.Errorf("read stale Runtime Process cleanup context: %w", err)
	}
	telemetry.AddAttributes(ctx, cleanup.Attributes...)
	if cleanup.RuntimeProfileName == "" || cleanup.RuntimeProfileVersion == "" {
		return errors.New("stale Runtime Process has no immutable Runtime Profile identity")
	}
	if cleanup.AssignmentID != key.AssignmentID {
		return execution.ErrConflict
	}
	key.RuntimeProfileName, key.RuntimeProfileVersion = cleanup.RuntimeProfileName, cleanup.RuntimeProfileVersion
	observation, err := worker.cleaner.ObserveKeyExit(ctx, key)
	if err != nil {
		return fmt.Errorf("inspect stale Runtime Process before removal: %w", err)
	}
	if observation.NeverStarted && (observation.Resource == "" || observation.Exited || observation.Running || observation.OOMKilled) {
		return execution.ErrConflict
	}
	if observation.Exited && observation.OOMKilled {
		if err := job.RecordRuntimeOOM(ctx, string(observation.Resource), observation.ExitCode); err != nil {
			return fmt.Errorf("persist recovered Runtime Process OOM before removal: %w", err)
		}
	}

	if err := worker.cleaner.EnsureKeyStopped(ctx, key); err != nil {
		return fmt.Errorf("confirm stale Runtime Process stopped: %w", err)
	}
	if observation.NeverStarted {
		// A delayed native start cannot have admitted a prompt before the
		// backend's positive no-start observation. Recovery fences any new
		// prompt/creation, records that fact, and removes the exact ID below
		// before acknowledging cleanup. Created is not a terminal snapshot.
		if err := job.RecordNeverStarted(ctx, string(observation.Resource)); err != nil {
			return fmt.Errorf("record never-started Runtime Process cleanup: %w", err)
		}
	}
	// Evaluate no-main-dispatch evidence only after exact-key stop/revocation.
	// Historical Session binding does not establish admission for this Turn.
	captureRequired, err := job.TerminalCaptureRequired(ctx)
	if err != nil {
		return fmt.Errorf("read recovered terminal capture requirement: %w", err)
	}
	if captureRequired {
		if _, err := captureTerminalWorkspace(ctx, key, worker.workspaces.Capture, job.WithCleanupFence); err != nil {
			return fmt.Errorf("capture recovered Agent Turn workspace: %w", err)
		}
	} else if err := job.WithCleanupFence(ctx, func(context.Context) error { return nil }); err != nil {
		return fmt.Errorf("validate preparation-only runtime cleanup: %w", err)
	}
	if err := worker.cleaner.EnsureKeyAbsent(ctx, key); err != nil {
		return fmt.Errorf("ensure stale Runtime Process absent: %w", err)
	}
	if err := worker.workspaces.CleanupTurnPaths(ctx, cleanup.AssignmentID, key.AgentTurnID, job.WithCleanupFence); err != nil {
		return fmt.Errorf("clean recovered Agent Turn scratch: %w", err)
	}

	if cleanup.DiscardWorkspace {
		if err := worker.workspaces.Discard(ctx, execution.WorkspaceRef{Key: key}, job.WithCleanupFence); err != nil {
			return fmt.Errorf("discard recovered Agent workspace: %w", err)
		}
	}

	return nil
}

func (worker *StopWorker) heartbeat(ctx context.Context, job StopJob) error {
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

// Run processes stale-runtime recovery jobs until its context ends or its fence is lost.
func (worker *StopWorker) Run(ctx context.Context) error {
	for {
		processed, err := worker.ProcessNext(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if staleStopWorkerFence(err) {
				return err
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

func validStopWorkerDuration(duration time.Duration) bool {
	return duration >= time.Microsecond && duration <= maximumWorkerDuration
}

func staleStopWorkerFence(err error) bool {
	return errors.Is(err, execution.ErrAuthorityLost)
}
