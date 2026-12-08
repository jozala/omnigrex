package webhook_test

// Webhook intake survives the removal of the legacy coordinator (phase-two
// plan section 6.4, F1a and F1b): it persists and normalizes deliveries and
// hands supported events to a Coordinator. These tests pin the Processor
// against the neutral Inbox and Coordinator ports only, so they keep covering
// intake after the legacy coordinator binding is deleted.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

const (
	intakeClaimToken = "323e4567-e89b-12d3-a456-426614174000"
	runLabelPayload  = `{"action":"labeled","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"issue":{"id":456,"number":12},"label":{"name":"omnigrex:run"}}`
	pushPayload      = `{"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`
)

func TestProcessorHandsASupportedEventToTheCoordinatorWithItsCanonicalPayload(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("issues", "labeled", runLabelPayload)}}
	coordinator := &intakeCoordinator{}
	processor := newIntakeProcessor(t, inbox, coordinator)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the delivery completed", processed, err)
	}
	if inbox.claimCalls.Load() != 1 || inbox.claimOwner != "processor-a" || inbox.claimLease != 30*time.Second {
		t.Fatalf("claims = %d as (%q, %s), want one claim as (processor-a, 30s)", inbox.claimCalls.Load(), inbox.claimOwner, inbox.claimLease)
	}
	if len(coordinator.completions) != 1 {
		t.Fatalf("Coordinator.Complete() calls = %d, want one", len(coordinator.completions))
	}
	completion := coordinator.completions[0]
	if completion.claim.DeliveryID != validDeliveryID() || completion.claim.ClaimToken != intakeClaimToken {
		t.Errorf("completed claim = (%q, %q), want the claimed delivery and token", completion.claim.DeliveryID, completion.claim.ClaimToken)
	}
	event := completion.event
	if event.DeliveryID != validDeliveryID() || event.EventName != "issues" || event.Action != "labeled" || event.Label != "omnigrex:run" ||
		event.Repository.ID != 9123 || event.Issue == nil || event.Issue.Number != 12 {
		t.Errorf("normalized event = %#v, want the labeled Issue", event)
	}
	canonical, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if string(completion.payload) != string(canonical) {
		t.Errorf("payload = %s, want the canonical encoding of the event %s", completion.payload, canonical)
	}
	if len(inbox.ignored) != 0 || len(inbox.failures) != 0 || coordinator.applyCalls != 1 {
		t.Errorf("ignored %d, failures %d, ApplyPending() calls %d; want only the coordinator completion after one pending check",
			len(inbox.ignored), len(inbox.failures), coordinator.applyCalls)
	}
}

func TestProcessorCompletesAnIgnoredDeliveryWithoutTheCoordinator(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("push", "", pushPayload)}}
	coordinator := &intakeCoordinator{}
	processor := newIntakeProcessor(t, inbox, coordinator)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the ignored delivery completed", processed, err)
	}
	if !reflect.DeepEqual(inbox.ignored, []fencedDelivery{{deliveryID: validDeliveryID(), claimToken: intakeClaimToken}}) {
		t.Errorf("CompleteIgnored() = %#v, want the claimed delivery under its claim token", inbox.ignored)
	}
	if len(coordinator.completions) != 0 || len(inbox.failures) != 0 {
		t.Errorf("coordinator completions %d, failures %d; want none", len(coordinator.completions), len(inbox.failures))
	}
}

func TestProcessorAppliesAPendingNormalizedEventBeforeClaimingTheInbox(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("push", "", pushPayload)}}
	coordinator := &intakeCoordinator{pending: 1}
	processor := newIntakeProcessor(t, inbox, coordinator)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the pending event applied", processed, err)
	}
	if inbox.claimCalls.Load() != 0 || len(inbox.claims) != 1 {
		t.Fatalf("claims = %d, want the inbox left for the next call", inbox.claimCalls.Load())
	}
	if processed, err := processor.ProcessNext(context.Background()); err != nil || !processed || len(inbox.ignored) != 1 {
		t.Fatalf("second ProcessNext() = (%t, %v), ignored %d; want the inbox delivery processed", processed, err, len(inbox.ignored))
	}
}

