package store_test

// Phase-one plan sections 6.3, 6.4, 7.2-7.6, 11.3, and slice S10: one
// reusable conformance suite for each extracted platform repository contract,
// run against the memory bindings here, in the default unit gate, and against
// the PostgreSQL bindings in turn_platform_conformance_integration_test.go.
// The mcp.Ledger contract already has its suite in
// mcp_ledger_conformance_test.go; it is not repeated here.
//
//   - Turn request submission (turnexecution.TurnRequests): idempotent
//     durable acceptance, conflicting intent, observable rollback of rejected
//     requests, lost acknowledgments, and cancellation requests.
//   - Turn execution (turnexecution.Turn and the execution claim behind
//     turnexecution.TurnSource): exact lease/epoch/control authority,
//     conditional writes, single-writer exclusion, Session serialization
//     (ErrSessionBusy), capacity, admission
//     closure, result publication and its replay, and ownership transfer.
//   - Result delivery (turnexecution.ResultDeliveries): route binding,
//     delivery ownership, failed attempts, consumption acknowledgment and its
//     replay, and duplicate consumers.
//
// See internal/turnexecution/platform_contract_test.go for the assumed API.
// Conformance establishes matching port behavior, not identical SQL isolation,
// durability, or reproduction of legacy Workflow policy; the PostgreSQL
// fixture provisions real legacy owner records outside the core contract.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

const (
	conformanceRoute      turnexecution.ResultRoute = "PLATFORM_CONFORMANCE"
	conformanceOtherRoute turnexecution.ResultRoute = "PLATFORM_CONFORMANCE_OTHER"
	conformanceUnknown    turnexecution.ResultRoute = "PLATFORM_CONFORMANCE_UNREGISTERED"
)

// platformHarness provisions owner records and claims executions for one
// binding of the platform ports. Everything it does besides returning the
// bindings is outside the port contract. Each call of a harness factory
// returns an independent, empty platform with conformanceRoute and
// conformanceOtherRoute registered.
type platformHarness interface {
	// NewSession provisions a new Agent Session and its owner records.
	NewSession(t *testing.T) platformSession
	// PassTime makes elapsed pass for every lease of the platform, so that
	// no test waits for one to expire or depends on how fast it runs.
	PassTime(t *testing.T, elapsed time.Duration)
	// Claim claims the next runnable Turn execution through the binding's
	// production execution claim and returns its platform Turn.
	Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Turn, bool, error)
	// Deliveries is the binding's result delivery.
	Deliveries() turnexecution.ResultDeliveries
	// Expired is the binding's expired-execution recovery.
	Expired() turnexecution.ExpiredExecutions
	// StopJobs is the binding's stale-runtime stop queue of executions
	// fenced into recovery.
	StopJobs() turnexecution.StopJobs
	// RequireRetentionAvailable requires that the Session's owner can be
	// scheduled for Participant retention. A binding without Participant
	// retention has nothing that could block it.
	RequireRetentionAvailable(t *testing.T, session platformSession)
}

// platformSession is one provisioned Agent Session and the submission
// binding that admits requests into it.
type platformSession struct {
	ID       string
	Requests turnexecution.TurnRequests
}

type platformHarnessFactory func(t *testing.T) platformHarness

func platformRequest(session platformSession, id, task string) turnexecution.TurnRequest {
	return turnexecution.TurnRequest{
		ID: id, SessionID: session.ID, Intent: json.RawMessage(fmt.Sprintf(`{"task":%q,"inputs":["a","b"]}`, task)),
		Capabilities: []string{"counter_increment"}, Route: conformanceRoute,
	}
}

func submitPlatform(t *testing.T, session platformSession, request turnexecution.TurnRequest) turnexecution.TurnAcceptance {
	t.Helper()
	acceptance, err := session.Requests.Submit(context.Background(), request)
	if err != nil {
		t.Fatalf("Submit(%s) error = %v", request.ID, err)
	}
	if acceptance.RequestID != request.ID || acceptance.AgentTurnID == "" {
		t.Fatalf("Submit(%s) = %#v, want the request's admitted Turn", request.ID, acceptance)
	}
	return acceptance
}

func claimWithLease(t *testing.T, harness platformHarness, owner string, lease time.Duration, limit int) (turnexecution.Turn, bool) {
	t.Helper()
	turn, claimed, err := harness.Claim(context.Background(), owner, lease, limit)
	if err != nil {
		t.Fatalf("Claim(%s) error = %v", owner, err)
	}
	return turn, claimed
}

func claimPlatform(t *testing.T, harness platformHarness, owner string, limit int) turnexecution.Turn {
	t.Helper()
	turn, claimed := claimWithLease(t, harness, owner, time.Minute, limit)
	if !claimed {
		t.Fatalf("Claim(%s) found no runnable Turn", owner)
	}
	return turn
}

func requireNoClaim(t *testing.T, harness platformHarness, limit int, reason string) {
	t.Helper()
	if turn, claimed := claimWithLease(t, harness, "probe-"+uuid.NewString()[:8], time.Minute, limit); claimed {
		t.Fatalf("Claim() acquired Turn %s, want none: %s", turn.Authority().Key.AgentTurnID, reason)
	}
}

// requireSessionBusy requires that a new request identity is refused while
// the Session has an unfinished Turn; the refusal records nothing.
func requireSessionBusy(t *testing.T, session platformSession, request turnexecution.TurnRequest, reason string) {
	t.Helper()
	if acceptance, err := session.Requests.Submit(context.Background(), request); !errors.Is(err, turnexecution.ErrSessionBusy) {
		t.Fatalf("Submit(%s) while %s = (%#v, %v), want ErrSessionBusy", request.ID, reason, acceptance, err)
	}
}

// requireNextTurn submits a previously refused request once the Session is
// free and requires that it is accepted as new and is the next claim.
func requireNextTurn(t *testing.T, harness platformHarness, session platformSession, request turnexecution.TurnRequest) turnexecution.Turn {
	t.Helper()
	acceptance := submitPlatform(t, session, request)
	if acceptance.Existing {
		t.Fatalf("Submit(%s) after consumption = %#v, want a new request: the refusal recorded nothing", request.ID, acceptance)
	}
	turn := claimPlatform(t, harness, "worker-next", 8)
	if key := turn.Authority().Key; key.AgentTurnID != acceptance.AgentTurnID || key.AgentSessionID != session.ID {
		t.Fatalf("claim after consumption = %#v, want the next Turn %s", key, acceptance.AgentTurnID)
	}
	return turn
}

func cancelledTechnical() turnexecution.TechnicalResult {
	return turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorCancellation, PromptDiagnostic: "cancelled"}
}

func completedTechnical() turnexecution.TechnicalResult {
	return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}
}

