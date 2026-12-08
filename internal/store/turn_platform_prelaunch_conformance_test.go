package store_test

// Pre-launch finalization through the real execution worker, on both
// platform bindings (the memory binding here, in the default unit gate, and
// PostgreSQL in turn_platform_conformance_integration_test.go).
//
// The phase-one contract
// (internal/turnexecution TestCancellationBeforeTheTurnIsDescribedPublishesACancelledResultWithoutLaunch
// and the prerequisite and launch failure cases of execution_worker_test.go)
// is that a Turn ending before any runtime is bound still finalizes live:
// the worker's finalize path closes mutation admission, inspects the
// execution's unsettled mutations, and publishes the technical result under
// the execution's own lease. On a first Turn the Session is still CREATING
// through all of it. The result is delivered at once, without waiting for
// the lease to expire into recovery, the Turn is never claimed again, and
// the Session admits the next request once the result is consumed.
//
// A subscription failure before launch is a pre-launch ending too: an
// entitled Turn whose subscription admission check reports exhausted quota
// or failed authentication, or whose launch fails on unsupported provider
// configuration before its runtime is bound, publishes its live result with
// the SUBSCRIPTION_* classification. That classification is
// early-prerequisite evidence, not a claim that a prompt ran, so closing
// admission with it stays allowed on a CREATING Session under the full lease
// fence, and the classification is never lost to lease-expiry recovery.
//
// The cases run turnexecution.ExecutionWorker.ProcessNext over the binding's
// production execution claim (platformHarness.Claim), never the finalization
// barriers directly, so every call finalize makes reaches the binding.

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestMemoryPreLaunchFinalizationConformance(t *testing.T) {
	runPreLaunchFinalizationConformance(t, newMemoryPlatformHarness)
}