func TestProcessorReportsAPendingEventFailureThenProcessesTheInbox(t *testing.T) {
	pendingErr := errors.New("corrupted historical payload")
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("push", "", pushPayload)}}
	coordinator := &intakeCoordinator{applyErr: pendingErr}
	processor := newIntakeProcessor(t, inbox, coordinator)

	if processed, err := processor.ProcessNext(context.Background()); processed || !errors.Is(err, pendingErr) {
		t.Fatalf("first ProcessNext() = (%t, %v), want the pending event failure reported", processed, err)
	}
	if inbox.claimCalls.Load() != 0 {
		t.Fatalf("claims = %d, want none after a pending event failure", inbox.claimCalls.Load())
	}
	// The coordinator settles the failed pending event before reporting it.
	coordinator.applyErr = nil
	if processed, err := processor.ProcessNext(context.Background()); !processed || err != nil || len(inbox.ignored) != 1 {
		t.Fatalf("second ProcessNext() = (%t, %v), ignored %d; want the inbox delivery processed", processed, err, len(inbox.ignored))
	}
}

func TestProcessorTerminallyFailsAMalformedDelivery(t *testing.T) {
	claim := intakeClaim("issues", "closed", `{`)
	claim.AttemptCount = 2
	inbox := &intakeInbox{claims: []*webhook.Claim{claim}}
	coordinator := &intakeCoordinator{}
	processor := newIntakeProcessor(t, inbox, coordinator)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the malformed delivery durably handled", processed, err)
	}
	if len(inbox.failures) != 1 {
		t.Fatalf("failures = %#v, want one", inbox.failures)
	}
	failure := inbox.failures[0]
	if failure.deliveryID != validDeliveryID() || failure.claimToken != intakeClaimToken || failure.attemptCount != 2 ||
		failure.retryable || failure.delay != 0 || !errors.Is(failure.cause, webhook.ErrMalformedPayload) {
		t.Errorf("failure = %#v, want a fenced terminal ErrMalformedPayload failure of attempt 2", failure)
	}
	if len(coordinator.completions) != 0 || len(inbox.ignored) != 0 {
		t.Errorf("coordinator completions %d, ignored %d; want none", len(coordinator.completions), len(inbox.ignored))
	}
}

func TestProcessorClassifiesCoordinatorFailures(t *testing.T) {
	for _, test := range []struct {
		name      string
		err       error
		retryable bool
	}{
		{name: "permanent", err: fmt.Errorf("owner locator mismatch: %w", webhook.ErrPermanent)},
		{name: "transient", err: errors.New("database unavailable"), retryable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("issues", "labeled", runLabelPayload)}}
			coordinator := &intakeCoordinator{completeErr: test.err}
			processor := newIntakeProcessor(t, inbox, coordinator)

			processed, err := processor.ProcessNext(context.Background())
			if !processed {
				t.Fatal("ProcessNext() processed = false, want the claim handled")
			}
			if test.retryable != (err != nil) || err != nil && !errors.Is(err, test.err) {
				t.Fatalf("ProcessNext() error = %v, want an error only for a retryable failure", err)
			}
			if len(inbox.failures) != 1 || inbox.failures[0].retryable != test.retryable || !errors.Is(inbox.failures[0].cause, test.err) ||
				inbox.failures[0].claimToken != intakeClaimToken {
				t.Fatalf("failures = %#v, want one fenced failure with retryable %t", inbox.failures, test.retryable)
			}
		})
	}
}

