package turnexecution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
)

var ErrInvalidExecutionWorker = errors.New("invalid Agent Turn execution Worker")

const finalizationAttemptLimit = 3

// ExecutionRuntime is the minimal live runtime retained after launch readiness.
type ExecutionRuntime interface {
	AgentConnection() TurnConnection
	PreparedStepBudget() *stepbudget.Limit
	ConfirmedOOM() bool
	// CloseMCP revokes MCP authority and cancels admitted mutations.
	CloseMCP(context.Context) error
	// DrainMCP revokes MCP authority and lets admitted mutations finish.
	DrainMCP(context.Context) error
	Cleanup(context.Context) error
}

// ExecutionLauncher launches one prepared runtime without prompting it.
type ExecutionLauncher interface {
	LaunchExecution(context.Context, LaunchRequest) (ExecutionRuntime, error)
}

// ExecutionWorkspace resolves retained terminal evidence for one exact execution.
type ExecutionWorkspace interface {
	TerminalCapture(context.Context, execution.Key) (execution.CaptureRef, error)
}

var (
	_ ExecutionLauncher  = (*Launcher)(nil)
	_ ExecutionWorkspace = (*workspace.Lifecycle)(nil)
)

// ExecutionWorkerDependencies are stable production services, each narrowed to this worker's use.
type ExecutionWorkerDependencies struct {
	Turns          TurnSource
	Launcher       ExecutionLauncher
	Workspace      ExecutionWorkspace
	Subscription   SubscriptionAccess
	AgentEventSink agentevent.Sink
}

// ExecutionWorkerConfig controls execution ownership, deadlines, capacity, and in-memory provider credentials.
type ExecutionWorkerConfig struct {
	ClaimOwner             string
	LeaseDuration          time.Duration
	HeartbeatInterval      time.Duration
	IdlePollInterval       time.Duration
	TurnTimeout            time.Duration
	CleanupTimeout         time.Duration
	ConcurrencyLimit       int
	ProviderCredentialJSON json.RawMessage
	OnError                func(error)
}

func (ExecutionWorkerConfig) String() string { return "Agent Turn execution Worker config" }
func (ExecutionWorkerConfig) GoString() string {
	return "turnexecution.ExecutionWorkerConfig{<credentials redacted>}"
}

// ExecutionWorker claims and executes Agent Turns without owning process
// construction details or interpreting their results.
type ExecutionWorker struct {
	turns              TurnSource
	launcher           ExecutionLauncher
	workspace          ExecutionWorkspace
	subscription       SubscriptionAccess
	claimOwner         string
	leaseDuration      time.Duration
	heartbeatInterval  time.Duration
	idlePollInterval   time.Duration
	turnTimeout        time.Duration
	cleanupTimeout     time.Duration
	concurrencyLimit   int
	providerCredential json.RawMessage
	onError            func(error)
	agentEventSink     agentevent.Sink
}

func (*ExecutionWorker) String() string { return "Agent Turn execution Worker" }
func (*ExecutionWorker) GoString() string {
	return "turnexecution.ExecutionWorker{<credentials redacted>}"
}

// NewExecutionWorker validates all dependencies and takes private copies of provider credentials.
func NewExecutionWorker(dependencies ExecutionWorkerDependencies, config ExecutionWorkerConfig) (*ExecutionWorker, error) {
	if nilDependency(dependencies.Turns) || nilDependency(dependencies.Launcher) || nilDependency(dependencies.Workspace) {
		return nil, fmt.Errorf("%w: dependency is nil", ErrInvalidExecutionWorker)
	}
	if strings.TrimSpace(config.ClaimOwner) == "" || strings.TrimSpace(config.ClaimOwner) != config.ClaimOwner {
		return nil, fmt.Errorf("%w: claim owner", ErrInvalidExecutionWorker)
	}
	if !validExecutionDuration(config.LeaseDuration) || !validExecutionDuration(config.HeartbeatInterval) ||
		config.HeartbeatInterval >= config.LeaseDuration || !validExecutionDuration(config.IdlePollInterval) ||
		!validExecutionDuration(config.TurnTimeout) || !validExecutionDuration(config.CleanupTimeout) {
		return nil, fmt.Errorf("%w: timing", ErrInvalidExecutionWorker)
	}
	if config.ConcurrencyLimit <= 0 || config.ConcurrencyLimit > 10_000 {
		return nil, fmt.Errorf("%w: concurrency limit", ErrInvalidExecutionWorker)
	}
	providerCredential, err := copyProviderCredential(config.ProviderCredentialJSON)
	if err != nil {
		return nil, err
	}
	return &ExecutionWorker{
		turns: dependencies.Turns, launcher: dependencies.Launcher, workspace: dependencies.Workspace,
		subscription: dependencies.Subscription, claimOwner: config.ClaimOwner, leaseDuration: config.LeaseDuration,
		heartbeatInterval: config.HeartbeatInterval, idlePollInterval: config.IdlePollInterval,
		turnTimeout: config.TurnTimeout, cleanupTimeout: config.CleanupTimeout,
		concurrencyLimit: config.ConcurrencyLimit, providerCredential: providerCredential,
		onError: config.OnError, agentEventSink: dependencies.AgentEventSink,
	}, nil
}