func failedTechnical() turnexecution.TechnicalResult {
	return turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure, PromptDiagnostic: "prompt failed"}
}

// conformanceRuntimeCapabilities is the credential-free capability contract
// a ready Pi runtime reports when it binds its Session.
const conformanceRuntimeCapabilities = `{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`

// bindRuntime does what production launch does before any prompt: it
// reserves the Session's runtime identity and binds the ready runtime,
// which activates the Session. Mutation admission, its closure, and live
// result publication need that bound runtime. A replay is a no-op.
func bindRuntime(t *testing.T, turn turnexecution.Turn) {
	t.Helper()
	ctx := context.Background()
	bound, err := turn.Session(turn.Authority().Key)
	if err != nil {
		t.Fatalf("Session() error = %v", err)
	}
	reserved, err := bound.ReserveRuntime(ctx)
	if err != nil {
		t.Fatalf("ReserveRuntime() error = %v", err)
	}
	if _, err := bound.BindRuntime(ctx, agent.Ready{RuntimeSessionID: reserved.RuntimeSessionID, Capabilities: json.RawMessage(conformanceRuntimeCapabilities)}); err != nil {
		t.Fatalf("BindRuntime() error = %v", err)
	}
}

// finishPrompt runs the platform's live finalization barriers of one
// completed prompt on a bound runtime: admission opens, then closes with
// prompt evidence.
func finishPrompt(t *testing.T, turn turnexecution.Turn) {
	t.Helper()
	ctx := context.Background()
	bindRuntime(t, turn)
	if err := turn.OpenMutationAdmission(ctx); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, string(agent.Completed), ""); err != nil {
		t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
	}
}

func publishPlatform(t *testing.T, turn turnexecution.Turn) {
	t.Helper()
	finishPrompt(t, turn)
	if err := turn.PublishResult(context.Background(), completedTechnical()); err != nil {
		t.Fatalf("PublishResult() error = %v", err)
	}
}

func claimDelivery(t *testing.T, harness platformHarness, route turnexecution.ResultRoute, owner string, lease time.Duration) (turnexecution.ResultDelivery, bool) {
	t.Helper()
	delivery, claimed, err := harness.Deliveries().ClaimResult(context.Background(), route, owner, lease)
	if err != nil {
		t.Fatalf("ClaimResult(%s, %s) error = %v", route, owner, err)
	}
	return delivery, claimed
}

func requireDelivery(t *testing.T, harness platformHarness, route turnexecution.ResultRoute, owner string, lease time.Duration) turnexecution.ResultDelivery {
	t.Helper()
	delivery, claimed := claimDelivery(t, harness, route, owner, lease)
	if !claimed {
		t.Fatalf("ClaimResult(%s, %s) found no result-ready delivery", route, owner)
	}
	return delivery
}

func requireNoDelivery(t *testing.T, harness platformHarness, route turnexecution.ResultRoute, reason string) {
	t.Helper()
	if delivery, claimed := claimDelivery(t, harness, route, "probe-"+uuid.NewString()[:8], time.Minute); claimed {
		t.Fatalf("ClaimResult(%s) = %#v, want none: %s", route, delivery.Result(), reason)
	}
}

func consumeDelivery(t *testing.T, delivery turnexecution.ResultDelivery) {
	t.Helper()
	if err := delivery.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "receipt-" + delivery.Result().RequestID}); err != nil {
		t.Fatalf("Acknowledge(%s) error = %v", delivery.Result().RequestID, err)
	}
}

// awaitDelivery polls until a delivery of route is claimable by owner.
func awaitDelivery(t *testing.T, harness platformHarness, route turnexecution.ResultRoute, owner string) turnexecution.ResultDelivery {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if delivery, claimed := claimDelivery(t, harness, route, owner, time.Minute); claimed {
			return delivery
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no delivery of %s became claimable for %s", route, owner)
	return nil
}

func requireAuthorityLostError(t *testing.T, operation string, err error) {
	t.Helper()
	if !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("%s error = %v, want execution.ErrAuthorityLost", operation, err)
	}
}

func runTurnRequestConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()

	t.Run("idempotent acceptance", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "count")
		first := submitPlatform(t, session, request)
		if first.Existing {
			t.Fatalf("first Submit() = %#v, want a new request", first)
		}
		reformatted := request
		reformatted.Intent = json.RawMessage(`{ "inputs": [ "a", "b" ], "task": "count" }`)
		again := submitPlatform(t, session, reformatted)
		if !again.Existing || again.AgentTurnID != first.AgentTurnID {
			t.Fatalf("repeated Submit() = %#v, want existing request %#v", again, first)
		}
		turn := claimPlatform(t, harness, "worker-1", 8)
		key := turn.Authority().Key
		if key.AgentTurnID != first.AgentTurnID || key.AgentSessionID != session.ID {
			t.Fatalf("claimed execution = %#v, want Turn %s in Session %s", key, first.AgentTurnID, session.ID)
		}
		requireNoClaim(t, harness, 8, "the repeated submission admitted no second Turn")
	})

	t.Run("conflicting intent", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		other := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "count")
		first := submitPlatform(t, session, request)
		otherIntent := request
		otherIntent.Intent = json.RawMessage(`{"task":"count","inputs":["b","a"]}`)
		otherGrant := request
		otherGrant.Capabilities = []string{"counter_increment", "counter_read"}
		otherRoute := request
		otherRoute.Route = conformanceOtherRoute
		otherSession := request
		otherSession.SessionID = other.ID
		for name, conflicting := range map[string]struct {
			session platformSession
			request turnexecution.TurnRequest
		}{
			"intent": {session, otherIntent}, "capabilities": {session, otherGrant},
			"route": {session, otherRoute}, "session": {other, otherSession},
		} {
			if acceptance, err := conflicting.session.Requests.Submit(ctx, conflicting.request); !errors.Is(err, turnexecution.ErrTurnRequestConflict) {
				t.Errorf("Submit() with conflicting %s = (%#v, %v), want ErrTurnRequestConflict", name, acceptance, err)
			}
		}
		turn := claimPlatform(t, harness, "worker-1", 8)
		if turn.Authority().Key.AgentTurnID != first.AgentTurnID {
			t.Fatalf("claimed Turn %s, want the original request's %s", turn.Authority().Key.AgentTurnID, first.AgentTurnID)
		}
		requireNoClaim(t, harness, 8, "conflicting submissions admit nothing")
	})

	t.Run("rejected requests roll back", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		id := "request-" + uuid.NewString()
		unregistered := platformRequest(session, id, "count")
		unregistered.Route = conformanceUnknown
		if _, err := session.Requests.Submit(ctx, unregistered); !errors.Is(err, turnexecution.ErrResultRouteUnregistered) {
			t.Fatalf("Submit() with an unregistered route error = %v, want ErrResultRouteUnregistered", err)
		}
		unknownSession := platformRequest(session, id, "count")
		unknownSession.SessionID = uuid.NewString()
		notObject := platformRequest(session, id, "count")
		notObject.Intent = json.RawMessage(`"count"`)
		missingIdentity := platformRequest(session, "", "count")
		emptyRoute := platformRequest(session, id, "count")
		emptyRoute.Route = ""
		for name, invalid := range map[string]turnexecution.TurnRequest{
			"unknown Session": unknownSession, "non-object intent": notObject,
			"missing identity": missingIdentity, "missing route": emptyRoute,
		} {
			if _, err := session.Requests.Submit(ctx, invalid); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
				t.Errorf("Submit() with %s error = %v, want ErrTurnRequestInvalid", name, err)
			}
		}
		requireNoClaim(t, harness, 8, "rejected submissions admit nothing")
		accepted := submitPlatform(t, session, platformRequest(session, id, "count"))
		if accepted.Existing {
			t.Fatalf("Submit() after rejections = %#v, want a new request: rejection must not record the identity", accepted)
		}
	})

	t.Run("lost acknowledgments resolve to one request", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "count")
		const submitters = 8
		results := make(chan turnexecution.TurnAcceptance, submitters)
		errs := make(chan error, submitters)
		var wait sync.WaitGroup
		for range submitters {
			wait.Add(1)
			go func() {
				defer wait.Done()
				acceptance, err := session.Requests.Submit(ctx, request)
				if err != nil {
					errs <- err
					return
				}
				results <- acceptance
			}()
		}
		wait.Wait()
		close(results)
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent Submit() error = %v", err)
		}
		fresh, turns := 0, map[string]bool{}
		for acceptance := range results {
			turns[acceptance.AgentTurnID] = true
			if !acceptance.Existing {
				fresh++
			}
		}
		if fresh != 1 || len(turns) != 1 {
			t.Fatalf("concurrent submissions = %d new across Turns %v, want exactly one new request", fresh, turns)
		}
		claimPlatform(t, harness, "worker-1", 8)
		requireNoClaim(t, harness, 8, "replayed submissions admit one Turn")
	})

	t.Run("queued until the claim", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		next, cancelled, unasked := harness.NewSession(t), harness.NewSession(t), harness.NewSession(t)
		first := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count")).RequestID
		second := submitPlatform(t, next, platformRequest(next, "request-"+uuid.NewString(), "count")).RequestID
		third := submitPlatform(t, cancelled, platformRequest(cancelled, "request-"+uuid.NewString(), "count")).RequestID
		submitPlatform(t, unasked, platformRequest(unasked, "request-"+uuid.NewString(), "count"))
		requireQueued := func(when string, want ...string) {
			t.Helper()
			wanted := map[string]bool{}
			for _, id := range want {
				wanted[id] = true
			}
			queued, err := session.Requests.Queued(ctx, []string{first, second, third, "request-unknown"})
			if err != nil || !maps.Equal(queued, wanted) {
				t.Fatalf("Queued() %s = (%v, %v), want %v", when, queued, err, wanted)
			}
		}
		requireQueued("before a claim", first, second, third)
		if _, err := cancelled.Requests.Cancel(ctx, third); err != nil {
			t.Fatalf("Cancel(%s) error = %v", third, err)
		}
		requireQueued("after a cancellation", first, second)
		turn := claimPlatform(t, harness, "worker-1", 1)
		requireNoClaim(t, harness, 1, "one Turn executes at once")
		requireQueued("while the first Turn executes", second)
		publishPlatform(t, turn)
		requireQueued("once the result of the first Turn is published", second)
		if queued, err := session.Requests.Queued(ctx, nil); err != nil || len(queued) != 0 {
			t.Fatalf("Queued() of nothing = (%v, %v), want nothing", queued, err)
		}
	})
}

