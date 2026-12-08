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
	"reflect"
	"slices"
	"strings"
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
	if !slices.Equal(inbox.claimScopes, []string{"workflow"}) || inbox.claimOwner != "processor-a" || inbox.claimLease != 30*time.Second {
		t.Fatalf("claims = %v as (%q, %s), want one coordinator claim as (processor-a, 30s)", inbox.claimScopes, inbox.claimOwner, inbox.claimLease)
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

func TestProcessorIgnoresAPlanningLabelWithoutAPlanningActivationHandler(t *testing.T) {
	payload := strings.Replace(runLabelPayload, "omnigrex:run", "omnigrex:plan", 1)
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("issues", "labeled", payload)}}
	coordinator := &intakeCoordinator{}
	processor := newIntakeProcessor(t, inbox, coordinator)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the planning label completed", processed, err)
	}
	if len(inbox.ignored) != 1 || len(coordinator.completions) != 0 {
		t.Errorf("ignored %d, coordinator completions %d; want the unauthorized planning label ignored", len(inbox.ignored), len(coordinator.completions))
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
	if len(inbox.claimScopes) != 0 || len(inbox.claims) != 1 {
		t.Fatalf("claims = %v, want the inbox left for the next call", inbox.claimScopes)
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
	if len(inbox.claimScopes) != 0 {
		t.Fatalf("claims = %v, want none after a pending event failure", inbox.claimScopes)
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
		failure.retryable || failure.delayed || !errors.Is(failure.cause, webhook.ErrMalformedPayload) {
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
		{name: "permanent", err: webhook.Permanent(errors.New("Workflow locator mismatch"))},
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
	if _, err := webhook.NewProvisioningProcessor(&intakeInbox{}, valid); err != nil {
		t.Fatalf("NewProvisioningProcessor() with a valid composition error = %v", err)
	}

	if _, err := webhook.NewProcessor(&intakeInbox{}, valid); err == nil {
		t.Error("NewProcessor() without a Coordinator error = nil")
	}
	if _, err := webhook.NewProvisioningProcessor(&intakeInbox{}, withCoordinator); err == nil {
		t.Error("NewProvisioningProcessor() with a Coordinator error = nil")
	}
	if _, err := webhook.NewProcessor(nil, withCoordinator); err == nil {
		t.Error("NewProcessor() with a nil Inbox error = nil")
	}
	if _, err := webhook.NewProvisioningProcessor(nil, valid); err == nil {
		t.Error("NewProvisioningProcessor() with a nil Inbox error = nil")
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
			config.Coordinator = nil
			if _, err := webhook.NewProvisioningProcessor(&intakeInbox{}, config); err == nil {
				t.Error("NewProvisioningProcessor() error = nil, want a validation error")
			}
		})
	}
}

func TestProvisioningProvisionsAddedRepositoriesWithoutEnumeration(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("installation_repositories", "added",
		`{"action":"added","installation":{"id":99},"repositories_added":[{"id":9123,"name":"omnigrex","full_name":"jozala/omnigrex"}]}`)}}
	enumerator := &intakeEnumerator{}
	processor := newProvisioningIntakeProcessor(t, inbox, enumerator, 30*time.Second)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want provisioning processed", processed, err)
	}
	if enumerator.calls != 0 {
		t.Errorf("enumerator calls = %d, want none for webhook-listed repositories", enumerator.calls)
	}
	want := []provisioned{{
		fencedDelivery: fencedDelivery{deliveryID: validDeliveryID(), claimToken: intakeClaimToken}, installationID: 99,
		repositories: []webhook.ProvisioningRepository{{ID: 9123, Owner: "jozala", Name: "omnigrex"}}, lease: 30 * time.Second,
	}}
	if !reflect.DeepEqual(inbox.provisioned, want) {
		t.Errorf("CompleteProvisioning() = %#v, want %#v", inbox.provisioned, want)
	}
	if !slices.Equal(inbox.claimScopes, []string{"provisioning"}) || len(inbox.failures) != 0 {
		t.Errorf("claims %v, failures %#v; want one provisioning claim without failure", inbox.claimScopes, inbox.failures)
	}
}

