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

// errInvalidProvisioning is a provisioning delivery whose repositories cannot
// be provisioned as received. It fails the delivery permanently.
var errInvalidProvisioning = errors.New("invalid provisioning delivery")

const maximumProvisioningRetryDelay = 365 * 24 * time.Hour

// InstallationEnumerator lists every repository accessible to one installation.
// It is used only for installation.created, whose webhook repository list may be
// incomplete, and keeps provisioning complete without trusting that list.
type InstallationEnumerator interface {
	EnumerateInstallationRepositories(context.Context, int64) ([]githubapi.InstallationRepository, []string, error)
}

// ProcessorConfig controls claim ownership, lease duration, and idle polling.
type ProcessorConfig struct {
	// Coordinator receives normalized events; a provisioning processor has none.
	Coordinator      Coordinator
	Collaboration    CollaborationHandler
	ClaimOwner       string
	LeaseDuration    time.Duration
	IdlePollInterval time.Duration
	RetryDelay       time.Duration
	Enumerator       InstallationEnumerator
	OnError          func(error)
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
	enumerator       InstallationEnumerator
	onError          func(error)
	provisioning     bool
}

// NewProcessor processes coordinator deliveries and pending normalized events.
func NewProcessor(inbox Inbox, config ProcessorConfig) (*Processor, error) {
	if config.Coordinator == nil {
		return nil, errors.New("webhook processor coordinator is nil")
	}
	return newProcessor(inbox, config, false)
}

// NewProvisioningProcessor processes repository onboarding deliveries independently of coordinator events.
func NewProvisioningProcessor(inbox Inbox, config ProcessorConfig) (*Processor, error) {
	if config.Coordinator != nil {
		return nil, errors.New("webhook provisioning processor has a coordinator")
	}
	return newProcessor(inbox, config, true)
}

func newProcessor(inbox Inbox, config ProcessorConfig, provisioning bool) (*Processor, error) {
	if inbox == nil {
		return nil, errors.New("webhook processor store is nil")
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
	if config.RetryDelay <= 0 || config.RetryDelay > maximumProvisioningRetryDelay {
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
		enumerator:       config.Enumerator,
		onError:          config.OnError,
		provisioning:     provisioning,
	}, nil
}

// ProcessNext durably applies at most one historical event or claimed delivery.
// The returned boolean reports whether work was processed.
func (processor *Processor) ProcessNext(ctx context.Context) (processed bool, err error) {
	if !processor.provisioning {
		if applied, err := processor.coordinator.ApplyPending(ctx); err != nil {
			return false, fmt.Errorf("apply pending normalized event: %w", err)
		} else if applied {
			return true, nil
		}
	}

	var claim *Claim
	if processor.provisioning {
		claim, err = processor.inbox.ClaimProvisioningDelivery(ctx, processor.claimOwner, processor.leaseDuration)
	} else {
		claim, err = processor.inbox.ClaimWorkflowDelivery(ctx, processor.claimOwner, processor.leaseDuration)
	}
	if err != nil {
		return false, fmt.Errorf("claim webhook delivery: %w", err)
	}
	if claim == nil {
		return false, nil
	}
	ctx, operation := telemetry.StartOperation(ctx, telemetry.WebhookProcess, attribute.String("delivery_id", claim.DeliveryID))
	defer operation.Finish(&err)

	if processor.collaboration != nil && !processor.provisioning {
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
		if processor.coordinator == nil {
			// Claim filtering keeps coordinator events from the provisioning
			// processor; a misrouted one fails instead of being applied.
			cause := fmt.Errorf("webhook delivery %s is a coordinator event claimed for provisioning", claim.DeliveryID)
			return true, processor.acknowledgeFailure(ctx, claim, cause, false)
		}
		if handler, ok := processor.collaboration.(PlanningActivationHandler); ok {
			allowed, authErr := handler.AuthorizePlanningActivation(ctx, *claim, normalization.Event)
			if authErr != nil {
				return true, processor.acknowledgeFailure(ctx, claim, authErr, true)
			}
			if !allowed {
				return true, processor.inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken)
			}
		} else if normalization.Event.Label == "omnigrex:plan" {
			return true, processor.inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken)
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
		if normalization.Event != nil || normalization.Provisioning != nil {
			cause := errors.New("normalize webhook delivery: ignored outcome has an event")
			return true, processor.acknowledgeFailure(ctx, claim, cause, false)
		}
		if err := processor.inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken); err != nil {
			cause := fmt.Errorf("complete ignored webhook delivery %s: %w", claim.DeliveryID, err)
			return true, processor.acknowledgeFailure(ctx, claim, cause, true)
		}
	case NormalizationProvisioning:
		if normalization.Event != nil || normalization.Provisioning == nil {
			cause := errors.New("normalize webhook delivery: provisioning outcome has no provisioning event")
			return true, processor.acknowledgeFailure(ctx, claim, cause, false)
		}
		if err := processor.completeProvisioning(ctx, claim, *normalization.Provisioning); err != nil {
			cause := fmt.Errorf("complete label provisioning %s: %w", claim.DeliveryID, err)
			return true, processor.acknowledgeProvisioningFailure(ctx, claim, cause)
		}
	default:
		cause := fmt.Errorf("normalize webhook delivery: invalid outcome %q", normalization.Outcome)
		return true, processor.acknowledgeFailure(ctx, claim, cause, false)
	}
	return true, nil
}