func TestProcessorBacksOffRetryableFailures(t *testing.T) {
	for _, test := range []struct {
		name    string
		attempt int
		err     error
		delay   time.Duration
	}{
		{name: "first attempt", attempt: 1, err: errors.New("database unavailable"), delay: 5 * time.Second},
		{name: "repeated attempt doubles", attempt: 3, err: errors.New("database unavailable"), delay: 20 * time.Second},
		{name: "permanent failure is not delayed", attempt: 2, err: fmt.Errorf("conflict: %w", webhook.ErrPermanent)},
	} {
		t.Run(test.name, func(t *testing.T) {
			claim := intakeClaim("issues", "labeled", runLabelPayload)
			claim.AttemptCount = test.attempt
			inbox := &intakeInbox{claims: []*webhook.Claim{claim}}
			processor := newIntakeProcessor(t, inbox, &intakeCoordinator{completeErr: test.err})
			if processed, _ := processor.ProcessNext(context.Background()); !processed {
				t.Fatal("ProcessNext() processed = false, want the claim handled")
			}
			if len(inbox.failures) != 1 || inbox.failures[0].delay != test.delay || inbox.failures[0].attemptCount != test.attempt {
				t.Fatalf("failures = %#v, want one failure delayed %s", inbox.failures, test.delay)
			}
		})
	}
}

func TestProcessorHonorsTheRateLimitResetWhenDeferringADelivery(t *testing.T) {
	claim := intakeClaim("issues", "labeled", runLabelPayload)
	claim.AttemptCount = 2
	inbox := &intakeInbox{claims: []*webhook.Claim{claim}}
	rateLimited := &githubapi.RateLimitError{
		APIError: &githubapi.APIError{StatusCode: 403, Method: "GET", Path: "/repos/jozala/omnigrex"}, ResetAt: time.Now().Add(time.Minute),
	}
	processor := newIntakeProcessor(t, inbox, &intakeCoordinator{completeErr: rateLimited})

	processed, err := processor.ProcessNext(context.Background())
	if !processed || err == nil || len(inbox.failures) != 1 || !inbox.failures[0].retryable {
		t.Fatalf("ProcessNext() = (%t, %v), failures %#v; want a deferred rate-limit failure", processed, err, inbox.failures)
	}
	if delay := inbox.failures[0].delay; delay < 50*time.Second || delay > time.Minute {
		t.Fatalf("retry delay = %s, want the GitHub reset in about one minute", delay)
	}
}

func TestInertCoordinatorCompletesEveryEventWithoutEffects(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("issues", "labeled", runLabelPayload)}}
	coordinator := webhook.NewInertCoordinator(inbox)
	if pending, err := coordinator.ApplyPending(context.Background()); pending || err != nil {
		t.Fatalf("ApplyPending() = (%t, %v), want nothing pending", pending, err)
	}
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator: coordinator, ClaimOwner: "processor-a", LeaseDuration: 30 * time.Second, IdlePollInterval: time.Second, RetryDelay: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := processor.ProcessNext(context.Background()); !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want the event completed", processed, err)
	}
	if len(inbox.ignored) != 1 || inbox.ignored[0].claimToken != intakeClaimToken || len(inbox.failures) != 0 {
		t.Fatalf("ignored %#v, failures %#v; want the delivery completed as ignored", inbox.ignored, inbox.failures)
	}
}

func TestProcessorRetriesAFailedIgnoredCompletion(t *testing.T) {
	completeErr := errors.New("connection reset")
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("push", "", pushPayload)}, ignoreErr: completeErr}
	processor := newIntakeProcessor(t, inbox, &intakeCoordinator{})

	processed, err := processor.ProcessNext(context.Background())
	if !processed || !errors.Is(err, completeErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want the completion failure", processed, err)
	}
	if len(inbox.failures) != 1 || !inbox.failures[0].retryable || !errors.Is(inbox.failures[0].cause, completeErr) {
		t.Fatalf("failures = %#v, want one retryable failure", inbox.failures)
	}
}