// runCancellationConformance specifies the section 6.5 cancellation request
// where it is observable through the ports: acceptance and its idempotence,
// a request cancelled before its claim, an executing Turn that keeps its
// authority to drain and publish, and a cancellation after publication. How
// an executing Turn's worker learns of the request is proved end to end by
// the 11.2 platform contract tests.
func runCancellationConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()

	cancel := func(t *testing.T, session platformSession, acceptance turnexecution.TurnAcceptance) {
		t.Helper()
		cancellation, err := session.Requests.Cancel(ctx, acceptance.RequestID)
		if err != nil || cancellation.RequestID != acceptance.RequestID || cancellation.AgentTurnID != acceptance.AgentTurnID {
			t.Fatalf("Cancel(%s) = (%#v, %v), want the request's accepted cancellation", acceptance.RequestID, cancellation, err)
		}
		if again, err := session.Requests.Cancel(ctx, acceptance.RequestID); err != nil || again != cancellation {
			t.Fatalf("repeated Cancel(%s) = (%#v, %v), want the same acceptance %#v", acceptance.RequestID, again, err, cancellation)
		}
	}

	t.Run("unknown request", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		if cancellation, err := session.Requests.Cancel(ctx, "request-"+uuid.NewString()); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
			t.Fatalf("Cancel() of an unknown request = (%#v, %v), want ErrTurnRequestInvalid", cancellation, err)
		}
	})

	t.Run("before claim", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "count")
		acceptance := submitPlatform(t, session, request)
		cancel(t, session, acceptance)
		requireNoClaim(t, harness, 8, "a request cancelled before its claim is never launched")
		delivery := awaitDelivery(t, harness, conformanceRoute, "consumer-1")
		result := delivery.Result()
		if result.RequestID != request.ID || result.AgentTurnID != acceptance.AgentTurnID || result.Route != conformanceRoute ||
			result.Technical.PromptResponse != nil || result.Technical.PromptError != turnexecution.PromptErrorCancellation {
			t.Fatalf("result of a request cancelled before its claim = %#v, want its cancelled ending", result)
		}
		if replay := submitPlatform(t, session, request); !replay.Existing || replay.AgentTurnID != acceptance.AgentTurnID {
			t.Fatalf("replayed Submit() of a cancelled request = %#v, want the existing request", replay)
		}
		next := platformRequest(session, "request-"+uuid.NewString(), "next")
		requireSessionBusy(t, session, next, "the cancelled result is pending consumption")
		consumeDelivery(t, delivery)
		cancel(t, session, acceptance)
		requireNoDelivery(t, harness, conformanceRoute, "cancellation after consumption publishes nothing")
		requireNextTurn(t, harness, session, next)
	})

	// Phase-one contract (TestCancellationBeforeTheTurnIsDescribedPublishesACancelledResultWithoutLaunch):
	// a Turn cancelled after its claim and before launch, on a first Turn's
	// Session that is still CREATING, publishes its cancelled result directly
	// under the lease fence, without binding a runtime or admitting anything.
	t.Run("before launch", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		acceptance := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		cancel(t, session, acceptance)
		if _, err := turn.Refresh(ctx, time.Minute); !errors.Is(err, turnexecution.ErrCancellationRequested) {
			t.Fatalf("Refresh() after Cancel() error = %v, want ErrCancellationRequested", err)
		}
		if err := turn.CloseMutationAdmission(ctx); err != nil {
			t.Fatalf("CloseMutationAdmission() of the unlaunched execution error = %v", err)
		}
		if err := turn.PublishResult(ctx, cancelledTechnical()); err != nil {
			t.Fatalf("PublishResult() of the unlaunched cancelled execution error = %v", err)
		}
		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		if result := delivery.Result(); result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptResponse != nil ||
			result.Technical.PromptError != turnexecution.PromptErrorCancellation {
			t.Fatalf("published result = %#v, want the cancelled ending without launch", result)
		}
		requireNoDelivery(t, harness, conformanceRoute, "an unlaunched cancelled execution publishes one result")
		consumeDelivery(t, delivery)
		requireNoClaim(t, harness, 8, "a cancelled Turn is never relaunched")
	})

	t.Run("while executing", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		acceptance := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		bindRuntime(t, turn)
		if err := turn.OpenMutationAdmission(ctx); err != nil {
			t.Fatalf("OpenMutationAdmission() error = %v", err)
		}
		cancel(t, session, acceptance)
		// Cancellation is a request, not a fence: the execution keeps its
		// authority to drain admitted mutations and publish.
		if err := turn.Validate(ctx); err != nil {
			t.Fatalf("Validate() after Cancel() error = %v, want authority kept for the drain", err)
		}
		// Refresh may surface the cancellation request, never lost authority.
		if _, err := turn.Refresh(ctx, time.Minute); errors.Is(err, execution.ErrAuthorityLost) {
			t.Fatalf("Refresh() after Cancel() error = %v, want authority kept for the drain", err)
		}
		if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorCancellation); err != nil {
			t.Fatalf("CloseMutationAdmissionWithPromptEvidence() after Cancel() error = %v", err)
		}
		if err := turn.PublishResult(ctx, cancelledTechnical()); err != nil {
			t.Fatalf("PublishResult() of the cancelled execution error = %v", err)
		}
		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		if result := delivery.Result(); result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptError != turnexecution.PromptErrorCancellation {
			t.Fatalf("published result = %#v, want the cancelled ending", result)
		}
		requireNoDelivery(t, harness, conformanceRoute, "a cancelled execution publishes one result")
		consumeDelivery(t, delivery)
	})

	t.Run("after publication", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		acceptance := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		publishPlatform(t, claimPlatform(t, harness, "worker-1", 8))
		published := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		digest := published.Result().Digest
		if err := published.Release(ctx, errors.New("consumer restarting"), 0); err != nil {
			t.Fatalf("Release() error = %v", err)
		}
		cancel(t, session, acceptance)
		delivery := awaitDelivery(t, harness, conformanceRoute, "consumer-2")
		result := delivery.Result()
		if result.AgentTurnID != acceptance.AgentTurnID || result.Digest != digest ||
			result.Technical.PromptResponse == nil || result.Technical.PromptError != "" {
			t.Fatalf("result after a late cancellation = %#v, want the unchanged published result", result)
		}
		consumeDelivery(t, delivery)
		cancel(t, session, acceptance)
		requireNoDelivery(t, harness, conformanceRoute, "cancellation after consumption publishes nothing")
	})
}

func runTurnExecutionConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()

	t.Run("exact authority", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		acceptance := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		authority := turn.Authority()
		key := authority.Key
		if key.AgentTurnID != acceptance.AgentTurnID || key.AgentSessionID != session.ID || key.AssignmentID == "" ||
			key.ExecutionEpoch <= 0 || key.RuntimeProfileName == "" || key.RuntimeProfileVersion == "" || authority.ControlRevision <= 0 {
			t.Fatalf("Authority() = %#v, want the complete exact execution identity", authority)
		}
		if err := turn.Validate(ctx); err != nil {
			t.Fatalf("Validate() error = %v", err)
		}
		ran := false
		if err := turn.WithFence(ctx, func(context.Context) error { ran = true; return nil }); err != nil || !ran {
			t.Fatalf("WithFence() = %v (ran %t)", err, ran)
		}
		if expiresAt, err := turn.Refresh(ctx, time.Minute); err != nil || !expiresAt.After(time.Now()) {
			t.Fatalf("Refresh() = (%s, %v), want a future expiry", expiresAt, err)
		}

		ledger := turn.Ledger()
		digest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		reservation, fresh, err := ledger.ReserveExecution(ctx, key, digest)
		if err != nil || !fresh || reservation.Key != key || reservation.Digest != digest {
			t.Fatalf("ReserveExecution() = (%#v, %t, %v), want a fresh reservation of the exact key", reservation, fresh, err)
		}
		if replay, fresh, err := ledger.ReserveExecution(ctx, key, digest); err != nil || fresh || replay.Key != key {
			t.Fatalf("replayed ReserveExecution() = (%#v, %t, %v), want the existing reservation", replay, fresh, err)
		}
		if _, _, err := ledger.ReserveExecution(ctx, key, "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"); !errors.Is(err, execution.ErrConflict) {
			t.Fatalf("conflicting ReserveExecution() error = %v, want execution.ErrConflict", err)
		}

		bound, err := turn.Session(key)
		if err != nil {
			t.Fatalf("Session() error = %v", err)
		}
		if bound.Authority() != authority {
			t.Fatalf("Session authority = %#v, want the execution's %#v", bound.Authority(), authority)
		}
		reserved, err := bound.ReserveRuntime(ctx)
		if err != nil || reserved.ID != session.ID || reserved.RuntimeSessionID == "" {
			t.Fatalf("ReserveRuntime() = (%#v, %v), want the Session's runtime identity", reserved, err)
		}
		if again, err := bound.ReserveRuntime(ctx); err != nil || again.RuntimeSessionID != reserved.RuntimeSessionID {
			t.Fatalf("replayed ReserveRuntime() = (%#v, %v), want the same runtime identity", again, err)
		}
		if err := bound.ValidatePromptFence(ctx, "another-runtime-session"); err == nil {
			t.Fatal("ValidatePromptFence() admitted another runtime Session identity")
		}
	})

	t.Run("single-writer exclusion", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		const claimers = 8
		acquired := make(chan string, claimers)
		errs := make(chan error, claimers)
		var wait sync.WaitGroup
		for index := range claimers {
			wait.Add(1)
			go func() {
				defer wait.Done()
				turn, claimed, err := harness.Claim(ctx, fmt.Sprintf("worker-%d", index), time.Minute, 8)
				if err != nil {
					errs <- err
				} else if claimed {
					acquired <- turn.Authority().Key.AgentTurnID
				}
			}()
		}
		wait.Wait()
		close(acquired)
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent Claim() error = %v", err)
		}
		if count := len(acquired); count != 1 {
			t.Fatalf("concurrent claims acquired %d executions, want exactly one writer", count)
		}
	})

	t.Run("Session serialization and pending-result exclusion", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		firstRequest := platformRequest(session, "request-"+uuid.NewString(), "first")
		first := submitPlatform(t, session, firstRequest)
		second := platformRequest(session, "request-"+uuid.NewString(), "second")
		// busy checks one point of the first Turn's life: a new identity is
		// refused, the existing one still replays, and a conflicting replay
		// is still a conflict.
		busy := func(reason string) {
			t.Helper()
			requireSessionBusy(t, session, second, reason)
			if replay := submitPlatform(t, session, firstRequest); !replay.Existing || replay.AgentTurnID != first.AgentTurnID {
				t.Fatalf("replayed Submit() while %s = %#v, want the existing request", reason, replay)
			}
			conflicting := firstRequest
			conflicting.Capabilities = []string{"counter_increment", "counter_read"}
			if _, err := session.Requests.Submit(ctx, conflicting); !errors.Is(err, turnexecution.ErrTurnRequestConflict) {
				t.Fatalf("conflicting Submit() while %s error = %v, want ErrTurnRequestConflict", reason, err)
			}
		}
		busy("the first Turn is accepted and not yet claimed")
		turn := claimPlatform(t, harness, "worker-1", 8)
		busy("the first Turn is executing")
		requireNoClaim(t, harness, 8, "the Session's first Turn is executing")
		publishPlatform(t, turn)
		busy("the first result is pending consumption")
		requireNoClaim(t, harness, 8, "the Session's first result is pending consumption")
		consumeDelivery(t, requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute))
		next := requireNextTurn(t, harness, session, second)
		if next.Authority().Key.ExecutionEpoch <= turn.Authority().Key.ExecutionEpoch {
			t.Fatalf("execution epochs = %d then %d, want a strictly newer epoch", turn.Authority().Key.ExecutionEpoch, next.Authority().Key.ExecutionEpoch)
		}
	})

	t.Run("capacity counts executing Turns, not pending results", func(t *testing.T) {
		harness := newHarness(t)
		for range 2 {
			session := harness.NewSession(t)
			submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		}
		first := claimPlatform(t, harness, "worker-1", 1)
		requireNoClaim(t, harness, 1, "the only execution slot is live")
		publishPlatform(t, first)
		second := claimPlatform(t, harness, "worker-2", 1)
		if second.Authority().Key.AgentTurnID == first.Authority().Key.AgentTurnID {
			t.Fatal("the published Turn was claimed again")
		}
	})

	t.Run("lease expiry revokes authority and capacity", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		other := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "expiring"))
		const lease = time.Minute
		turn, claimed := claimWithLease(t, harness, "worker-1", lease, 1)
		if !claimed {
			t.Fatal("Claim() found no runnable Turn")
		}
		bindRuntime(t, turn)
		if err := turn.OpenMutationAdmission(ctx); err != nil {
			t.Fatalf("OpenMutationAdmission() error = %v", err)
		}
		harness.PassTime(t, lease)
		requireAuthorityLostError(t, "expired Validate()", turn.Validate(ctx))
		_, err := turn.Refresh(ctx, time.Minute)
		requireAuthorityLostError(t, "expired Refresh()", err)
		ran := false
		requireAuthorityLostError(t, "expired WithFence()", turn.WithFence(ctx, func(context.Context) error { ran = true; return nil }))
		if ran {
			t.Fatal("WithFence() ran its operation without authority")
		}
		requireAuthorityLostError(t, "expired CloseMutationAdmission()", turn.CloseMutationAdmission(ctx))
		if err := turn.PublishResult(ctx, completedTechnical()); err == nil {
			t.Fatal("an expired execution published its result")
		}
		requireNoDelivery(t, harness, conformanceRoute, "an expired execution cannot publish")
		// An expired execution holds no execution capacity.
		submitPlatform(t, other, platformRequest(other, "request-"+uuid.NewString(), "other"))
		next := claimPlatform(t, harness, "worker-2", 1)
		if next.Authority().Key.AgentSessionID != other.ID {
			t.Fatalf("claim after expiry = %#v, want the other Session's Turn", next.Authority().Key)
		}
	})

	// The invariant is no mutation admission and no prompt evidence before a
	// runtime is bound. A claimed first Turn's Session is still CREATING:
	// it may not open admission or close it with prompt evidence, because
	// no prompt can have run, but it may still finalize without launch, as a
	// pre-launch cancelled, failed, or prerequisite-conflict execution does.
	// Only a subscription failure found before launch is early-prerequisite
	// evidence rather than prompt evidence, and only while admission is
	// still unclosed: after a plain close the ending is already decided.
	t.Run("mutation admission needs a bound runtime", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		if err := turn.OpenMutationAdmission(ctx); err == nil {
			t.Fatal("OpenMutationAdmission() succeeded before a runtime was bound")
		}
		for _, stopReason := range []string{string(agent.Completed), "limit_reached", string(agent.Aborted)} {
			if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, stopReason, ""); err == nil {
				t.Fatalf("CloseMutationAdmissionWithPromptEvidence(%q) succeeded before a runtime was bound", stopReason)
			}
		}
		for _, class := range []turnexecution.PromptErrorClassification{
			turnexecution.PromptErrorFailure, turnexecution.PromptErrorDeadline,
			turnexecution.PromptErrorCancellation, turnexecution.PromptErrorInvalidResponse,
		} {
			if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", class); err == nil {
				t.Fatalf("CloseMutationAdmissionWithPromptEvidence(%s) succeeded before a runtime was bound: only a subscription failure is early-prerequisite evidence", class)
			}
		}
		requireNoDelivery(t, harness, conformanceRoute, "refused admission publishes nothing")
		if err := turn.Validate(ctx); err != nil {
			t.Fatalf("Validate() after refused admission error = %v, want authority kept", err)
		}
		// Pre-launch finalization stays allowed under the lease fence.
		if err := turn.CloseMutationAdmission(ctx); err != nil {
			t.Fatalf("pre-launch CloseMutationAdmission() error = %v, want it allowed under the lease fence", err)
		}
		if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorSubscriptionQuota); err == nil {
			t.Fatal("early-prerequisite CloseMutationAdmissionWithPromptEvidence() after a plain close succeeded: the pre-launch ending was already decided")
		}
		if err := turn.Validate(ctx); err != nil {
			t.Fatalf("Validate() after the refused early-prerequisite close error = %v, want authority kept", err)
		}
		if err := turn.PublishResult(ctx, turnexecution.TechnicalResult{PrerequisiteConflict: true}); err != nil {
			t.Fatalf("pre-launch PublishResult() error = %v, want it allowed under the lease fence", err)
		}
		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		if result := delivery.Result(); !result.Technical.PrerequisiteConflict || result.Technical.PromptResponse != nil {
			t.Fatalf("published result = %#v, want the pre-launch prerequisite conflict", result.Technical)
		}
	})

	// Early-prerequisite evidence replays only identically, as all prompt
	// evidence does: a lost acknowledgment repeats the same close, and a
	// different classification of the same Turn is a conflict.
	t.Run("early-prerequisite evidence replays only identically", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorSubscriptionQuota); err != nil {
			t.Fatalf("early-prerequisite CloseMutationAdmissionWithPromptEvidence() error = %v", err)
		}
		if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorSubscriptionQuota); err != nil {
			t.Fatalf("replayed early-prerequisite CloseMutationAdmissionWithPromptEvidence() error = %v, want the same close", err)
		}
		for _, class := range []turnexecution.PromptErrorClassification{
			turnexecution.PromptErrorSubscriptionAuth, turnexecution.PromptErrorSubscriptionConfiguration,
		} {
			if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", class); err == nil {
				t.Fatalf("conflicting early-prerequisite CloseMutationAdmissionWithPromptEvidence(%s) succeeded after SUBSCRIPTION_QUOTA was recorded", class)
			}
		}
		if err := turn.Validate(ctx); err != nil {
			t.Fatalf("Validate() after the refused conflicting close error = %v, want authority kept", err)
		}
		technical := turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorSubscriptionQuota, PromptDiagnostic: "subscription quota exhausted"}
		if err := turn.PublishResult(ctx, technical); err != nil {
			t.Fatalf("PublishResult() of the early-prerequisite ending error = %v", err)
		}
		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		if result := delivery.Result(); result.Technical.PromptError != turnexecution.PromptErrorSubscriptionQuota || result.Technical.Recovery != nil {
			t.Fatalf("published result = %#v, want the recorded SUBSCRIPTION_QUOTA ending", result.Technical)
		}
	})

	t.Run("pre-launch finalization keeps the lease fence", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "expiring"))
		const lease = time.Minute
		turn, claimed := claimWithLease(t, harness, "worker-1", lease, 1)
		if !claimed {
			t.Fatal("Claim() found no runnable Turn")
		}
		harness.PassTime(t, lease)
		requireAuthorityLostError(t, "expired pre-launch CloseMutationAdmission()", turn.CloseMutationAdmission(ctx))
		if err := turn.PublishResult(ctx, turnexecution.TechnicalResult{PrerequisiteConflict: true}); err == nil {
			t.Fatal("an expired pre-launch execution published its result")
		}
		requireNoDelivery(t, harness, conformanceRoute, "an expired pre-launch execution cannot publish")
	})

	// A pre-launch ending whose runtime stop stays unconfirmed hands its
	// Turn to fenced recovery live, under the same full lease fence as its
	// other finalization steps, while its first Session is still CREATING:
	// recovery starts at once instead of after the lease expires. The live
	// handoff revokes the execution's authority, publishes nothing, and keeps
	// the Session's unfinished Turn exclusive.
	t.Run("pre-launch recovery handoff under the live lease", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		if err := turn.CloseMutationAdmission(ctx); err != nil {
			t.Fatalf("pre-launch CloseMutationAdmission() error = %v", err)
		}
		if err := turn.BeginRecovery(ctx); err != nil {
			t.Fatalf("pre-launch BeginRecovery() under the live lease error = %v, want the live recovery handoff", err)
		}
		requireAuthorityLostError(t, "Validate() after the recovery handoff", turn.Validate(ctx))
		if err := turn.PublishResult(ctx, failedTechnical()); err == nil {
			t.Fatal("an execution handed to recovery published its live result")
		}
		requireNoDelivery(t, harness, conformanceRoute, "recovery owns the Turn and has not stopped it")
		requireNoClaim(t, harness, 8, "a Turn handed to recovery is never claimed again")
		requireSessionBusy(t, session, platformRequest(session, "request-"+uuid.NewString(), "next"), "its Turn is in recovery")
	})

	t.Run("pre-launch recovery handoff keeps the lease fence", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "expiring"))
		const lease = time.Minute
		turn, claimed := claimWithLease(t, harness, "worker-1", lease, 1)
		if !claimed {
			t.Fatal("Claim() found no runnable Turn")
		}
		if err := turn.CloseMutationAdmission(ctx); err != nil {
			t.Fatalf("pre-launch CloseMutationAdmission() error = %v", err)
		}
		harness.PassTime(t, lease)
		requireAuthorityLostError(t, "expired pre-launch BeginRecovery()", turn.BeginRecovery(ctx))
		requireNoDelivery(t, harness, conformanceRoute, "a refused recovery handoff publishes nothing")
	})

	t.Run("publication barriers roll back", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		bindRuntime(t, turn)
		if err := turn.PublishResult(ctx, completedTechnical()); err == nil {
			t.Fatal("PublishResult() before mutation admission closed succeeded")
		}
		if err := turn.OpenMutationAdmission(ctx); err != nil {
			t.Fatalf("OpenMutationAdmission() error = %v", err)
		}
		if err := turn.PublishResult(ctx, completedTechnical()); err == nil {
			t.Fatal("PublishResult() while mutation admission is open succeeded")
		}
		if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, string(agent.Completed), ""); err != nil {
			t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
		}
		if err := turn.PublishResult(ctx, turnexecution.TechnicalResult{}); err == nil {
			t.Fatal("PublishResult() of a result without an ending succeeded")
		}
		// The failed publications left no checkpoint or delivery and kept
		// the execution's authority.
		requireNoDelivery(t, harness, conformanceRoute, "failed publications commit nothing")
		if err := turn.Validate(ctx); err != nil {
			t.Fatalf("Validate() after failed publications error = %v, want authority kept", err)
		}
		if err := turn.PublishResult(ctx, completedTechnical()); err != nil {
			t.Fatalf("PublishResult() error = %v", err)
		}
		requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
	})

	t.Run("publication transfers ownership", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "count")
		acceptance := submitPlatform(t, session, request)
		turn := claimPlatform(t, harness, "worker-1", 8)
		publishPlatform(t, turn)

		// A lost publication acknowledgment is replayed by the same execution.
		if err := turn.PublishResult(ctx, completedTechnical()); err != nil {
			t.Fatalf("replayed PublishResult() error = %v, want the same checkpoint", err)
		}
		if err := turn.PublishResult(ctx, failedTechnical()); !errors.Is(err, turnexecution.ErrResultConflict) {
			t.Fatalf("conflicting PublishResult() error = %v, want ErrResultConflict", err)
		}
		requireAuthorityLostError(t, "published Validate()", turn.Validate(ctx))
		_, err := turn.Refresh(ctx, time.Minute)
		requireAuthorityLostError(t, "published Refresh()", err)
		requireAuthorityLostError(t, "published OpenMutationAdmission()", turn.OpenMutationAdmission(ctx))

		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		result := delivery.Result()
		if result.RequestID != request.ID || result.AgentTurnID != acceptance.AgentTurnID ||
			result.ExecutionEpoch != turn.Authority().Key.ExecutionEpoch || result.Route != conformanceRoute || result.Digest == "" {
			t.Fatalf("published result = %#v, want the exact request, Turn/epoch, route, and digest", result)
		}
		if response := result.Technical.PromptResponse; response == nil || !response.Admitted || response.Status != agent.Completed || result.Technical.PromptError != "" {
			t.Fatalf("published technical result = %#v, want the completed prompt", result.Technical)
		}
		requireNoDelivery(t, harness, conformanceRoute, "the replayed publication created no second delivery")
	})
}

func runResultDeliveryConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()

	// publishOn submits, executes, and publishes one request on route.
	publishOn := func(t *testing.T, harness platformHarness, session platformSession, route turnexecution.ResultRoute) turnexecution.TurnAcceptance {
		t.Helper()
		request := platformRequest(session, "request-"+uuid.NewString(), string(route))
		request.Route = route
		acceptance := submitPlatform(t, session, request)
		turn := claimPlatform(t, harness, "worker-"+uuid.NewString()[:8], 8)
		if turn.Authority().Key.AgentTurnID != acceptance.AgentTurnID {
			t.Fatalf("claimed Turn %s, want %s", turn.Authority().Key.AgentTurnID, acceptance.AgentTurnID)
		}
		publishPlatform(t, turn)
		return acceptance
	}

	// The delivery that has been available longest is claimed first (V11
	// nit pass, integrity N5): a delivery released for an immediate retry
	// goes behind one that waited, so it never starves another.
	t.Run("oldest available first", func(t *testing.T) {
		harness := newHarness(t)
		first := publishOn(t, harness, harness.NewSession(t), conformanceRoute)
		second := publishOn(t, harness, harness.NewSession(t), conformanceRoute)
		for round, want := range []turnexecution.TurnAcceptance{first, second, first, second} {
			delivery := requireDelivery(t, harness, conformanceRoute, "consumer-"+uuid.NewString()[:8], time.Minute)
			if delivery.Result().AgentTurnID != want.AgentTurnID {
				t.Fatalf("claim %d = the result of %s, want %s's, available longest", round+1, delivery.Result().AgentTurnID, want.AgentTurnID)
			}
			if err := delivery.Release(ctx, errors.New("the consumer's database is unavailable"), 0); err != nil {
				t.Fatalf("Release() error = %v", err)
			}
		}
	})

	t.Run("route binding", func(t *testing.T) {
		harness := newHarness(t)
		first := publishOn(t, harness, harness.NewSession(t), conformanceOtherRoute)
		second := publishOn(t, harness, harness.NewSession(t), conformanceRoute)
		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		if delivery.Result().AgentTurnID != second.AgentTurnID || delivery.Result().Route != conformanceRoute {
			t.Fatalf("delivery of %s = %#v, want only its own route's result", conformanceRoute, delivery.Result())
		}
		requireNoDelivery(t, harness, conformanceRoute, "the other result is bound to another route")
		other := requireDelivery(t, harness, conformanceOtherRoute, "consumer-2", time.Minute)
		if other.Result().AgentTurnID != first.AgentTurnID || other.Result().Route != conformanceOtherRoute {
			t.Fatalf("delivery of %s = %#v", conformanceOtherRoute, other.Result())
		}
		if _, _, err := harness.Deliveries().ClaimResult(ctx, conformanceUnknown, "consumer-3", time.Minute); !errors.Is(err, turnexecution.ErrResultRouteUnregistered) {
			t.Fatalf("ClaimResult() of an unregistered route error = %v, want ErrResultRouteUnregistered", err)
		}
	})

	t.Run("delivery ownership", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		publishOn(t, harness, session, conformanceRoute)
		const lease = time.Minute
		lost := requireDelivery(t, harness, conformanceRoute, "consumer-1", lease)
		requireNoDelivery(t, harness, conformanceRoute, "the delivery is leased")
		if err := lost.Heartbeat(ctx, lease); err != nil {
			t.Fatalf("Heartbeat() error = %v", err)
		}
		harness.PassTime(t, lease)
		requireAuthorityLostError(t, "expired Heartbeat()", lost.Heartbeat(ctx, lease))
		requireAuthorityLostError(t, "expired Acknowledge()", lost.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "expired"}))
		recovered := awaitDelivery(t, harness, conformanceRoute, "consumer-2")
		if recovered.Result().AgentTurnID != lost.Result().AgentTurnID || recovered.Result().Digest != lost.Result().Digest {
			t.Fatalf("reclaimed delivery = %#v, want the same immutable result", recovered.Result())
		}
		requireAuthorityLostError(t, "stale Heartbeat()", lost.Heartbeat(ctx, lease))
		requireAuthorityLostError(t, "stale Acknowledge()", lost.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "stale"}))
		consumeDelivery(t, recovered)
	})

	t.Run("duplicate consumers", func(t *testing.T) {
		harness := newHarness(t)
		publishOn(t, harness, harness.NewSession(t), conformanceRoute)
		const consumers = 8
		claimed := make(chan string, consumers)
		errs := make(chan error, consumers)
		var wait sync.WaitGroup
		for index := range consumers {
			wait.Add(1)
			go func() {
				defer wait.Done()
				delivery, ok, err := harness.Deliveries().ClaimResult(ctx, conformanceRoute, fmt.Sprintf("consumer-%d", index), time.Minute)
				if err != nil {
					errs <- err
				} else if ok {
					claimed <- delivery.Result().AgentTurnID
				}
			}()
		}
		wait.Wait()
		close(claimed)
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent ClaimResult() error = %v", err)
		}
		if count := len(claimed); count != 1 {
			t.Fatalf("concurrent consumers claimed %d deliveries, want exactly one owner", count)
		}
	})

	t.Run("failed attempt keeps the result pending", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		published := publishOn(t, harness, session, conformanceRoute)
		next := platformRequest(session, "request-"+uuid.NewString(), "next")
		failed := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		if err := failed.Release(ctx, errors.New("evidence temporarily unavailable"), 0); err != nil {
			t.Fatalf("Release() error = %v", err)
		}
		requireAuthorityLostError(t, "released Acknowledge()", failed.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "after-release"}))
		requireSessionBusy(t, session, next, "a released delivery is not consumed")
		requireNoClaim(t, harness, 8, "a released delivery is not consumed")
		retried := awaitDelivery(t, harness, conformanceRoute, "consumer-2")
		if retried.Result().AgentTurnID != published.AgentTurnID {
			t.Fatalf("retried delivery = %#v, want the released result", retried.Result())
		}
		consumeDelivery(t, retried)
		requireNextTurn(t, harness, session, next)
	})

	t.Run("consumption acknowledgment", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		publishOn(t, harness, session, conformanceRoute)
		next := platformRequest(session, "request-"+uuid.NewString(), "next")
		delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
		receipt := turnexecution.ConsumptionReceipt{ID: "receipt-" + delivery.Result().RequestID}
		requireSessionBusy(t, session, next, "the result is pending until its consumption commits")
		if err := delivery.Acknowledge(ctx, receipt); err != nil {
			t.Fatalf("Acknowledge() error = %v", err)
		}
		// A lost consumption acknowledgment is replayed by the same consumer.
		if err := delivery.Acknowledge(ctx, receipt); err != nil {
			t.Fatalf("replayed Acknowledge() error = %v, want the recorded receipt", err)
		}
		if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "another-receipt"}); !errors.Is(err, turnexecution.ErrResultConflict) {
			t.Fatalf("conflicting Acknowledge() error = %v, want ErrResultConflict", err)
		}
		requireNoDelivery(t, harness, conformanceRoute, "a consumed result is never delivered again")
		requireNextTurn(t, harness, session, next)
	})

	t.Run("stale consumption commit rolls back", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		publishOn(t, harness, session, conformanceRoute)
		next := platformRequest(session, "request-"+uuid.NewString(), "next")
		const lease = time.Minute
		stale := requireDelivery(t, harness, conformanceRoute, "consumer-1", lease)
		harness.PassTime(t, lease)
		current := awaitDelivery(t, harness, conformanceRoute, "consumer-2")
		requireAuthorityLostError(t, "stale Acknowledge()", stale.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "stale"}))
		requireSessionBusy(t, session, next, "the stale consumer's acknowledgment committed nothing")
		consumeDelivery(t, current)
		requireNextTurn(t, harness, session, next)
	})
}

