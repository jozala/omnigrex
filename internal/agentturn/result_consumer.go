package agentturn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

var ErrInvalidResultConsumer = errors.New("invalid Agent Turn result consumer")

// ExecutionOutcomeReconciler derives a settlement observation from durable and fresh evidence.
type ExecutionOutcomeReconciler interface {
	Reconcile(context.Context, OutcomeReconciliation) (store.AgentTurnSettlementObservation, error)
}

var _ ExecutionOutcomeReconciler = (*OutcomeReconciler)(nil)

// ResultConsumerStore is the legacy result consumer's durable boundary. The
// legacy route is delivered through the same neutral result delivery as every
// route: a claimed delivery is heartbeated and released through it. Every
// legacy write is fenced by the delivery's exact result-ready job lease, and
// its settlement, terminal corroboration hand-off, or recovery policy commits
// together with the delivery's consumption receipt.
type ResultConsumerStore interface {
	ResultDeliveries() turnexecution.ResultDeliveries
	AgentTurnResultDeliveryLease(turnexecution.ResultDelivery) (store.JobLease, error)
	AgentTurnResultDeliveryRelease(turnexecution.ResultDelivery) (store.AgentTurnResultDeliveryAcknowledgement, error)
	GetAgentTurnResultContext(context.Context, store.JobLease) (store.AgentTurnResultContext, error)
	ConsumeAgentTurnResult(context.Context, store.JobLease, store.AgentTurnSettlementObservation) (store.AgentTurnSettlement, error)
	ConsumeRecoveredAgentTurnResult(context.Context, store.JobLease) (store.AgentTurnRecovery, error)
	HandAgentTurnResultToCorroboration(context.Context, store.JobLease, string, string) (store.TerminalCorroboration, error)
}

var _ ResultConsumerStore = (*store.Store)(nil)

// ResultConsumerDependencies are the consumer's durable and business-evidence services.
type ResultConsumerDependencies struct {
	Store    ResultConsumerStore
	Outcomes ExecutionOutcomeReconciler
}

// ResultConsumerConfig controls delivery leases and retry pacing.
type ResultConsumerConfig struct {
	ClaimOwner        string
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
	IdlePollInterval  time.Duration
	RetryDelay        time.Duration
	OnError           func(error)
}

// ResultConsumer is the legacy route's result consumer. It interprets a
// published technical result through the legacy Workflow settlement policy
// under the result-ready job's own authority. It never prompts an Agent and
// never needs the execution worker or its process. A result published by
// fenced recovery is interpreted from durable recovery evidence only.
type ResultConsumer struct {
	store    ResultConsumerStore
	outcomes ExecutionOutcomeReconciler
	config   ResultConsumerConfig
}

// NewResultConsumer validates the consumer's dependencies and timing.
func NewResultConsumer(dependencies ResultConsumerDependencies, config ResultConsumerConfig) (*ResultConsumer, error) {
	if nilDependency(dependencies.Store) || nilDependency(dependencies.Outcomes) {
		return nil, fmt.Errorf("%w: dependency is nil", ErrInvalidResultConsumer)
	}
	if strings.TrimSpace(config.ClaimOwner) == "" || strings.TrimSpace(config.ClaimOwner) != config.ClaimOwner {
		return nil, fmt.Errorf("%w: claim owner", ErrInvalidResultConsumer)
	}
	if !validExecutionDuration(config.LeaseDuration) || !validExecutionDuration(config.HeartbeatInterval) ||
		config.HeartbeatInterval >= config.LeaseDuration || !validExecutionDuration(config.IdlePollInterval) ||
		!validExecutionDuration(config.RetryDelay) {
		return nil, fmt.Errorf("%w: timing", ErrInvalidResultConsumer)
	}
	return &ResultConsumer{store: dependencies.Store, outcomes: dependencies.Outcomes, config: config}, nil
}

// Run consumes published results until its context ends.
func (consumer *ResultConsumer) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		processed, err := consumer.ProcessNext(ctx)
		if err != nil && consumer.config.OnError != nil {
			consumer.config.OnError(err)
		}
		if processed && err == nil {
			continue
		}
		timer := time.NewTimer(consumer.config.IdlePollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

// ProcessNext claims at most one result-ready job and consumes it, hands it
// to terminal corroboration, or releases it for a later delivery attempt.
func (consumer *ResultConsumer) ProcessNext(ctx context.Context) (processed bool, err error) {
	delivery, claimed, err := consumer.store.ResultDeliveries().ClaimResult(ctx,
		turnexecution.ResultRoute(store.LegacyAgentTurnResultRoute), consumer.config.ClaimOwner, consumer.config.LeaseDuration)
	if err != nil {
		return false, fmt.Errorf("claim Agent Turn result delivery: %w", err)
	}
	if !claimed {
		return false, nil
	}
	lease, err := consumer.store.AgentTurnResultDeliveryLease(delivery)
	if err != nil {
		return true, fmt.Errorf("claim Agent Turn result delivery: %w", err)
	}
	ctx, operation := telemetry.StartOperation(ctx, telemetry.AgentTurnReconcileOutcome, jobAttributes(lease)...)
	defer finishOperation(ctx, operation, &err)

	workCtx, cancelWork := context.WithCancelCause(ctx)
	var heartbeatErr error
	var heartbeatMutex sync.Mutex
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(consumer.config.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-workCtx.Done():
				return
			case <-ticker.C:
				if err := delivery.Heartbeat(workCtx, consumer.config.LeaseDuration); err != nil {
					heartbeatMutex.Lock()
					heartbeatErr = err
					heartbeatMutex.Unlock()
					cancelWork(store.ErrJobLeaseLost)
					return
				}
			}
		}
	}()
	deliveryErr := consumer.deliver(workCtx, lease, delivery.Result())
	cancelWork(nil)
	<-heartbeatDone
	if deliveryErr == nil {
		return true, nil
	}
	heartbeatMutex.Lock()
	lost := heartbeatErr
	heartbeatMutex.Unlock()
	if lost != nil || errors.Is(deliveryErr, store.ErrJobLeaseLost) || ctx.Err() != nil {
		// Another delivery attempt owns the result now; it is never
		// released or acknowledged by this one.
		return true, errors.Join(deliveryErr, wrapExecutionError("heartbeat Agent Turn result delivery", lost))
	}
	if releaseErr := delivery.Release(ctx, deliveryErr, consumer.config.RetryDelay); releaseErr != nil {
		return true, errors.Join(deliveryErr, fmt.Errorf("release Agent Turn result delivery: %w", releaseErr))
	}
	acknowledgement, ackErr := consumer.store.AgentTurnResultDeliveryRelease(delivery)
	if ackErr != nil {
		return true, errors.Join(deliveryErr, fmt.Errorf("release Agent Turn result delivery: %w", ackErr))
	}
	if acknowledgement.Waiting {
		// Issue closure owns the pending result; this is a durable wait.
		return true, nil
	}
	return true, deliveryErr
}