// ProcessNext atomically claims and executes at most one Agent Turn and
// durably publishes its technical result for the registered result consumer.
func (worker *ExecutionWorker) ProcessNext(ctx context.Context) (processed bool, err error) {
	claim, acquired, err := worker.turns.Claim(ctx, worker.claimOwner, worker.leaseDuration, worker.concurrencyLimit)
	if err != nil {
		return false, fmt.Errorf("claim and acquire Agent Turn: %w", err)
	}
	if !acquired {
		return false, nil
	}
	ctx, operation := telemetry.StartOperation(ctx, telemetry.AgentTurnExecute, claim.Turn.Attributes()...)
	defer finishOperation(ctx, operation, &err)

	secrets := providerCredentialSecrets(worker.providerCredential)
	defer func() {
		if err != nil {
			err = sanitizeLaunchError(err, secrets)
		}
	}()
	heartbeat := worker.startHeartbeat(ctx, claim.Turn)
	if heartbeat.initialErr != nil {
		heartbeat.stop()
		return true, fmt.Errorf("heartbeat acquired Agent Turn: %w", heartbeat.initialErr)
	}
	// The Turn budget begins before Runtime Process launch and preparation, not
	// when the first model prompt is submitted. Lease-backed cleanup remains
	// independent so a deadline cannot bypass the stop/capture barrier.
	turnCtx, cancelTurn := context.WithTimeout(heartbeat.workCtx, worker.turnTimeout)
	usage := startUsageRecorder(ctx, worker.agentEventSink, claim.Turn.Authority().Key.AgentTurnID)
	released, operationErr := worker.execute(turnCtx, heartbeat.leaseCtx, &heartbeat, claim, usage, &secrets)
	cancelTurn()
	heartbeatErr := heartbeat.stop()
	// The result is published, so what the store is slow to take delays no Turn.
	usage.wait()
	if operationErr != nil {
		if heartbeatErr != nil && !released {
			return true, errors.Join(fmt.Errorf("heartbeat Agent Turn: %w", heartbeatErr), operationErr)
		}
		return true, operationErr
	}
	if heartbeatErr != nil && !released {
		return true, fmt.Errorf("heartbeat Agent Turn: %w", heartbeatErr)
	}
	return true, nil
}