func TestProvisioningEnumeratesANewInstallationInsteadOfTrustingTheWebhookList(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("installation", "created",
		`{"action":"created","installation":{"id":99},"repositories":[{"id":1,"name":"stale","full_name":"acme/stale"}]}`)}}
	enumerator := &intakeEnumerator{
		repositories: []githubapi.InstallationRepository{{ID: 9123, Owner: "jozala", Name: "omnigrex"}, {ID: 9124, Owner: "jozala", Name: "widgets"}},
		invalid:      []string{"repository entry 3 has no identity"},
	}
	processor := newProvisioningIntakeProcessor(t, inbox, enumerator, 30*time.Second)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want enumerated provisioning", processed, err)
	}
	if enumerator.calls != 1 || enumerator.installationID != 99 {
		t.Errorf("enumerator = (%d calls, installation %d), want one call for installation 99", enumerator.calls, enumerator.installationID)
	}
	wantRepositories := []webhook.ProvisioningRepository{{ID: 9123, Owner: "jozala", Name: "omnigrex"}, {ID: 9124, Owner: "jozala", Name: "widgets"}}
	if len(inbox.provisioned) != 1 || !reflect.DeepEqual(inbox.provisioned[0].repositories, wantRepositories) ||
		!slices.Equal(inbox.provisioned[0].invalid, enumerator.invalid) {
		t.Fatalf("provisioned = %#v, want the enumerated repositories with the enumerated invalid entries", inbox.provisioned)
	}
}

func TestProvisioningQueuesValidRepositoriesWhileReportingInvalidOnes(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("installation_repositories", "added",
		`{"action":"added","installation":{"id":99},"repositories_added":[
			{"id":9123,"name":"omnigrex","full_name":"jozala/omnigrex"},
			{"id":0,"name":"","full_name":""}]}`)}}
	processor := newProvisioningIntakeProcessor(t, inbox, nil, 30*time.Second)

	processed, err := processor.ProcessNext(context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want mixed provisioning processed", processed, err)
	}
	if len(inbox.provisioned) != 1 || len(inbox.provisioned[0].repositories) != 1 || inbox.provisioned[0].repositories[0].ID != 9123 ||
		len(inbox.provisioned[0].invalid) != 1 {
		t.Fatalf("provisioned = %#v, want the valid entry queued and the malformed one reported", inbox.provisioned)
	}
	if len(inbox.failures) != 0 {
		t.Errorf("failures = %#v, want none: invalid entries travel with the provisioning", inbox.failures)
	}
}

func TestProvisioningNeverReachesTheCoordinatorPath(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("repository", "created",
		`{"action":"created","installation":{"id":99},"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`)}}
	processor := newProvisioningIntakeProcessor(t, inbox, nil, 30*time.Second)

	processed, err := processor.ProcessNext(context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want provisioning processed", processed, err)
	}
	if !slices.Equal(inbox.claimScopes, []string{"provisioning"}) || len(inbox.provisioned) != 1 || len(inbox.ignored) != 0 {
		t.Fatalf("claims %v, provisioned %d, ignored %d; want one provisioning claim provisioned", inbox.claimScopes, len(inbox.provisioned), len(inbox.ignored))
	}
}

func TestProvisioningPermanentlyFailsAMisroutedCoordinatorEvent(t *testing.T) {
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("issues", "labeled", runLabelPayload)}}
	processor := newProvisioningIntakeProcessor(t, inbox, nil, 30*time.Second)

	processed, err := processor.ProcessNext(context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want the misrouted delivery durably handled", processed, err)
	}
	if len(inbox.failures) != 1 {
		t.Fatalf("failures = %#v, want one", inbox.failures)
	}
	failure := inbox.failures[0]
	if failure.deliveryID != validDeliveryID() || failure.claimToken != intakeClaimToken || failure.retryable || failure.cause == nil {
		t.Fatalf("failure = %#v, want one fenced terminal failure", failure)
	}
	if len(inbox.provisioned) != 0 || len(inbox.ignored) != 0 {
		t.Fatalf("provisioned %d, ignored %d; want the coordinator event neither provisioned nor completed", len(inbox.provisioned), len(inbox.ignored))
	}
}