// resultCorroborationHandoff is the eligible terminal intent whose fresh
// evidence was unavailable.
type resultCorroborationHandoff struct {
	sourceInvocationID string
	code               string
}

func (consumer *ResultConsumer) deliver(ctx context.Context, lease store.JobLease, published turnexecution.PublishedResult) error {
	if published.AgentTurnID != lease.AgentTurnID || published.ExecutionEpoch != lease.ExecutionEpoch {
		return fmt.Errorf("read published Agent Turn result: %w", store.ErrJobLeaseLost)
	}
	if published.Technical.Recovery != nil {
		if _, err := consumer.store.ConsumeRecoveredAgentTurnResult(ctx, lease); err != nil {
			return fmt.Errorf("consume recovered Agent Turn result: %w", err)
		}
		return nil
	}
	result, err := consumer.store.GetAgentTurnResultContext(ctx, lease)
	if err != nil {
		return fmt.Errorf("read published Agent Turn result: %w", err)
	}
	telemetry.AddAttributes(ctx, executionAttributes(result.Execution)...)
	observation, handoff, err := consumer.interpret(ctx, lease, result)
	if err != nil {
		return err
	}
	if handoff != nil {
		_, err := consumer.store.HandAgentTurnResultToCorroboration(ctx, lease, handoff.sourceInvocationID, handoff.code)
		if err == nil {
			return nil
		}
		if !errors.Is(err, store.ErrTerminalCorroborationConflict) {
			return fmt.Errorf("hand Agent Turn result to terminal corroboration: %w", err)
		}
		// The recorded evidence does not qualify for corroboration; the
		// infrastructure-failed interpretation applies instead.
	}
	if _, err := consumer.store.ConsumeAgentTurnResult(ctx, lease, observation); err != nil {
		return fmt.Errorf("consume Agent Turn result: %w", err)
	}
	observeSettlement(ctx, observation)
	var budgetEvidence agent.OutcomeEvidence
	if json.Unmarshal(observation.Completion.Outcome, &budgetEvidence) == nil && budgetEvidence.StepBudgetExhausted {
		telemetry.RecordBudgetHandoff(ctx, string(result.Execution.Participant.Role))
	}
	return nil
}

// interpret derives the legacy settlement observation from the checkpoint's
// technical facts and fresh business evidence read outside any transaction.
func (consumer *ResultConsumer) interpret(ctx context.Context, lease store.JobLease, result store.AgentTurnResultContext) (store.AgentTurnSettlementObservation, *resultCorroborationHandoff, error) {
	technical := result.Result.Technical
	if technical.PublicationConflict {
		return store.AgentTurnSettlementObservation{
			ObservedAt: time.Now().UTC(), Outcome: workflow.TurnOutcomeBlocked,
			Diagnostic: "publication_conflict: an existing branch or Pull Request does not match this Participant's recorded publication",
			Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded},
		}, nil, nil
	}
	execution := result.Execution
	var failure *TerminalCorroborationFailure
	request := OutcomeReconciliation{
		Lease: store.AgentTurnLease{
			AgentTurn: execution.Turn,
			JobLease:  store.JobLease{Job: store.Job{WorkflowID: execution.WorkflowID}},
		},
		Delivery: lease, Execution: execution,
		PromptResponse: technical.PromptResponse, PromptError: turnexecution.PromptErrorClassification(technical.PromptError),
		PromptDiagnostic: technical.PromptDiagnostic, PromptProviderDiagnostic: technical.PromptProviderDiagnostic,
		Capture: technical.Capture,
		OnCorroborationFailure: func(reported TerminalCorroborationFailure) {
			failure = &reported
		},
	}
	observation, err := consumer.outcomes.Reconcile(ctx, request)
	if err != nil {
		return store.AgentTurnSettlementObservation{}, nil, fmt.Errorf("reconcile Agent Turn outcome: %w", err)
	}
	if failure != nil && observation.Outcome == workflow.TurnOutcomeInfrastructureFailed &&
		(failure.Retryable || failure.Prerequisite) {
		return observation, &resultCorroborationHandoff{sourceInvocationID: failure.SourceInvocationID, code: failure.Code}, nil
	}
	return observation, nil, nil
}

func validExecutionDuration(value time.Duration) bool {
	return value >= time.Microsecond && value <= maximumWorkerDuration
}

func wrapExecutionError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}