// memoryPlatformHarness binds the conformance suites to the memory bindings.
type memoryPlatformHarness struct {
	platform     *memory.Platform
	applications *inertApplications
	clock        *advancedClock
}

// advancedClock is the wall clock plus the time that a test let pass.
type advancedClock struct{ passed atomic.Int64 }

func (clock *advancedClock) Now() time.Time {
	return time.Now().Add(time.Duration(clock.passed.Load()))
}

func (harness *memoryPlatformHarness) PassTime(_ *testing.T, elapsed time.Duration) {
	harness.clock.passed.Add(int64(elapsed))
}

func newMemoryPlatformHarness(t *testing.T) platformHarness {
	t.Helper()
	applications, clock := &inertApplications{}, &advancedClock{}
	platform, err := memory.New(memory.Config{
		Routes:       []turnexecution.ResultRoute{conformanceRoute, conformanceOtherRoute},
		Applications: applications,
		Now:          clock.Now,
	})
	if err != nil {
		t.Fatalf("memory.New() error = %v", err)
	}
	return &memoryPlatformHarness{platform: platform, applications: applications, clock: clock}
}

func (harness *memoryPlatformHarness) NewSession(t *testing.T) platformSession {
	t.Helper()
	return harness.NewSessionOf(t, uuid.NewString())
}