func TestProvisioningClassifiesFailures(t *testing.T) {
	for _, test := range []struct {
		name       string
		eventName  string
		action     string
		payload    string
		attempt    int
		enumerator *intakeEnumerator
		provision  error
		retryable  bool
		delay      time.Duration
		malformed  bool
	}{
		{
			name: "transient enumeration", eventName: "installation", action: "created", payload: `{"action":"created","installation":{"id":99}}`, attempt: 1,
			enumerator: &intakeEnumerator{err: &githubapi.TransientError{Cause: errors.New("unavailable")}}, retryable: true, delay: 5 * time.Second,
		},
		{
			name: "repeated transient enumeration backs off", eventName: "installation", action: "created", payload: `{"action":"created","installation":{"id":99}}`, attempt: 3,
			enumerator: &intakeEnumerator{err: &githubapi.TransientError{Cause: errors.New("unavailable")}}, retryable: true, delay: 20 * time.Second,
		},
		{
			name: "lost installation", eventName: "installation", action: "created", payload: `{"action":"created","installation":{"id":99}}`, attempt: 1,
			enumerator: &intakeEnumerator{err: &githubapi.NotInstalledError{InstallationID: 99}},
		},
		{
			name: "enumerated repository without identity", eventName: "installation", action: "created", payload: `{"action":"created","installation":{"id":99}}`, attempt: 1,
			enumerator: &intakeEnumerator{repositories: []githubapi.InstallationRepository{{ID: 9123, Owner: "jozala"}}},
		},
		{
			name: "installation without an enumerator", eventName: "installation", action: "created", payload: `{"action":"created","installation":{"id":99}}`, attempt: 1,
		},
		{
			name: "permanent provisioning", eventName: "repository", action: "created", attempt: 1,
			payload:   `{"action":"created","installation":{"id":99},"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`,
			provision: webhook.Permanent(errors.New("repository identity conflicts")),
		},
		{
			name: "transient provisioning", eventName: "repository", action: "created", attempt: 2,
			payload:   `{"action":"created","installation":{"id":99},"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`,
			provision: errors.New("database unavailable"), retryable: true, delay: 10 * time.Second,
		},
		{
			name: "malformed provisioning", eventName: "repository", action: "created", payload: `{"action":"created","installation":{"id":99}}`, attempt: 1,
			malformed: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			claim := intakeClaim(test.eventName, test.action, test.payload)
			claim.AttemptCount = test.attempt
			inbox := &intakeInbox{claims: []*webhook.Claim{claim}, provisionErr: test.provision}
			var enumerator webhook.InstallationEnumerator
			if test.enumerator != nil {
				enumerator = test.enumerator
			}
			processor := newProvisioningIntakeProcessor(t, inbox, enumerator, 30*time.Second)

			processed, err := processor.ProcessNext(context.Background())
			if !processed || test.retryable != (err != nil) {
				t.Fatalf("ProcessNext() = (%t, %v), want an error only for a retryable failure", processed, err)
			}
			if len(inbox.failures) != 1 {
				t.Fatalf("failures = %#v, want one", inbox.failures)
			}
			failure := inbox.failures[0]
			if failure.retryable != test.retryable || failure.delay != test.delay || failure.attemptCount != test.attempt ||
				failure.claimToken != intakeClaimToken || test.malformed != errors.Is(failure.cause, webhook.ErrMalformedPayload) {
				t.Fatalf("failure = %#v, want retryable %t after %s for attempt %d", failure, test.retryable, test.delay, test.attempt)
			}
			if !test.malformed && !failure.delayed {
				t.Fatalf("failure = %#v, want a provisioning failure acknowledged with its delay", failure)
			}
			if test.provision == nil && len(inbox.provisioned) != 0 {
				t.Fatalf("provisioned = %#v, want none", inbox.provisioned)
			}
		})
	}
}

func TestProvisioningHonorsTheRateLimitResetWhenDeferringEnumeration(t *testing.T) {
	claim := intakeClaim("installation", "created", `{"action":"created","installation":{"id":99}}`)
	claim.AttemptCount = 2
	inbox := &intakeInbox{claims: []*webhook.Claim{claim}}
	enumerator := &intakeEnumerator{err: &githubapi.RateLimitError{
		APIError: &githubapi.APIError{StatusCode: 403, Method: "GET", Path: "/installation/repositories"}, ResetAt: time.Now().Add(time.Minute),
	}}
	processor := newProvisioningIntakeProcessor(t, inbox, enumerator, 30*time.Second)

	processed, err := processor.ProcessNext(context.Background())
	if !processed || err == nil || len(inbox.failures) != 1 || !inbox.failures[0].retryable {
		t.Fatalf("ProcessNext() = (%t, %v), failures %#v; want a deferred rate-limit failure", processed, err, inbox.failures)
	}
	if delay := inbox.failures[0].delay; delay < 50*time.Second || delay > time.Minute {
		t.Fatalf("retry delay = %s, want the GitHub reset in about one minute", delay)
	}
}