func runPreLaunchFinalizationConformance(t *testing.T, newHarness platformHarnessFactory) {
	for _, tc := range []struct {
		name string
		// cancel requests cancellation right after the claim, before the
		// worker's first lease refresh.
		cancel bool
		// prerequisites is the application's prerequisite failure.
		prerequisites error
		// entitled marks the Turn provider-auth entitled, so the worker
		// checks its subscription admission before any prerequisite;
		// subscription is that check's result.
		entitled     bool
		subscription error
		// launchErr is the launch failure; nil means a generic failure.
		launchErr error
		// reserve makes the failing launch reserve the Session's runtime
		// identity before it fails, as a production launch that fails
		// before its runtime is ready does.
		reserve bool
		// launches is the number of launch attempts the case makes.
		launches int32
		want     turnexecution.TechnicalResult
	}{
		{
			name: "cancelled after claim before launch", cancel: true,
			want: turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorCancellation},
		},
		{
			name: "prerequisite failure", prerequisites: errors.New("repository prerequisite unavailable"),
			want: turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure},
		},
		{
			name: "prerequisite conflict", prerequisites: turnexecution.ErrPrerequisiteConflict,
			want: turnexecution.TechnicalResult{PrerequisiteConflict: true},
		},
		{
			name: "launch failure before runtime reservation", launches: 1,
			want: turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure},
		},
		{
			name: "launch failure after runtime reservation", reserve: true, launches: 1,
			want: turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure},
		},
		{
			name: "subscription quota before launch", entitled: true, subscription: providerauth.ErrQuota,
			want: turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorSubscriptionQuota},
		},
		{
			name: "subscription authentication before launch", entitled: true, subscription: providerauth.ErrAuthentication,
			want: turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorSubscriptionAuth},
		},
		{
			name: "provider configuration launch failure before runtime reservation", entitled: true, launches: 1,
			launchErr: fmt.Errorf("start the Runtime Process: %w", providerauth.ErrConfiguration),
			want:      turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorSubscriptionConfiguration},
		},
		{
			name: "provider configuration launch failure after runtime reservation", entitled: true, reserve: true, launches: 1,
			launchErr: fmt.Errorf("start the Runtime Process: %w", providerauth.ErrConfiguration),
			want:      turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorSubscriptionConfiguration},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newHarness(t)
			session := harness.NewSession(t)
			request := platformRequest(session, "request-"+uuid.NewString(), "count")
			acceptance := submitPlatform(t, session, request)
			turns := preLaunchTurns{harness: harness, application: preLaunchApplication{prerequisites: tc.prerequisites, entitled: tc.entitled}}
			if tc.cancel {
				turns.afterClaim = func() {
					if _, err := session.Requests.Cancel(context.Background(), request.ID); err != nil {
						t.Errorf("Cancel() error = %v", err)
					}
				}
			}
			launcher := &preLaunchLauncher{reserve: tc.reserve, err: tc.launchErr}
			var subscription turnexecution.SubscriptionAccess
			gate := &preLaunchSubscription{err: tc.subscription}
			if tc.entitled {
				subscription = gate
			}
			// The lease outlives the case: a result that is delivered was
			// published live, never recovered after the lease expired.
			worker, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
				Turns: turns, Launcher: launcher, Workspace: preLaunchWorkspace{}, Subscription: subscription,
			}, turnexecution.ExecutionWorkerConfig{
				ClaimOwner: "pre-launch-worker", LeaseDuration: time.Minute, HeartbeatInterval: 100 * time.Millisecond,
				IdlePollInterval: time.Millisecond, TurnTimeout: 30 * time.Second, CleanupTimeout: time.Second,
				ConcurrencyLimit: 1, ProviderCredentialJSON: []byte(`{"token":"provider"}`),
			})
			if err != nil {
				t.Fatal(err)
			}

			processed, processErr := processWithin(t, worker, 30*time.Second)
			if !processed {
				t.Fatalf("ProcessNext() claimed nothing: %v", processErr)
			}
			if errors.Is(processErr, execution.ErrAuthorityLost) {
				t.Fatalf("ProcessNext() error = %v: pre-launch finalization lost its authority under the live lease and left the Turn to lease-expiry recovery", processErr)
			}
			if launches := launcher.calls.Load(); launches != tc.launches {
				t.Fatalf("launch attempts = %d, want %d", launches, tc.launches)
			}
			wantChecks := int32(0)
			if tc.entitled {
				wantChecks = 1
			}
			if checks := gate.checks.Load(); checks != wantChecks {
				t.Fatalf("subscription admission checks = %d, want %d", checks, wantChecks)
			}
			if reports := gate.reports.Load(); reports != 0 {
				t.Fatalf("subscription failure reports = %d, want none: no prompt ran", reports)
			}
			delivery, delivered := claimDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
			if !delivered {
				t.Fatalf("no result was delivered after ProcessNext() returned %v: pre-launch finalization did not publish the live result", processErr)
			}
			result := delivery.Result()
			technical := result.Technical
			if result.AgentTurnID != acceptance.AgentTurnID || result.RequestID != request.ID || technical.PromptResponse != nil ||
				technical.PromptError != tc.want.PromptError || technical.PrerequisiteConflict != tc.want.PrerequisiteConflict ||
				technical.Recovery != nil {
				t.Fatalf("delivered result = %#v, want the live pre-launch ending %#v of Turn %s", result, tc.want, acceptance.AgentTurnID)
			}
			requireNoDelivery(t, harness, conformanceRoute, "a pre-launch ending publishes one result")
			consumeDelivery(t, delivery)
			requireNoClaim(t, harness, 8, "a finalized pre-launch Turn is never relaunched or recovered")
			requireNextTurn(t, harness, session, platformRequest(session, "request-"+uuid.NewString(), "next"))
		})
	}
}