func (worker *ExecutionWorker) execute(workCtx, leaseCtx context.Context, heartbeat *executionHeartbeat, claim Claim, usage *usageRecorder, secrets *[]string) (bool, error) {
	turn, application := claim.Turn, claim.Application
	defer worker.tellEnd(leaseCtx, turn)
	// A cancellation request may end the work before or while the Turn is
	// described. The execution still holds its lease, so it reads its fenced
	// description under the lease and finalizes as cancelled without launch.
	description, err := application.Describe(workCtx)
	if err != nil && cancellationRequested(workCtx) {
		description, err = application.Describe(leaseCtx)
	}
	if err != nil {
		return false, fmt.Errorf("get fenced Agent Turn execution context: %w", err)
	}
	telemetry.AddAttributes(workCtx, description.Attributes...)
	var operationErr error
	if cancellationRequested(workCtx) {
		operationErr = context.Cause(workCtx)
	}
	usingSubscription := false
	if operationErr == nil && !nilDependency(worker.subscription) && description.ProviderAuthEntitled {
		usingSubscription = true
		operationErr = worker.subscription.Check()
	}

	// Launch credentials are acquired per prerequisite phase and only kept for
	// redaction; outcome interpretation acquires its own operation-scoped
	// credentials later.
	var repository Repository
	if operationErr == nil {
		repository, err = application.Prerequisites(workCtx, func(secret string) {
			if secret != "" {
				*secrets = append(*secrets, secret)
			}
		})
		if errors.Is(err, ErrPrerequisiteConflict) {
			return worker.finalizePrerequisiteConflict(leaseCtx, turn)
		}
		operationErr = err
	}

	var runtime ExecutionRuntime
	if operationErr == nil {
		launchProviderCredential := append(json.RawMessage(nil), worker.providerCredential...)
		launchCtx, launchOperation := telemetry.StartOperation(workCtx, telemetry.RuntimeProcessLaunch)
		runtime, err = worker.launcher.LaunchExecution(launchCtx, LaunchRequest{
			Turn: turn, Application: application, LeaseDuration: worker.leaseDuration, Repository: repository,
			ProviderCredentialJSON: launchProviderCredential, PublishMCPRenewal: heartbeat.publishMCPRenewal,
		})
		zeroBytes(launchProviderCredential)
		if err != nil {
			operationErr = fmt.Errorf("launch Agent Turn Runtime Process: %w", err)
		} else if nilDependency(runtime) || nilDependency(runtime.AgentConnection()) {
			operationErr = errors.New("launch Agent Turn Runtime Process: launcher returned an invalid runtime")
		}
		if operationErr == nil && workCtx.Err() != nil {
			operationErr = fmt.Errorf("launch Agent Turn Runtime Process: %w", workCtx.Err())
		}
		launchOperation.Finish(&operationErr)
	}

	var promptSession session.Record
	if operationErr == nil {
		promptSession, err = application.CurrentSession(workCtx)
		if err != nil {
			operationErr = fmt.Errorf("refresh fenced Agent Turn execution context: %w", err)
		}
	}
	// The application prompt hook binds its renderer to the context read with
	// the Session after runtime readiness. Mutation admission opens before the prompt is
	// rendered, preserving the existing ordering; a failed refresh never opens it.
	var renderer PromptRenderer
	if operationErr == nil {
		renderer, err = application.Refresh(workCtx, PromptRefresh{DefaultRevision: repository.DefaultRevision})
		if err != nil {
			operationErr = fmt.Errorf("refresh Agent Turn prompt: %w", err)
		} else if nilDependency(renderer) {
			operationErr = errors.New("refresh Agent Turn prompt: preparer returned no renderer")
		}
	}
	if operationErr == nil {
		if err := turn.OpenMutationAdmission(workCtx); err != nil {
			operationErr = fmt.Errorf("open Agent Turn mutation admission: %w", err)
		}
	}

	var promptResponse *agent.Outcome
	var promptClassification PromptErrorClassification
	var promptProviderDiagnostic *agent.ProviderDiagnostic
	if operationErr == nil {
		content, envelopeErr := renderer.Render()
		if envelopeErr != nil {
			operationErr = fmt.Errorf("build Agent Turn event envelope: %w", envelopeErr)
		} else {
			promptCtx := workCtx
			stepBudget := runtime.PreparedStepBudget()
			if stepBudget != nil {
				telemetry.AddAttributes(promptCtx, attribute.String("configured_step_budget", stepBudget.String()))
			}
			usage.record = description.RecordUsage
			observer := telemetry.NewAgentTurnObserver(description.Role, stepBudget, usage)
			promptStarted := time.Now()
			outcome, promptErr := runtime.AgentConnection().Prompt(promptCtx, promptSession, content, observer)
			usage.close()
			telemetry.RecordPromptDuration(context.WithoutCancel(promptCtx), time.Since(promptStarted), promptErr == nil && (outcome.Status == agent.Completed || outcome.Status == agent.Failed || outcome.Status == agent.Aborted))
			termination := "unknown"
			switch outcome.Status {
			case agent.Completed:
				termination = "completed"
			case agent.Failed:
				termination = "failed"
			case agent.Aborted:
				termination = "cancelled"
			}
			if promptErr != nil {
				termination = "transport"
				if errors.Is(promptErr, context.Canceled) || errors.Is(promptErr, context.DeadlineExceeded) {
					termination = "cancelled"
				}
			}
			observer.Finish(context.WithoutCancel(promptCtx), outcome.StepBudget, termination)
			if usingSubscription && outcome.Admitted && outcome.Status == agent.Failed && outcome.FailureGeneration != "" && (outcome.FailureClass == providerauth.QuotaFailure || outcome.FailureClass == providerauth.AuthFailure) {
				if reportErr := worker.subscription.Report(outcome.FailureGeneration, outcome.FailureClass); reportErr != nil {
					operationErr = errors.Join(operationErr, reportErr)
				}
			}
			if b := outcome.StepBudget; b != nil {
				key := turn.Authority().Key
				slog.InfoContext(promptCtx, "Agent Turn model iteration usage", "workflow_id", turn.Correlation().WorkflowID, "agent_turn_id", key.AgentTurnID, "agent_session_id", key.AgentSessionID, "execution_epoch", key.ExecutionEpoch, "limit", b.Limit.String(), "used", b.Used, "responses", b.Responses, "summary_only", b.Summary, "budget_stopped", b.Stopped, "observation_complete", b.Complete, "termination_status", outcome.Status, "failure_class", outcome.FailureClass)
			}
			promptProviderDiagnostic = outcome.FailureDiagnostic
			response, promptErr := normalizedPromptEvidence(outcome, promptErr)
			if promptErr == nil && response.Status == agent.Aborted && promptCtx.Err() == context.DeadlineExceeded {
				promptErr = context.DeadlineExceeded
			}
			if promptErr != nil {
				// Classify the agent ending before an independent backend observation
				// can add a deadline or transport error to the diagnostic chain.
				promptClassification = ClassifyPromptError(promptErr)
				operationErr = errors.Join(operationErr, fmt.Errorf("prompt Agent Turn: %w", promptErr))
				if observer, ok := runtime.(interface {
					ObserveOOM(context.Context) (bool, error)
				}); ok {
					observeCtx, cancelObserve := context.WithTimeout(context.WithoutCancel(workCtx), worker.cleanupTimeout)
					oom, observeErr := observer.ObserveOOM(observeCtx)
					cancelObserve()
					if observeErr != nil {
						operationErr = errors.Join(operationErr, observeErr)
					} else if oom {
						operationErr = errors.Join(operationErr, ErrRuntimeOOMKilled)
						if promptClassification == PromptErrorFailure || promptClassification == PromptErrorDeadline {
							promptClassification = PromptErrorFailure
						}
					}
				}
			} else {
				promptResponse = &response
			}
		}
	}
	if promptClassification == "" && SubscriptionPromptFailure(ClassifyPromptError(operationErr)) {
		promptClassification = ClassifyPromptError(operationErr)
	}
	// A cancelled Turn stops admitting work but keeps the effects it already
	// admitted: its in-flight mutations finish before its cancelled result is
	// published. This covers a coordinator's cancellation request and the
	// worker's own shutdown. A deadline, lease loss, or failure cancels them
	// into durable recovery.
	cause := context.Cause(workCtx)
	cancelled := errors.Is(cause, ErrCancellationRequested) || errors.Is(cause, context.Canceled)
	return worker.finalize(leaseCtx, turn, *secrets, runtime, promptResponse, promptClassification, promptProviderDiagnostic, operationErr, cancelled)
}