func TestProvisioningRenewsTheClaimDuringSlowEnumeration(t *testing.T) {
	enumerator := &intakeEnumerator{
		release:      make(chan struct{}),
		repositories: []githubapi.InstallationRepository{{ID: 9123, Owner: "jozala", Name: "omnigrex"}},
	}
	inbox := &intakeInbox{claims: []*webhook.Claim{intakeClaim("installation", "created", `{"action":"created","installation":{"id":99}}`)}}
	processor := newProvisioningIntakeProcessor(t, inbox, enumerator, 5*time.Second)

	done := make(chan error, 1)
	go func() {
		_, err := processor.ProcessNext(context.Background())
		done <- err
	}()
	// The renewal interval is a third of the lease: wait for the renewal
	// before enumeration plus one background renewal while it is blocked.
	waitFor(t, 10*time.Second, "claim renewals during enumeration", func() bool { return inbox.renewalCount() >= 2 })
	if len(inbox.provisionedSnapshot()) != 0 {
		t.Fatal("provisioning completed while enumeration was still blocked")
	}
	close(enumerator.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ProcessNext() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ProcessNext() did not complete after enumeration finished")
	}
	if len(inbox.provisioned) != 1 || len(inbox.provisioned[0].repositories) != 1 {
		t.Fatalf("provisioned = %#v, want one enumerated repository", inbox.provisioned)
	}
	for _, renewal := range inbox.renewalsSnapshot() {
		if renewal.deliveryID != validDeliveryID() || renewal.claimToken != intakeClaimToken || renewal.lease != 5*time.Second {
			t.Fatalf("renewal = %#v, want the claimed delivery renewed for its lease", renewal)
		}
	}
}

func TestProvisioningKeepsTheClaimLiveThroughSlowCompletion(t *testing.T) {
	inbox := &intakeInbox{
		claims: []*webhook.Claim{intakeClaim("repository", "created",
			`{"action":"created","installation":{"id":99},"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`)},
		provisionRelease: make(chan struct{}),
	}
	processor := newProvisioningIntakeProcessor(t, inbox, nil, 5*time.Second)

	done := make(chan error, 1)
	go func() {
		_, err := processor.ProcessNext(context.Background())
		done <- err
	}()
	waitFor(t, 15*time.Second, "claim renewals during completion", func() bool { return inbox.renewalCount() >= 3 })
	close(inbox.provisionRelease)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ProcessNext() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ProcessNext() did not complete after completion was released")
	}
	if len(inbox.provisioned) != 1 {
		t.Fatalf("provisioned = %#v, want the blocked completion recorded", inbox.provisioned)
	}
}

