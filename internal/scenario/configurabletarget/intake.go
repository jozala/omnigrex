package configurabletarget

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

// Intake observes the webhook intake of the memory targets built over it.
// Its zero value is ready to use, and it is safe for concurrent use.
type Intake struct {
	mutex    sync.Mutex
	failures []PermanentFailure
}

// PermanentFailure is one delivery that failed permanently: its delivery ID,
// event name, and action, and the text of the cause the Processor
// acknowledged.
type PermanentFailure struct {
	DeliveryID, Event, Action string
	Cause                     string
}

// PermanentFailures returns the deliveries the webhook Processor acknowledged
// as failed and not retryable, in the order it failed them.
func (observed *Intake) PermanentFailures() []PermanentFailure {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	return slices.Clone(observed.failures)
}

func (observed *Intake) failed(failure PermanentFailure) {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	observed.failures = append(observed.failures, failure)
}

// intake is the in-memory webhook inbox of the real webhook Processor: the
// memory target's deliveries queue here in arrival order, the Processor
// claims and normalizes them, and the coordinator completes each claimed
// delivery as its webhook Deliveries. Every completion and acknowledgement is
// fenced by the claim token. A retryable failure queues the delivery again;
// a permanent one ends it, recorded in observed as the durable inbox records
// it failed.
type intake struct {
	mutex    sync.Mutex
	queued   []webhook.Claim
	claims   map[string]webhook.Claim // the held claims by delivery ID
	claimed  int
	observed *Intake
}

var _ webhook.Inbox = (*intake)(nil)

func (intake *intake) add(delivery webhook.Delivery) {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	intake.queued = append(intake.queued, webhook.Claim{Delivery: delivery, AttemptCount: 1})
}

func (intake *intake) ClaimWorkflowDelivery(context.Context, string, time.Duration) (*webhook.Claim, error) {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	if len(intake.queued) == 0 {
		return nil, nil
	}
	claim := intake.queued[0]
	intake.queued = intake.queued[1:]
	intake.claimed++
	claim.ClaimToken = fmt.Sprintf("scenario-claim-%d", intake.claimed)
	intake.claims[claim.DeliveryID] = claim
	return &claim, nil
}

// ClaimProvisioningDelivery claims nothing: the workflow Processor claims
// every delivery of the memory target.
func (intake *intake) ClaimProvisioningDelivery(context.Context, string, time.Duration) (*webhook.Claim, error) {
	return nil, nil
}

func (intake *intake) CompleteDelivery(_ context.Context, deliveryID, claimToken string) error {
	return intake.release(deliveryID, claimToken)
}

func (intake *intake) CompleteIgnored(_ context.Context, deliveryID, claimToken string) error {
	return intake.release(deliveryID, claimToken)
}

// CompleteProvisioning completes the delivery: the memory target provisions
// no repository labels.
func (intake *intake) CompleteProvisioning(_ context.Context, deliveryID, claimToken string, _ int64, _ []webhook.ProvisioningRepository, _ []string, _ time.Duration) error {
	return intake.release(deliveryID, claimToken)
}

func (intake *intake) RenewClaim(_ context.Context, deliveryID, claimToken string, _ time.Duration) error {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	return intake.held(deliveryID, claimToken)
}

func (intake *intake) AcknowledgeFailure(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool) error {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	if err := intake.held(deliveryID, claimToken); err != nil {
		return err
	}
	claim := intake.claims[deliveryID]
	delete(intake.claims, deliveryID)
	if retryable {
		intake.queued = append(intake.queued, webhook.Claim{Delivery: claim.Delivery, AttemptCount: attemptCount + 1})
		return nil
	}
	intake.observed.failed(PermanentFailure{DeliveryID: deliveryID, Event: claim.EventName, Action: claim.Action, Cause: failureText(cause)})
	return nil
}

func (intake *intake) AcknowledgeFailureAfter(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, _ time.Duration) error {
	return intake.AcknowledgeFailure(ctx, deliveryID, claimToken, attemptCount, cause, retryable)
}

// failureText is the recorded text of a failure's cause.
func failureText(cause error) string {
	if cause == nil {
		return "no cause"
	}
	return cause.Error()
}

// release ends a held claim.
func (intake *intake) release(deliveryID, claimToken string) error {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	if err := intake.held(deliveryID, claimToken); err != nil {
		return err
	}
	delete(intake.claims, deliveryID)
	return nil
}

// held checks that claimToken holds the claim of a delivery. Callers hold the
// mutex.
func (intake *intake) held(deliveryID, claimToken string) error {
	if claim, found := intake.claims[deliveryID]; !found || claim.ClaimToken != claimToken {
		return fmt.Errorf("webhook delivery %s is not claimed by %s", deliveryID, claimToken)
	}
	return nil
}