// tellEnd tells the Agent Event sink that the execution of turn ended, after which
// nothing of it runs here.
func (worker *ExecutionWorker) tellEnd(ctx context.Context, turn Turn) {
	if nilDependency(worker.agentEventSink) {
		return
	}
	key := turn.Authority().Key
	_ = worker.agentEventSink.Emit(context.WithoutCancel(ctx), agentevent.AgentEvent{
		WorkflowID: turn.Correlation().WorkflowID, AssignmentID: key.AssignmentID, AgentSessionID: key.AgentSessionID,
		TurnID: key.AgentTurnID, ExecutionEpoch: uint64(key.ExecutionEpoch), Kind: agentevent.TurnEnded,
	})
}

// cancellationRequested reports whether a coordinator's cancellation request
// ended the work.
func cancellationRequested(workCtx context.Context) bool {
	return errors.Is(context.Cause(workCtx), ErrCancellationRequested)
}

func (worker *ExecutionWorker) finalizePrerequisiteConflict(ctx context.Context, turn Turn) (bool, error) {
	telemetry.SetOutcome(ctx, telemetry.DomainOutcome, "")
	if err := worker.retryFinalization(ctx, turn.CloseMutationAdmission); err != nil {
		return false, fmt.Errorf("close conflicting publication turn: %w", err)
	}
	return worker.publish(ctx, turn, TechnicalResult{PrerequisiteConflict: true}, nil)
}