// processWithin runs one ProcessNext and fails the test if it does not
// return in time; finalization that waits for recovery never returns while
// its heartbeat keeps the lease.
func processWithin(t *testing.T, worker *turnexecution.ExecutionWorker, limit time.Duration) (bool, error) {
	t.Helper()
	type outcome struct {
		processed bool
		err       error
	}
	done := make(chan outcome, 1)
	go func() {
		processed, err := worker.ProcessNext(context.Background())
		done <- outcome{processed, err}
	}()
	select {
	case result := <-done:
		return result.processed, result.err
	case <-time.After(limit):
		t.Fatalf("ProcessNext() did not return within %s: pre-launch finalization never published", limit)
		return false, nil
	}
}

// preLaunchTurns claims through the binding's production execution claim and
// binds every claimed execution to the case's application, as a coordinator
// binds its trusted hooks.
type preLaunchTurns struct {
	harness     platformHarness
	application turnexecution.TurnApplication
	afterClaim  func()
}

func (turns preLaunchTurns) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Claim, bool, error) {
	turn, claimed, err := turns.harness.Claim(ctx, owner, leaseDuration, limit)
	if err != nil || !claimed {
		return turnexecution.Claim{}, claimed, err
	}
	if turns.afterClaim != nil {
		turns.afterClaim()
	}
	return turnexecution.Claim{Turn: turn, Application: turns.application}, true, nil
}

// preLaunchApplication describes the Turn and then fails its prerequisites,
// or passes them to a launch that fails. It reads its description as a
// durable binding does: a cancelled context fails the read.
type preLaunchApplication struct {
	prerequisites error
	// entitled is the Turn's provider-auth entitlement.
	entitled bool
}

func (application preLaunchApplication) Describe(ctx context.Context) (turnexecution.Description, error) {
	if err := ctx.Err(); err != nil {
		return turnexecution.Description{}, err
	}
	return turnexecution.Description{Role: "conformance-participant", ProviderAuthEntitled: application.entitled}, nil
}

func (application preLaunchApplication) Prerequisites(context.Context, func(string)) (turnexecution.Repository, error) {
	return turnexecution.Repository{}, application.prerequisites
}

func (preLaunchApplication) Launch(context.Context) (turnexecution.LaunchIntent, error) {
	return turnexecution.LaunchIntent{}, errors.New("pre-launch conformance launches no runtime")
}

func (preLaunchApplication) CurrentSession(context.Context) (session.Record, error) {
	return session.Record{}, errors.New("pre-launch conformance binds no runtime Session")
}

func (preLaunchApplication) Refresh(context.Context, turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	return nil, errors.New("pre-launch conformance renders no prompt")
}

// preLaunchLauncher fails every launch before the runtime is ready,
// optionally after reserving the Session's runtime identity, with err or a
// generic failure.
type preLaunchLauncher struct {
	reserve bool
	err     error
	calls   atomic.Int32
}

func (launcher *preLaunchLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	launcher.calls.Add(1)
	if launcher.reserve {
		bound, err := request.Turn.Session(request.Turn.Authority().Key)
		if err != nil {
			return nil, err
		}
		if _, err := bound.ReserveRuntime(ctx); err != nil {
			return nil, err
		}
	}
	if launcher.err != nil {
		return nil, launcher.err
	}
	return nil, errors.New("the Runtime Process exited before it was ready")
}

// preLaunchSubscription is the deployment's subscription admission: its
// check returns err, and it counts checks and failure reports.
type preLaunchSubscription struct {
	err     error
	checks  atomic.Int32
	reports atomic.Int32
}

func (subscription *preLaunchSubscription) Check() error {
	subscription.checks.Add(1)
	return subscription.err
}

func (subscription *preLaunchSubscription) Report(string, string) error {
	subscription.reports.Add(1)
	return nil
}

// preLaunchWorkspace has no terminal capture: nothing ran.
type preLaunchWorkspace struct{}

func (preLaunchWorkspace) TerminalCapture(context.Context, execution.Key) (execution.CaptureRef, error) {
	return execution.CaptureRef{}, errors.New("no terminal capture exists before launch")
}