func (processor *Processor) completeProvisioning(ctx context.Context, claim *Claim, event ProvisioningEvent) error {
	// Keep the webhook claim live from enumeration through durable job
	// insertion. For a large installation both the page scan and the
	// bounded job-insert batches can outlast one lease window; without
	// renewal a batch would roll back on an expired lease and eventually
	// exhaust the delivery without provisioning anything. Renewal loss
	// aborts the work below. Committed batches are durable before delivery
	// acknowledgement: a retry replays them idempotently through the same
	// per-delivery idempotency keys, converging on one job per repository
	// instead of starting with no queued work.
	workCtx, cancelWork := context.WithCancel(ctx)
	defer cancelWork()
	renewDone := make(chan struct{})
	go processor.renewLoop(workCtx, claim, cancelWork, renewDone)

	repositories := make([]ProvisioningRepository, 0, len(event.Repositories))
	invalid := append([]string{}, event.Invalid...)
	var err error
	if event.EventName == "installation" && event.Action == "created" {
		var enumerated []githubapi.InstallationRepository
		var enumeratedInvalid []string
		enumerated, enumeratedInvalid, err = processor.enumerateInstallation(workCtx, event.InstallationID)
		if err == nil {
			for _, repository := range enumerated {
				if repository.ID <= 0 || strings.TrimSpace(repository.Owner) == "" || strings.TrimSpace(repository.Name) == "" {
					err = fmt.Errorf("%w: enumerated repository identity is invalid", errInvalidProvisioning)
					break
				}
				repositories = append(repositories, ProvisioningRepository{
					ID: repository.ID, Owner: repository.Owner, Name: repository.Name,
				})
			}
			invalid = append(invalid, enumeratedInvalid...)
		}
	} else {
		for _, repository := range event.Repositories {
			repositories = append(repositories, ProvisioningRepository{
				ID: repository.ID, Owner: repository.Owner, Name: repository.Name,
			})
		}
	}
	if err == nil {
		err = processor.inbox.CompleteProvisioning(workCtx, claim.DeliveryID, claim.ClaimToken, event.InstallationID, repositories, invalid, processor.leaseDuration)
	}
	cancelWork()
	<-renewDone
	return err
}

func (processor *Processor) enumerateInstallation(ctx context.Context, installationID int64) ([]githubapi.InstallationRepository, []string, error) {
	if processor.enumerator == nil {
		return nil, nil, fmt.Errorf("%w: installation enumerator is not configured", errInvalidProvisioning)
	}
	return processor.enumerator.EnumerateInstallationRepositories(ctx, installationID)
}

// renewLoop renews the webhook claim immediately and then periodically until
// ctx ends. Any renewal failure cancels the provisioning work: the claim is
// already lost, so enumeration and insertion abort instead of racing expiry.
func (processor *Processor) renewLoop(ctx context.Context, claim *Claim, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	interval := processor.leaseDuration / 3
	if interval < time.Second {
		interval = time.Second
	}
	renew := func() bool {
		if err := processor.inbox.RenewClaim(ctx, claim.DeliveryID, claim.ClaimToken, processor.leaseDuration); err != nil {
			cancel()
			return false
		}
		return true
	}
	if !renew() {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !renew() {
				return
			}
		}
	}
}

func deterministicProvisioningFailure(err error) bool {
	return errors.Is(err, errInvalidProvisioning) || errors.Is(err, ErrPermanent)
}

func (processor *Processor) acknowledgeProvisioningFailure(ctx context.Context, claim *Claim, cause error) error {
	telemetry.SetOutcome(ctx, telemetry.Failure, "provisioning_failed")
	metadata := githubapi.ExtractSafeErrorMetadata(cause)
	retryable := !deterministicProvisioningFailure(cause) && !metadata.Permanent && (!metadata.APIClientError || metadata.APIRetryable || metadata.Transient)
	delay := time.Duration(0)
	if retryable {
		delay = processor.retryAfter(claim.AttemptCount, metadata)
	}
	if err := processor.inbox.AcknowledgeFailureAfter(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, cause, retryable, delay); err != nil {
		return errors.Join(cause, fmt.Errorf("acknowledge provisioning delivery %s failure: %w", claim.DeliveryID, err))
	}
	if retryable {
		return cause
	}
	return nil
}

func (processor *Processor) retryAfter(attempt int, metadata githubapi.SafeErrorMetadata) time.Duration {
	delay := processor.retryDelay
	for range max(0, attempt-1) {
		if delay > maximumProvisioningRetryDelay/2 {
			delay = maximumProvisioningRetryDelay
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
	return min(delay, maximumProvisioningRetryDelay)
}

func (processor *Processor) acknowledgeFailure(ctx context.Context, claim *Claim, cause error, retryable bool) error {
	telemetry.SetOutcome(ctx, telemetry.Failure, "webhook_processing_failed")
	if err := processor.inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, cause, retryable); err != nil {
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