// publish hands the stopped, drained execution's technical result to the
// result consumer. The worker never interprets it: application policy belongs
// to the consumer under the result-ready job's own authority.
func (worker *ExecutionWorker) publish(leaseCtx context.Context, turn Turn, technical TechnicalResult, executionErr error) (bool, error) {
	publish := func(ctx context.Context) error { return turn.PublishResult(ctx, technical) }
	publishErr := worker.retryBoundedFinalization(leaseCtx, publish)
	if context.Cause(leaseCtx) != nil && publishErr != nil && !errors.Is(publishErr, execution.ErrAuthorityLost) {
		// Publishing ends the lease as it commits, so a heartbeat beside it can end leaseCtx before the answer arrives.
		// Ask once more: the store returns a result that it saved, and its own fence refuses one without a lease.
		if repeatedErr := worker.withFinalizationTimeout(context.WithoutCancel(leaseCtx), publish); repeatedErr != nil {
			publishErr = errors.Join(publishErr, repeatedErr)
		} else {
			publishErr = nil
		}
	}
	if publishErr == nil {
		return true, executionErr
	}
	if lostLease(leaseCtx, publishErr) {
		// A publication whose acknowledgment was lost still transferred
		// ownership; otherwise expired-execution recovery owns the Turn.
		return true, errors.Join(executionErr, fmt.Errorf("publish Agent Turn result: %w", publishErr))
	}
	recoveryErr := worker.beginRecovery(leaseCtx, turn)
	released := recoveryErr == nil || errors.Is(recoveryErr, execution.ErrAuthorityLost)
	return released, errors.Join(
		executionErr,
		fmt.Errorf("publish Agent Turn result: %w", publishErr),
		wrapExecutionError("begin Agent Turn recovery", recoveryErr),
	)
}

func (worker *ExecutionWorker) finalize(leaseCtx context.Context, turn Turn, diagnosticSecrets []string, runtime ExecutionRuntime, promptResponse *agent.Outcome, promptClassification PromptErrorClassification, promptProviderDiagnostic *agent.ProviderDiagnostic, operationErr error, cancelled bool) (bool, error) {
	if lostLease(leaseCtx, operationErr) {
		return false, errors.Join(operationErr, worker.cleanupWithoutFence(leaseCtx, runtime))
	}

	var closeErr error
	if promptResponse != nil || promptClassification != "" {
		stopReason := ""
		if promptResponse != nil {
			stopReason = string(promptResponse.Status)
			if promptResponse.LimitReached {
				stopReason = "limit_reached"
			}
		}
		closeErr = worker.retryBoundedFinalization(leaseCtx, func(ctx context.Context) error {
			return turn.CloseMutationAdmissionWithPromptEvidence(ctx, stopReason, promptClassification)
		})
	} else {
		closeErr = worker.retryFinalization(leaseCtx, turn.CloseMutationAdmission)
	}
	if closeErr != nil {
		return false, errors.Join(operationErr, closeErr, worker.cleanupWithoutFence(leaseCtx, runtime))
	}
	drainRecoveryRequired, drainErr := worker.drainRuntime(leaseCtx, runtime, cancelled)
	if drainErr != nil {
		return false, errors.Join(operationErr, wrapExecutionError("close and drain Agent Turn MCP authority", drainErr), worker.cleanupWithoutFence(leaseCtx, runtime))
	}

	unsettled, listErr := worker.waitForRecoverableMutations(leaseCtx, turn, drainRecoveryRequired)
	if listErr != nil {
		return false, errors.Join(operationErr, fmt.Errorf("inspect unsettled Agent Turn mutations: %w", listErr), worker.cleanupWithoutFence(leaseCtx, runtime))
	}

	cleanupErr := worker.cleanupWithRetry(leaseCtx, runtime)
	if !nilDependency(runtime) && operationErr != nil && runtime.ConfirmedOOM() && !errors.Is(operationErr, ErrRuntimeOOMKilled) {
		operationErr = errors.Join(operationErr, ErrRuntimeOOMKilled)
	}
	combinedErr := errors.Join(operationErr, wrapExecutionError("cleanup Agent Turn runtime", cleanupErr))
	if lostLease(leaseCtx, cleanupErr) {
		return false, combinedErr
	}
	if cleanupErr != nil || drainRecoveryRequired || len(unsettled) != 0 {
		telemetry.SetOutcome(leaseCtx, telemetry.Failure, "recovery_required")
		recoveryErr := worker.beginRecovery(leaseCtx, turn)
		if recoveryErr != nil {
			return false, errors.Join(combinedErr, fmt.Errorf("begin Agent Turn recovery: %w", recoveryErr))
		}
		return true, combinedErr
	}
	if lostLease(leaseCtx, nil) {
		return false, combinedErr
	}

	// Cleanup confirms stop, seals terminal evidence, and removes execution
	// resources. Never resolve evidence before that barrier has succeeded.
	// A missing capture is relevant only to outcomes needing Developer evidence.
	technical := TechnicalResult{PromptProviderDiagnostic: promptProviderDiagnostic}
	captureErr := worker.withFinalizationTimeout(leaseCtx, func(ctx context.Context) error {
		capture, err := worker.workspace.TerminalCapture(ctx, turn.Authority().Key)
		if err == nil {
			technical.Capture = capture
		}
		return err
	})
	if lostLease(leaseCtx, captureErr) {
		return false, errors.Join(combinedErr, execution.ErrAuthorityLost)
	}
	if promptResponse != nil {
		response := *promptResponse
		// The budget summary is untrusted Agent text; launch credentials never
		// reach the durable checkpoint.
		response.BudgetSummary = redactSecrets(response.BudgetSummary, diagnosticSecrets)
		technical.PromptResponse = &response
	} else {
		classification := promptClassification
		if classification == "" {
			classification = PromptErrorFailure
			if operationErr != nil {
				classification = ClassifyPromptError(operationErr)
			}
		}
		technical.PromptError = classification
		if errors.Is(operationErr, ErrRuntimeOOMKilled) {
			technical.PromptDiagnostic = RuntimeOOMDiagnostic
		} else {
			technical.PromptDiagnostic = sanitizeLaunchError(combinedErr, diagnosticSecrets).Error()
		}
	}
	return worker.publish(leaseCtx, turn, technical, combinedErr)
}