func TestProcessorReturnsDurableInboxErrors(t *testing.T) {
	claimErr := errors.New("database unavailable")
	processor := newIntakeProcessor(t, &intakeInbox{claimErr: claimErr}, &intakeCoordinator{})
	if processed, err := processor.ProcessNext(context.Background()); processed || !errors.Is(err, claimErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want the claim failure unprocessed", processed, err)
	}

	acknowledgeErr := errors.New("failure fence lost")
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("issues", "closed", `{`)}, failErr: acknowledgeErr}
	processor = newIntakeProcessor(t, inbox, &intakeCoordinator{})
	processed, err := processor.ProcessNext(context.Background())
	if !processed || !errors.Is(err, acknowledgeErr) || !errors.Is(err, webhook.ErrMalformedPayload) {
		t.Fatalf("ProcessNext() = (%t, %v), want the handled claim with both the cause and the acknowledgement failure", processed, err)
	}
}

func TestProcessorReturnsIdleWithoutAClaim(t *testing.T) {
	inbox := &intakeInbox{}
	processor := newIntakeProcessor(t, inbox, &intakeCoordinator{})
	if processed, err := processor.ProcessNext(context.Background()); processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want idle", processed, err)
	}
}

func TestProcessorRunPollsBoundedlyUntilItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	inbox := &intakeInbox{onClaim: func(calls int) error {
		if calls == 3 {
			cancel()
		}
		return nil
	}}
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator: &intakeCoordinator{}, ClaimOwner: "processor-a", LeaseDuration: 30 * time.Second,
		IdlePollInterval: time.Millisecond, RetryDelay: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := processor.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if calls := inbox.claimCalls.Load(); calls != 3 {
		t.Fatalf("claim calls = %d, want 3 bounded polls", calls)
	}
}

func TestProcessorRunReportsAndRetriesOperationFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	operationErr := errors.New("database unavailable")
	inbox := &intakeInbox{onClaim: func(calls int) error {
		if calls == 3 {
			cancel()
			return nil
		}
		return operationErr
	}}
	var reported atomic.Int32
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator: &intakeCoordinator{}, ClaimOwner: "processor-a", LeaseDuration: 30 * time.Second,
		IdlePollInterval: time.Millisecond, RetryDelay: 5 * time.Second,
		OnError: func(err error) {
			if !errors.Is(err, operationErr) {
				t.Errorf("reported error = %v, want the operation failure", err)
			}
			reported.Add(1)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := processor.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if inbox.claimCalls.Load() != 3 || reported.Load() != 2 {
		t.Fatalf("claim calls/reports = (%d, %d), want (3, 2)", inbox.claimCalls.Load(), reported.Load())
	}
}

func TestNewProcessorValidatesItsComposition(t *testing.T) {
	valid := webhook.ProcessorConfig{ClaimOwner: "processor-a", LeaseDuration: 30 * time.Second, IdlePollInterval: time.Second, RetryDelay: 5 * time.Second}
	withCoordinator := valid
	withCoordinator.Coordinator = &intakeCoordinator{}
	if _, err := webhook.NewProcessor(&intakeInbox{}, withCoordinator); err != nil {
		t.Fatalf("NewProcessor() with a valid composition error = %v", err)
	}

	if _, err := webhook.NewProcessor(&intakeInbox{}, valid); err == nil {
		t.Error("NewProcessor() without a Coordinator error = nil")
	}
	if _, err := webhook.NewProcessor(nil, withCoordinator); err == nil {
		t.Error("NewProcessor() with a nil Inbox error = nil")
	}

	for _, test := range []struct {
		name   string
		mutate func(*webhook.ProcessorConfig)
	}{
		{name: "empty owner", mutate: func(config *webhook.ProcessorConfig) { config.ClaimOwner = " " }},
		{name: "short lease", mutate: func(config *webhook.ProcessorConfig) { config.LeaseDuration = 5*time.Second - time.Millisecond }},
		{name: "zero idle poll", mutate: func(config *webhook.ProcessorConfig) { config.IdlePollInterval = 0 }},
		{name: "zero retry delay", mutate: func(config *webhook.ProcessorConfig) { config.RetryDelay = 0 }},
		{name: "unbounded retry delay", mutate: func(config *webhook.ProcessorConfig) { config.RetryDelay = 366 * 24 * time.Hour }},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := withCoordinator
			test.mutate(&config)
			if _, err := webhook.NewProcessor(&intakeInbox{}, config); err == nil {
				t.Error("NewProcessor() error = nil, want a validation error")
			}
		})
	}
}

