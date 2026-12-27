package configurabletarget

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

// Intake observes the webhook intake of the memory targets built over it,
// and the log of their coordinator. Its zero value is ready to use, and it
// is safe for concurrent use.
type Intake struct {
	mutex    sync.Mutex
	failures []PermanentFailure
	logs     []LogRecord
	// adapter is the coordinator composed over the Intake (NewAdapter),
	// which the core operations of the scenarios act through.
	adapter *Adapter
}

// LogRecord is one record of the coordinator's log: its level, message,
// and attributes, each formatted as text.
type LogRecord struct {
	Level   slog.Level
	Message string
	Attrs   map[string]string
}

// CoordinatorLogs returns the records of the coordinator's log, in order.
func (observed *Intake) CoordinatorLogs() []LogRecord {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	return slices.Clone(observed.logs)
}

// logger is the coordinator's log, which records into observed.
func (observed *Intake) logger() *slog.Logger { return slog.New(logRecorder{observed: observed}) }

// logRecorder is a slog.Handler that records every record, with the
// attributes of its logger, into an Intake.
type logRecorder struct {
	observed *Intake
	attrs    []slog.Attr
}

func (logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (recorder logRecorder) Handle(_ context.Context, record slog.Record) error {
	attrs := map[string]string{}
	for _, attr := range recorder.attrs {
		attrs[attr.Key] = attr.Value.String()
	}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	recorder.observed.mutex.Lock()
	defer recorder.observed.mutex.Unlock()
	recorder.observed.logs = append(recorder.observed.logs, LogRecord{Level: record.Level, Message: record.Message, Attrs: attrs})
	return nil
}

func (recorder logRecorder) WithAttrs(attrs []slog.Attr) slog.Handler {
	return logRecorder{observed: recorder.observed, attrs: append(slices.Clone(recorder.attrs), attrs...)}
}

func (recorder logRecorder) WithGroup(string) slog.Handler { return recorder }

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
// it failed. A delivery is received when it queues, on the scenario clock.
type intake struct {
	now func() time.Time

	mutex   sync.Mutex
	queued  []webhook.Claim
	claims  map[string]webhook.Claim // the held claims by delivery ID
	claimed int
}

var _ webhook.Inbox = (*intake)(nil)

func (intake *intake) add(delivery webhook.Delivery) {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	intake.queued = append(intake.queued, webhook.Claim{Delivery: delivery, AttemptCount: 1, ReceivedAt: intake.now()})
}

func (intake *intake) ClaimDelivery(context.Context, string, time.Duration) (*webhook.Claim, error) {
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

func (intake *intake) CompleteDelivery(_ context.Context, deliveryID, claimToken string) error {
	return intake.release(deliveryID, claimToken)
}

func (intake *intake) CompleteIgnored(_ context.Context, deliveryID, claimToken string) error {
	return intake.release(deliveryID, claimToken)
}

func (intake *intake) AcknowledgeFailure(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, _ time.Duration) error {
	intake.mutex.Lock()
	defer intake.mutex.Unlock()
	if err := intake.held(deliveryID, claimToken); err != nil {
		return err
	}
	claim := intake.claims[deliveryID]
	delete(intake.claims, deliveryID)
	if retryable {
		intake.queued = append(intake.queued, webhook.Claim{Delivery: claim.Delivery, AttemptCount: attemptCount + 1, ReceivedAt: claim.ReceivedAt})
	}
	return nil
}

// observingInbox is a target's webhook inbox that records in observed every
// delivery it fails permanently, as the durable inbox records it failed.
type observingInbox struct {
	Inbox
	observed *Intake

	mutex  sync.Mutex
	claims map[string]webhook.Claim // the claimed deliveries by delivery ID
}

func (inbox *observingInbox) ClaimDelivery(ctx context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	claim, err := inbox.Inbox.ClaimDelivery(ctx, owner, lease)
	if err != nil || claim == nil {
		return claim, err
	}
	inbox.mutex.Lock()
	inbox.claims[claim.DeliveryID] = *claim
	inbox.mutex.Unlock()
	return claim, nil
}

func (inbox *observingInbox) AcknowledgeFailure(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error {
	if err := inbox.Inbox.AcknowledgeFailure(ctx, deliveryID, claimToken, attemptCount, cause, retryable, delay); err != nil || retryable {
		return err
	}
	inbox.mutex.Lock()
	claim := inbox.claims[deliveryID]
	inbox.mutex.Unlock()
	inbox.observed.failed(PermanentFailure{DeliveryID: deliveryID, Event: claim.EventName, Action: claim.Action, Cause: failureText(cause)})
	return nil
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