type executionHeartbeat struct {
	workCtx    context.Context
	leaseCtx   context.Context
	stopSignal context.CancelFunc
	done       <-chan error
	initialErr error
	renewal    *heartbeatRenewal
}

type heartbeatRenewal struct {
	mutex sync.RWMutex
	renew MCPRenewal
}

func (worker *ExecutionWorker) startHeartbeat(parent context.Context, turn Turn) executionHeartbeat {
	workCtx, cancelWork := context.WithCancelCause(parent)
	leaseCtx, cancelLease := context.WithCancelCause(telemetry.CopyContext(context.Background(), parent))
	heartbeatCtx, stopSignal := context.WithCancel(context.Background())
	done := make(chan error, 1)
	initial := make(chan error, 1)
	renewal := &heartbeatRenewal{}
	go func() {
		cancelled := false
		refresh := func() error {
			expiresAt, err := turn.Refresh(heartbeatCtx, worker.leaseDuration)
			if errors.Is(err, ErrCancellationRequested) && !errors.Is(err, execution.ErrAuthorityLost) {
				// The coordinator requested cancellation: the lease was still
				// extended. End the work once, but keep the lease and its
				// finalization authority so admitted mutations drain and the
				// cancelled result is published.
				if !cancelled {
					cancelled = true
					cancelWork(err)
				}
				err = nil
			}
			if err != nil {
				return err
			}
			renewal.mutex.RLock()
			renew := renewal.renew
			renewal.mutex.RUnlock()
			if renew != nil && !renew(expiresAt) {
				return errors.New("renew MCP authority after Agent Turn heartbeat")
			}
			return nil
		}
		err := refresh()
		initial <- err
		if err == nil {
			ticker := time.NewTicker(worker.heartbeatInterval)
			defer ticker.Stop()
			for {
				select {
				case <-heartbeatCtx.Done():
					err = nil
					goto finished
				case <-ticker.C:
					err = refresh()
					if err != nil {
						goto finished
					}
				}
			}
		}
	finished:
		if err != nil {
			// Revoke finalization authority before waking a cancelled prompt;
			// work cancellation can still be propagating through child contexts
			// when the prompt returns and attempts to finalize its Agent Turn.
			cancelLease(err)
			cancelWork(err)
		}
		done <- err
	}()
	initialErr := <-initial
	if initialErr != nil {
		cancelLease(initialErr)
		cancelWork(initialErr)
	}
	return executionHeartbeat{workCtx: workCtx, leaseCtx: leaseCtx, stopSignal: stopSignal, done: done, initialErr: initialErr, renewal: renewal}
}

