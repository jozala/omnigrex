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

// ProvisioningRepository is one repository whose managed labels are provisioned.
type ProvisioningRepository struct {
	ID    int64
	Owner string
	Name  string
}

// Inbox is the durable webhook inbox used by Processor. Every completion and
// acknowledgement is fenced by the claim token. A failure that retrying the
// same delivery cannot fix is marked Permanent.
type Inbox interface {
	ClaimWorkflowDelivery(ctx context.Context, owner string, lease time.Duration) (*Claim, error)
	ClaimProvisioningDelivery(ctx context.Context, owner string, lease time.Duration) (*Claim, error)
	// CompleteIgnored completes a claimed delivery that carries no coordinator event.
	CompleteIgnored(ctx context.Context, deliveryID, claimToken string) error
	// CompleteProvisioning durably queues managed label provisioning of the
	// repositories and completes the claimed delivery.
	CompleteProvisioning(ctx context.Context, deliveryID, claimToken string, installationID int64, repositories []ProvisioningRepository, invalid []string, lease time.Duration) error
	RenewClaim(ctx context.Context, deliveryID, claimToken string, lease time.Duration) error
	AcknowledgeFailure(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool) error
	AcknowledgeFailureAfter(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error
}

// Coordinator receives the normalized events of webhook intake. Intake owns
// delivery persistence and normalization; the coordinator owns what an event
// means. A failure that retrying the same delivery cannot fix is marked
// Permanent; its text is recorded as the delivery's failure.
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