func (harness *memoryPlatformHarness) NewSessionOf(t *testing.T, owner string) platformSession {
	t.Helper()
	sessionID := uuid.NewString()
	if err := harness.platform.ProvisionSession(memory.Session{
		WorkItem: owner, ParticipantID: uuid.NewString(), SessionID: sessionID,
		Runtime: runtimeprofile.Binding{Name: "pi-rpc", Version: "v2", ContentSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Image: "sha256:conformance"},
	}); err != nil {
		t.Fatalf("ProvisionSession() error = %v", err)
	}
	return platformSession{ID: sessionID, Requests: harness.platform}
}

func (harness *memoryPlatformHarness) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Turn, bool, error) {
	claim, acquired, err := harness.platform.Claim(ctx, owner, leaseDuration, limit)
	return claim.Turn, acquired, err
}

func (harness *memoryPlatformHarness) ClaimBound(t *testing.T) boundExecution {
	t.Helper()
	turn := claimPlatform(t, harness, "bound-worker", 8)
	return boundExecution{Turn: turn, ledger: harness.applications.last.Ledger, ports: harness.applications.last.Ports}
}

func (harness *memoryPlatformHarness) Deliveries() turnexecution.ResultDeliveries {
	return harness.platform
}

func (harness *memoryPlatformHarness) Expired() turnexecution.ExpiredExecutions {
	return harness.platform
}

func (harness *memoryPlatformHarness) StopJobs() turnexecution.StopJobs {
	return harness.platform
}

// RequireRetentionAvailable has nothing to check: the memory binding has no
// Participant retention.
func (*memoryPlatformHarness) RequireRetentionAvailable(*testing.T, platformSession) {}

// inertApplications binds an application that conformance never launches, and
// keeps the last execution it was bound to.
type inertApplications struct {
	mutex sync.Mutex
	last  memory.Execution
}

func (applications *inertApplications) Bind(bound memory.Execution) (turnexecution.TurnApplication, error) {
	applications.mutex.Lock()
	defer applications.mutex.Unlock()
	applications.last = bound
	return inertApplication{}, nil
}

type inertApplication struct{ turnexecution.TurnApplication }

func TestMemoryTurnRequestConformance(t *testing.T) {
	t.Parallel()
	runTurnRequestConformance(t, newMemoryPlatformHarness)
}

func TestMemoryCancellationConformance(t *testing.T) {
	t.Parallel()
	runCancellationConformance(t, newMemoryPlatformHarness)
}

func TestMemoryTurnExecutionConformance(t *testing.T) {
	t.Parallel()
	runTurnExecutionConformance(t, newMemoryPlatformHarness)
}

func TestMemoryResultDeliveryConformance(t *testing.T) {
	t.Parallel()
	runResultDeliveryConformance(t, newMemoryPlatformHarness)
}