func (heartbeat *executionHeartbeat) publishMCPRenewal(renew MCPRenewal) {
	heartbeat.renewal.mutex.Lock()
	heartbeat.renewal.renew = renew
	heartbeat.renewal.mutex.Unlock()
}

func (heartbeat executionHeartbeat) stop() error {
	heartbeat.stopSignal()
	return <-heartbeat.done
}

func (worker *ExecutionWorker) cleanupWithoutFence(parent context.Context, runtime ExecutionRuntime) (err error) {
	if nilDependency(runtime) {
		return nil
	}
	ctx, operation := telemetry.StartOperation(telemetry.CopyContext(context.Background(), parent), telemetry.RuntimeProcessCleanup)
	defer finishOperation(ctx, operation, &err)
	ctx, cancel := context.WithTimeout(ctx, worker.cleanupTimeout)
	defer cancel()
	return runtime.Cleanup(ctx)
}

func (worker *ExecutionWorker) cleanupWithRetry(leaseCtx context.Context, runtime ExecutionRuntime) (err error) {
	if nilDependency(runtime) {
		return nil
	}
	leaseCtx, operation := telemetry.StartOperation(leaseCtx, telemetry.RuntimeProcessCleanup)
	defer finishOperation(leaseCtx, operation, &err)
	var cleanupErr error
	for attempt := 0; attempt < 2; attempt++ {
		telemetry.AddAttributes(leaseCtx, attribute.Int("retry_count", attempt))
		cleanupErr = worker.withFinalizationTimeout(leaseCtx, runtime.Cleanup)
		if cleanupErr == nil || lostLease(leaseCtx, cleanupErr) {
			return cleanupErr
		}
		if attempt == 0 {
			if err := worker.waitForFinalizationRetry(leaseCtx); err != nil {
				return errors.Join(cleanupErr, err)
			}
		}
	}
	return cleanupErr
}

func (worker *ExecutionWorker) drainRuntime(leaseCtx context.Context, runtime ExecutionRuntime, keepAdmitted bool) (bool, error) {
	if nilDependency(runtime) {
		return false, nil
	}
	closeMCP := runtime.CloseMCP
	if keepAdmitted {
		closeMCP = runtime.DrainMCP
	}
	for {
		err := worker.withFinalizationTimeout(leaseCtx, closeMCP)
		switch {
		case err == nil:
			return false, nil
		case lostLease(leaseCtx, err):
			return false, err
		case errors.Is(err, mcp.ErrMutationDrainUnresolved):
			return true, nil
		case !errors.Is(err, context.DeadlineExceeded):
			return false, err
		}
		if err := worker.waitForFinalizationRetry(leaseCtx); err != nil {
			return false, err
		}
	}
}

func (worker *ExecutionWorker) retryFinalization(leaseCtx context.Context, operation func(context.Context) error) error {
	for {
		err := worker.withFinalizationTimeout(leaseCtx, operation)
		if err == nil || lostLease(leaseCtx, err) {
			return err
		}
		if err := worker.waitForFinalizationRetry(leaseCtx); err != nil {
			return err
		}
	}
}

func (worker *ExecutionWorker) beginRecovery(leaseCtx context.Context, turn Turn) error {
	return worker.retryFinalization(leaseCtx, turn.BeginRecovery)
}

func (worker *ExecutionWorker) retryBoundedFinalization(leaseCtx context.Context, operation func(context.Context) error) error {
	var operationErr error
	for attempt := 0; attempt < finalizationAttemptLimit; attempt++ {
		operationErr = worker.withFinalizationTimeout(leaseCtx, operation)
		if operationErr == nil || lostLease(leaseCtx, operationErr) || errors.Is(operationErr, ErrMutationsUnsettled) {
			return operationErr
		}
		if attempt+1 < finalizationAttemptLimit {
			if err := worker.waitForFinalizationRetry(leaseCtx); err != nil {
				return errors.Join(operationErr, err)
			}
		}
	}
	return operationErr
}

func (worker *ExecutionWorker) waitForRecoverableMutations(leaseCtx context.Context, turn Turn, repairResidual bool) ([]UnsettledMutation, error) {
	for {
		var unsettled []UnsettledMutation
		err := worker.withFinalizationTimeout(leaseCtx, func(ctx context.Context) error {
			var err error
			unsettled, err = turn.ListUnsettledMutations(ctx)
			return err
		})
		if err != nil {
			if lostLease(leaseCtx, err) {
				return nil, err
			}
		} else if len(unsettled) == 0 {
			return nil, nil
		} else if repairResidual {
			recoverable, repairErr := worker.repairResidualMutations(leaseCtx, turn, unsettled)
			if repairErr == nil {
				return recoverable, nil
			}
			if lostLease(leaseCtx, repairErr) {
				return nil, repairErr
			}
		} else if recoverableMutations(unsettled) {
			return unsettled, nil
		}
		if err := worker.waitForFinalizationRetry(leaseCtx); err != nil {
			return nil, err
		}
	}
}