func intakeClaim(eventName, action, payload string) *webhook.Claim {
	return &webhook.Claim{
		Delivery:   webhook.Delivery{DeliveryID: validDeliveryID(), EventName: eventName, Action: action, Payload: []byte(payload)},
		ClaimToken: intakeClaimToken, AttemptCount: 1, ReceivedAt: time.Date(2026, time.September, 2, 7, 30, 0, 0, time.UTC),
	}
}

func newIntakeProcessor(t *testing.T, inbox *intakeInbox, coordinator *intakeCoordinator) *webhook.Processor {
	t.Helper()
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator: coordinator, ClaimOwner: "processor-a", LeaseDuration: 30 * time.Second,
		IdlePollInterval: time.Second, RetryDelay: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewProcessor() error = %v", err)
	}
	return processor
}

func waitFor(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	for !condition() {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

type fencedDelivery struct{ deliveryID, claimToken string }

type acknowledgedFailure struct {
	fencedDelivery
	attemptCount int
	cause        error
	retryable    bool
	delay        time.Duration
}

// intakeInbox is the durable webhook inbox. Run polls it from another
// goroutine in some tests, so its records are guarded.
type intakeInbox struct {
	mutex sync.Mutex

	claims     []*webhook.Claim
	claimOwner string
	claimLease time.Duration
	claimErr   error
	claimCalls atomic.Int32
	onClaim    func(calls int) error
	ignored    []fencedDelivery
	ignoreErr  error
	failures   []acknowledgedFailure
	failErr    error
}

func (inbox *intakeInbox) ClaimDelivery(_ context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	calls := int(inbox.claimCalls.Add(1))
	if inbox.onClaim != nil {
		if err := inbox.onClaim(calls); err != nil {
			return nil, err
		}
	}
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.claimOwner, inbox.claimLease = owner, lease
	if inbox.claimErr != nil {
		return nil, inbox.claimErr
	}
	if len(inbox.claims) == 0 {
		return nil, nil
	}
	claim := inbox.claims[0]
	inbox.claims = inbox.claims[1:]
	return claim, nil
}

func (inbox *intakeInbox) CompleteIgnored(_ context.Context, deliveryID, claimToken string) error {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	if inbox.ignoreErr != nil {
		return inbox.ignoreErr
	}
	inbox.ignored = append(inbox.ignored, fencedDelivery{deliveryID: deliveryID, claimToken: claimToken})
	return nil
}

func (inbox *intakeInbox) AcknowledgeFailure(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.failures = append(inbox.failures, acknowledgedFailure{
		fencedDelivery: fencedDelivery{deliveryID: deliveryID, claimToken: claimToken}, attemptCount: attemptCount, cause: cause, retryable: retryable,
		delay: delay,
	})
	return inbox.failErr
}

type coordinatorCompletion struct {
	claim   webhook.Claim
	event   webhook.NormalizedEvent
	payload json.RawMessage
}

type intakeCoordinator struct {
	pending     int
	applyCalls  int
	applyErr    error
	completions []coordinatorCompletion
	completeErr error
}

func (coordinator *intakeCoordinator) ApplyPending(context.Context) (bool, error) {
	coordinator.applyCalls++
	if coordinator.applyErr != nil {
		return false, coordinator.applyErr
	}
	if coordinator.pending == 0 {
		return false, nil
	}
	coordinator.pending--
	return true, nil
}

func (coordinator *intakeCoordinator) Complete(_ context.Context, claim webhook.Claim, event webhook.NormalizedEvent, payload json.RawMessage) error {
	coordinator.completions = append(coordinator.completions, coordinatorCompletion{claim: claim, event: event, payload: slices.Clone(payload)})
	return coordinator.completeErr
}
