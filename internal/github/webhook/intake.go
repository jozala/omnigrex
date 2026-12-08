package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Claim is one inbox delivery claimed for processing.
type Claim struct {
	Delivery
	ClaimToken   string
	AttemptCount int
	ReceivedAt   time.Time
}

// Inbox is the durable webhook inbox used by Processor. Every completion and
// acknowledgement is fenced by the claim token.
type Inbox interface {
	// ClaimDelivery leases the next pending delivery, if any.
	ClaimDelivery(ctx context.Context, owner string, lease time.Duration) (*Claim, error)
	// CompleteIgnored completes a claimed delivery that carries no coordinator event.
	CompleteIgnored(ctx context.Context, deliveryID, claimToken string) error
	// AcknowledgeFailure records a failed attempt. A retryable failure makes
	// the delivery claimable again after delay; any other fails it.
	AcknowledgeFailure(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error
}

// Coordinator receives the normalized events of webhook intake. Intake owns
// delivery persistence and normalization; the coordinator owns what an event
// means. A failure that retrying the same delivery cannot fix wraps
// ErrPermanent; its text is recorded as the delivery's failure.
type Coordinator interface {
	// ApplyPending applies at most one normalized event that an earlier
	// delivery left pending and reports whether it applied one.
	ApplyPending(ctx context.Context) (bool, error)
	// Complete durably completes a claimed delivery with its supported
	// normalized event, whose canonical encoding is payload, and hands the
	// event to the coordinator.
	Complete(ctx context.Context, claim Claim, event NormalizedEvent, payload json.RawMessage) error
}

// ErrPermanent classifies an intake or coordinator failure that retrying the
// same delivery cannot fix.
var ErrPermanent = errors.New("permanent webhook delivery failure")

// Permanent marks cause as a failure that retrying the same delivery cannot
// fix. The marked error keeps the text and identity of cause.
func Permanent(cause error) error {
	if cause == nil {
		return nil
	}
	return permanentFailure{cause: cause}
}

type permanentFailure struct{ cause error }

func (failure permanentFailure) Error() string   { return failure.cause.Error() }
func (failure permanentFailure) Unwrap() []error { return []error{failure.cause, ErrPermanent} }

// InertCoordinator is the production Coordinator until a configurable
// coordinator exists. It accepts every normalized event and produces no
// effect: the claimed delivery is completed as ignored and no event is left
// pending.
type InertCoordinator struct {
	inbox Inbox
}

var _ Coordinator = (*InertCoordinator)(nil)

// NewInertCoordinator returns the Coordinator that completes each event's
// delivery through inbox without acting on it.
func NewInertCoordinator(inbox Inbox) *InertCoordinator {
	return &InertCoordinator{inbox: inbox}
}

// ApplyPending implements Coordinator. No normalized event is ever pending.
func (*InertCoordinator) ApplyPending(context.Context) (bool, error) { return false, nil }

// Complete implements Coordinator by completing the claimed delivery as
// ignored.
func (coordinator *InertCoordinator) Complete(ctx context.Context, claim Claim, _ NormalizedEvent, _ json.RawMessage) error {
	return coordinator.inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken)
}