func (worker *ExecutionWorker) repairResidualMutations(leaseCtx context.Context, turn Turn, mutations []UnsettledMutation) ([]UnsettledMutation, error) {
	var recoverable []UnsettledMutation
	var repairErr error
	for _, mutation := range mutations {
		switch mutation.State {
		case mcp.MutationReserved:
			err := worker.withFinalizationTimeout(leaseCtx, func(ctx context.Context) error {
				return turn.FailMutation(ctx, mutation.ID, errors.New("backend mutation was not started"))
			})
			repairErr = errors.Join(repairErr, err)
		case mcp.MutationInFlight:
			err := worker.withFinalizationTimeout(leaseCtx, func(ctx context.Context) error {
				return turn.MarkMutationUnknown(ctx, mutation.ID, errors.New("backend mutation outcome was not durably finalized"))
			})
			if err == nil {
				mutation.State = mcp.MutationUnknown
				recoverable = append(recoverable, mutation)
			}
			repairErr = errors.Join(repairErr, err)
		case mcp.MutationUnknown, mcp.MutationReconciling:
			recoverable = append(recoverable, mutation)
		default:
			repairErr = errors.Join(repairErr, fmt.Errorf("unexpected unsettled mutation state %q", mutation.State))
		}
	}
	return recoverable, repairErr
}

func (worker *ExecutionWorker) waitForFinalizationRetry(leaseCtx context.Context) error {
	pause := worker.cleanupTimeout / 10
	if pause < time.Millisecond {
		pause = time.Millisecond
	}
	if pause > 100*time.Millisecond {
		pause = 100 * time.Millisecond
	}
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-leaseCtx.Done():
		return context.Cause(leaseCtx)
	case <-timer.C:
		return nil
	}
}

func (worker *ExecutionWorker) withFinalizationTimeout(leaseCtx context.Context, operation func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(leaseCtx, worker.cleanupTimeout)
	defer cancel()
	return operation(ctx)
}

// Run processes execution actions until its context ends.
func (worker *ExecutionWorker) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan error, worker.concurrencyLimit)
	var onErrorMutex sync.Mutex
	for range worker.concurrencyLimit {
		go func() {
			results <- worker.runLoop(runCtx, &onErrorMutex)
		}()
	}

	var result error
	for range worker.concurrencyLimit {
		err := <-results
		if result == nil && err != nil {
			result = err
			cancel()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return result
}

func (worker *ExecutionWorker) runLoop(ctx context.Context, onErrorMutex *sync.Mutex) error {
	for {
		processed, err := worker.ProcessNext(ctx)
		if err != nil {
			if worker.onError != nil {
				onErrorMutex.Lock()
				worker.onError(err)
				onErrorMutex.Unlock()
			}
			if ctx.Err() != nil {
				return ctx.Err()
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

func copyProviderCredential(raw json.RawMessage) (json.RawMessage, error) {
	copy := append(json.RawMessage(nil), raw...)
	var object map[string]json.RawMessage
	if json.Unmarshal(copy, &object) != nil || len(object) == 0 {
		zeroBytes(copy)
		for key, value := range object {
			zeroBytes(value)
			delete(object, key)
		}
		return nil, fmt.Errorf("%w: provider credential must be a nonempty JSON object", ErrInvalidExecutionWorker)
	}
	for key, value := range object {
		zeroBytes(value)
		delete(object, key)
	}
	return copy, nil
}

func validExecutionDuration(value time.Duration) bool {
	return value >= time.Microsecond && value <= maximumWorkerDuration
}

func recoverableMutations(mutations []UnsettledMutation) bool {
	for _, mutation := range mutations {
		if mutation.State != mcp.MutationUnknown && mutation.State != mcp.MutationReconciling {
			return false
		}
	}
	return len(mutations) != 0
}

func lostLease(ctx context.Context, err error) bool {
	return context.Cause(ctx) != nil || errors.Is(err, execution.ErrAuthorityLost)
}

func wrapExecutionError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}
