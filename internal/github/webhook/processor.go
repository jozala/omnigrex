package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

const maximumRetryDelay = 365 * 24 * time.Hour

// ProcessorConfig controls claim ownership, lease duration, retry backoff,
// and idle polling.
type ProcessorConfig struct {
	// Coordinator receives normalized events.
	Coordinator      Coordinator
	Collaboration    CollaborationHandler
	ClaimOwner       string
	LeaseDuration    time.Duration
	IdlePollInterval time.Duration
	// RetryDelay is the first backoff of a retryable delivery failure; it
	// doubles with each attempt, bounded by a GitHub rate-limit reset.
	RetryDelay time.Duration
	OnError    func(error)
}

// Processor claims and normalizes durable GitHub webhook deliveries.
type Processor struct {
	coordinator      Coordinator
	collaboration    CollaborationHandler
	inbox            Inbox
	claimOwner       string
	leaseDuration    time.Duration
	idlePollInterval time.Duration
	retryDelay       time.Duration
	onError          func(error)
}

// NewProcessor processes durable deliveries through the coordinator and the
// collaboration handler.
func NewProcessor(inbox Inbox, config ProcessorConfig) (*Processor, error) {
	if inbox == nil {
		return nil, errors.New("webhook processor store is nil")
	}
	if config.Coordinator == nil {
		return nil, errors.New("webhook processor coordinator is nil")
	}
	if strings.TrimSpace(config.ClaimOwner) == "" {
		return nil, errors.New("webhook processor claim owner is empty")
	}
	if config.LeaseDuration < 5*time.Second {
		return nil, errors.New("webhook processor lease duration must be at least five seconds")
	}
	if config.IdlePollInterval <= 0 {
		return nil, errors.New("webhook processor idle poll interval must be positive")
	}
	if config.RetryDelay <= 0 || config.RetryDelay > maximumRetryDelay {
		return nil, errors.New("webhook processor retry delay is out of range")
	}
	return &Processor{
		inbox:            inbox,
		coordinator:      config.Coordinator,
		collaboration:    config.Collaboration,
		claimOwner:       config.ClaimOwner,
		leaseDuration:    config.LeaseDuration,
		idlePollInterval: config.IdlePollInterval,
		retryDelay:       config.RetryDelay,
		onError:          config.OnError,
	}, nil
}

// ProcessNext durably applies at most one historical event or claimed delivery.
// The returned boolean reports whether work was processed.
func (processor *Processor) ProcessNext(ctx context.Context) (processed bool, err error) {
	if applied, err := processor.coordinator.ApplyPending(ctx); err != nil {
		return false, fmt.Errorf("apply pending normalized event: %w", err)
	} else if applied {
		return true, nil
	}

	claim, err := processor.inbox.ClaimDelivery(ctx, processor.claimOwner, processor.leaseDuration)
	if err != nil {
		return false, fmt.Errorf("claim webhook delivery: %w", err)
	}
	if claim == nil {
		return false, nil
	}
	ctx, operation := telemetry.StartOperation(ctx, telemetry.WebhookProcess, attribute.String("delivery_id", claim.DeliveryID))
	defer operation.Finish(&err)

	if processor.collaboration != nil {
		handled, handleErr := processor.collaboration.HandleCollaboration(ctx, *claim)
		if handleErr != nil {
			return true, processor.acknowledgeFailure(ctx, claim, handleErr, !errors.Is(handleErr, ErrMalformedPayload))
		}
		if handled {
			err = processor.inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken)
			return true, err
		}
	}
	normalization, err := Normalize(Delivery{
		DeliveryID: claim.DeliveryID,
		EventName:  claim.EventName,
		Action:     claim.Action,
		Payload:    claim.Payload,
	})
	if err != nil {
		cause := fmt.Errorf("normalize webhook delivery %s: %w", claim.DeliveryID, err)
		return true, processor.acknowledgeFailure(ctx, claim, cause, false)
	}

	switch normalization.Outcome {
	case NormalizationSupported:
		if normalization.Event == nil {
			cause := errors.New("normalize webhook delivery: supported outcome has no event")
			return true, processor.acknowledgeFailure(ctx, claim, cause, false)
		}
		payload, err := json.Marshal(normalization.Event)
		if err != nil {
			cause := fmt.Errorf("encode normalized webhook delivery %s: %w", claim.DeliveryID, err)
			return true, processor.acknowledgeFailure(ctx, claim, cause, false)
		}
		if err := processor.coordinator.Complete(ctx, *claim, *normalization.Event, payload); err != nil {
			return true, processor.acknowledgeFailure(ctx, claim, err, !errors.Is(err, ErrPermanent))
		}
	case NormalizationIgnored:
		telemetry.SetOutcome(ctx, telemetry.DomainOutcome, "")
		if normalization.Event != nil {
			cause := errors.New("normalize webhook delivery: ignored outcome has an event")
			return true, processor.acknowledgeFailure(ctx, claim, cause, false)
		}
		if err := processor.inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken); err != nil {
			cause := fmt.Errorf("complete ignored webhook delivery %s: %w", claim.DeliveryID, err)
			return true, processor.acknowledgeFailure(ctx, claim, cause, true)
		}
	default:
		cause := fmt.Errorf("normalize webhook delivery: invalid outcome %q", normalization.Outcome)
		return true, processor.acknowledgeFailure(ctx, claim, cause, false)
	}
	return true, nil
}

func (processor *Processor) retryAfter(attempt int, metadata githubapi.SafeErrorMetadata) time.Duration {
	delay := processor.retryDelay
	for range max(0, attempt-1) {
		if delay > maximumRetryDelay/2 {
			delay = maximumRetryDelay
			break
		}
		delay *= 2
	}
	if metadata.RetryAfter > delay {
		delay = metadata.RetryAfter
	}
	if !metadata.ResetAt.IsZero() {
		if untilReset := time.Until(metadata.ResetAt); untilReset > delay {
			delay = untilReset
		}
	}
	return min(delay, maximumRetryDelay)
}

// acknowledgeFailure records a delivery failure. A retried delivery waits
// for an exponential backoff that honors GitHub rate-limit hints.
func (processor *Processor) acknowledgeFailure(ctx context.Context, claim *Claim, cause error, retryable bool) error {
	telemetry.SetOutcome(ctx, telemetry.Failure, "webhook_processing_failed")
	delay := time.Duration(0)
	if retryable {
		delay = processor.retryAfter(claim.AttemptCount, githubapi.ExtractSafeErrorMetadata(cause))
	}
	if err := processor.inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, cause, retryable, delay); err != nil {
		return errors.Join(cause, fmt.Errorf("acknowledge webhook delivery %s failure: %w", claim.DeliveryID, err))
	}
	if retryable {
		return cause
	}
	return nil
}

// Run processes deliveries until the context ends or a durable store operation fails.
func (processor *Processor) Run(ctx context.Context) error {
	for {
		processed, err := processor.ProcessNext(ctx)
		if err != nil {
			if processor.onError != nil {
				processor.onError(err)
			}
			if err := waitForPoll(ctx, processor.idlePollInterval); err != nil {
				return err
			}
			continue
		}
		if processed {
			continue
		}

		if err := waitForPoll(ctx, processor.idlePollInterval); err != nil {
			return err
		}
	}
}

func waitForPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