func TestProvisioningAbortsWhenTheClaimCannotBeRenewed(t *testing.T) {
	enumerator := &intakeEnumerator{release: make(chan struct{})}
	inbox := &intakeInbox{
		claims:   []*webhook.Claim{intakeClaim("installation", "created", `{"action":"created","installation":{"id":99}}`)},
		renewErr: errors.New("claim token superseded"),
	}
	processor := newProvisioningIntakeProcessor(t, inbox, enumerator, 5*time.Second)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = processor.ProcessNext(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		close(enumerator.release)
		t.Fatal("ProcessNext() kept enumerating after the claim renewal failed")
	}
	if len(inbox.provisioned) != 0 {
		t.Fatalf("provisioned = %#v, want none after the claim was lost", inbox.provisioned)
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

func newProvisioningIntakeProcessor(t *testing.T, inbox *intakeInbox, enumerator webhook.InstallationEnumerator, lease time.Duration) *webhook.Processor {
	t.Helper()
	processor, err := webhook.NewProvisioningProcessor(inbox, webhook.ProcessorConfig{
		ClaimOwner: "processor-a", LeaseDuration: lease, IdlePollInterval: time.Second,
		RetryDelay: 5 * time.Second, Enumerator: enumerator,
	})
	if err != nil {
		t.Fatalf("NewProvisioningProcessor() error = %v", err)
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

type provisioned struct {
	fencedDelivery
	installationID int64
	repositories   []webhook.ProvisioningRepository
	invalid        []string
	lease          time.Duration
}

type renewal struct {
	fencedDelivery
	lease time.Duration
}

type acknowledgedFailure struct {
	fencedDelivery
	attemptCount int
	cause        error
	retryable    bool
	delayed      bool
	delay        time.Duration
}

// intakeInbox is the durable webhook inbox. The provisioning renewal
// goroutine runs concurrently with ProcessNext, so its records are guarded.
type intakeInbox struct {
	mutex sync.Mutex

	claims           []*webhook.Claim
	claimScopes      []string
	claimOwner       string
	claimLease       time.Duration
	claimErr         error
	claimCalls       atomic.Int32
	onClaim          func(calls int) error
	ignored          []fencedDelivery
	ignoreErr        error
	provisioned      []provisioned
	provisionErr     error
	provisionRelease chan struct{}
	renewals         []renewal
	renewErr         error
	failures         []acknowledgedFailure
	failErr          error
}

func (inbox *intakeInbox) claim(scope, owner string, lease time.Duration) (*webhook.Claim, error) {
	calls := int(inbox.claimCalls.Add(1))
	if inbox.onClaim != nil {
		if err := inbox.onClaim(calls); err != nil {
			return nil, err
		}
	}
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.claimScopes = append(inbox.claimScopes, scope)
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

func (inbox *intakeInbox) ClaimWorkflowDelivery(_ context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	return inbox.claim("workflow", owner, lease)
}

func (inbox *intakeInbox) ClaimProvisioningDelivery(_ context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	return inbox.claim("provisioning", owner, lease)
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

func (inbox *intakeInbox) CompleteProvisioning(ctx context.Context, deliveryID, claimToken string, installationID int64, repositories []webhook.ProvisioningRepository, invalid []string, lease time.Duration) error {
	if inbox.provisionRelease != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-inbox.provisionRelease:
		}
	}
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	if inbox.provisionErr != nil {
		return inbox.provisionErr
	}
	var reported []string
	if len(invalid) != 0 {
		reported = slices.Clone(invalid)
	}
	inbox.provisioned = append(inbox.provisioned, provisioned{
		fencedDelivery: fencedDelivery{deliveryID: deliveryID, claimToken: claimToken}, installationID: installationID,
		repositories: slices.Clone(repositories), invalid: reported, lease: lease,
	})
	return nil
}

func (inbox *intakeInbox) provisionedSnapshot() []provisioned {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	return slices.Clone(inbox.provisioned)
}

func (inbox *intakeInbox) RenewClaim(_ context.Context, deliveryID, claimToken string, lease time.Duration) error {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.renewals = append(inbox.renewals, renewal{fencedDelivery: fencedDelivery{deliveryID: deliveryID, claimToken: claimToken}, lease: lease})
	return inbox.renewErr
}

func (inbox *intakeInbox) renewalCount() int {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	return len(inbox.renewals)
}

func (inbox *intakeInbox) renewalsSnapshot() []renewal {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	return slices.Clone(inbox.renewals)
}

func (inbox *intakeInbox) AcknowledgeFailure(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool) error {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.failures = append(inbox.failures, acknowledgedFailure{
		fencedDelivery: fencedDelivery{deliveryID: deliveryID, claimToken: claimToken}, attemptCount: attemptCount, cause: cause, retryable: retryable,
	})
	return inbox.failErr
}

func (inbox *intakeInbox) AcknowledgeFailureAfter(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.failures = append(inbox.failures, acknowledgedFailure{
		fencedDelivery: fencedDelivery{deliveryID: deliveryID, claimToken: claimToken}, attemptCount: attemptCount, cause: cause, retryable: retryable,
		delayed: true, delay: delay,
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

type intakeEnumerator struct {
	mutex          sync.Mutex
	repositories   []githubapi.InstallationRepository
	invalid        []string
	err            error
	release        chan struct{}
	calls          int
	installationID int64
}

func (enumerator *intakeEnumerator) EnumerateInstallationRepositories(ctx context.Context, installationID int64) ([]githubapi.InstallationRepository, []string, error) {
	enumerator.mutex.Lock()
	enumerator.calls++
	enumerator.installationID = installationID
	release := enumerator.release
	enumerator.mutex.Unlock()
	if release != nil {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-release:
		}
	}
	return enumerator.repositories, enumerator.invalid, enumerator.err
}
