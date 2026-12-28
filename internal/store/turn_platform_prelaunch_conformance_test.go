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
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestMemoryPreLaunchFinalizationConformance(t *testing.T) {
	t.Parallel()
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

func TestMemoryPreLaunchSubscriptionRecoveryConformance(t *testing.T) {
	t.Parallel()
	runPreLaunchSubscriptionRecoveryConformance(t, newMemoryPlatformHarness)
}

// runPreLaunchSubscriptionRecoveryConformance covers recovery of a Turn that
// closed admission with early-prerequisite subscription evidence and then
// never published: its process died before PublishResult, or it handed the
// Turn to recovery live. Admission never opened, so no prompt ran and there
// is no terminal workspace to capture: the stop worker finds neither a
// Runtime Process nor a workspace, and recovery still settles without a
// terminal capture. The recovered result is delivered, the Session admits
// its next Turn, and retention of its owner is not blocked.
//
// The recovered result carries the recovery ending only: a technical result
// has exactly one ending, and a recovery ending has no prompt
// classification, so the SUBSCRIPTION_* class recorded at the close is not
// part of it.
//
// A first Turn's Session is still CREATING; a later Turn whose subscription
// check fails before admission runs on an ACTIVE Session, whose binding
// belongs to its earlier Turns.
func runPreLaunchSubscriptionRecoveryConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		// later runs a first Turn to its consumed result before the failing
		// Turn, so the failing Turn's Session is ACTIVE.
		later bool
		// expire lets the lease expire into recovery, as a process that dies
		// before publishing does; otherwise the execution hands its Turn to
		// recovery live, under its lease.
		expire bool
	}{
		{name: "first Turn, live recovery handoff"},
		{name: "first Turn, process dies before publication", expire: true},
		{name: "later Turn, live recovery handoff", later: true},
		{name: "later Turn, process dies before publication", later: true, expire: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newHarness(t)
			session := harness.NewSession(t)
			if tc.later {
				submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "first"))
				publishPlatform(t, claimPlatform(t, harness, "worker-first", 8))
				consumeDelivery(t, requireDelivery(t, harness, conformanceRoute, "consumer-first", time.Minute))
			}
			request := platformRequest(session, "request-"+uuid.NewString(), "count")
			acceptance := submitPlatform(t, session, request)
			lease := time.Minute
			if tc.expire {
				lease = 400 * time.Millisecond
			}
			turn, claimed := claimWithLease(t, harness, "worker-1", lease, 8)
			if !claimed || turn.Authority().Key.AgentTurnID != acceptance.AgentTurnID {
				t.Fatalf("Claim() = (%v, %t), want the submitted Turn %s", turn, claimed, acceptance.AgentTurnID)
			}
			if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorSubscriptionQuota); err != nil {
				t.Fatalf("early-prerequisite CloseMutationAdmissionWithPromptEvidence() error = %v", err)
			}
			if tc.expire {
				time.Sleep(3 * lease)
				if recovered, err := harness.Expired().RecoverNextExpired(ctx); err != nil || !recovered {
					t.Fatalf("RecoverNextExpired() = (%t, %v), want the expired Turn fenced into recovery", recovered, err)
				}
			} else if err := turn.BeginRecovery(ctx); err != nil {
				t.Fatalf("BeginRecovery() under the live lease error = %v, want the live recovery handoff", err)
			}
			requireNoDelivery(t, harness, conformanceRoute, "recovery owns the Turn and has not stopped it")
			requireSessionBusy(t, session, platformRequest(session, "request-"+uuid.NewString(), "busy"), "its Turn is in recovery")

			runtime := &neverCreatedRuntime{}
			workspaces := &absentWorkspace{}
			processed, err := newConformanceStopWorker(t, harness, runtime, workspaces).ProcessNext(ctx)
			if !processed {
				t.Fatalf("stop worker ProcessNext() claimed nothing: %v", err)
			}
			if err != nil || workspaces.captures.Load() != 0 || runtime.removals.Load() != 1 {
				t.Fatalf("recovery stop = (error %v, captures %d, removals %d), want it settled without a terminal capture: admission never opened, so no prompt ran",
					err, workspaces.captures.Load(), runtime.removals.Load())
			}
			delivery, delivered := claimDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
			if !delivered {
				t.Fatal("no recovered result was delivered after the recovery stop")
			}
			result := delivery.Result()
			if result.AgentTurnID != acceptance.AgentTurnID || result.RequestID != request.ID ||
				result.Technical.Recovery == nil || result.Technical.Recovery.RuntimeOOM || result.Technical.PromptResponse != nil {
				t.Fatalf("delivered result = %#v, want the recovered result of Turn %s", result, acceptance.AgentTurnID)
			}
			requireNoDelivery(t, harness, conformanceRoute, "a recovery publishes one result")
			consumeDelivery(t, delivery)
			requireNoClaim(t, harness, 8, "a recovered Turn is never relaunched")
			next := requireNextTurn(t, harness, session, platformRequest(session, "request-"+uuid.NewString(), "next"))
			publishPlatform(t, next)
			consumeDelivery(t, requireDelivery(t, harness, conformanceRoute, "consumer-next", time.Minute))
			harness.RequireRetentionAvailable(t, session)
		})
	}

	// Subscription evidence recorded after admission opened belongs to a
	// prompt that ran: its recovery still requires the terminal capture, and
	// without one it does not settle.
	t.Run("a prompt that ran still requires terminal capture", func(t *testing.T) {
		harness := newHarness(t)
		session := harness.NewSession(t)
		submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
		turn := claimPlatform(t, harness, "worker-1", 8)
		bindRuntime(t, turn)
		if err := turn.OpenMutationAdmission(ctx); err != nil {
			t.Fatalf("OpenMutationAdmission() error = %v", err)
		}
		if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorSubscriptionQuota); err != nil {
			t.Fatalf("CloseMutationAdmissionWithPromptEvidence() after the prompt error = %v", err)
		}
		if err := turn.BeginRecovery(ctx); err != nil {
			t.Fatalf("BeginRecovery() error = %v", err)
		}
		runtime := &neverCreatedRuntime{}
		workspaces := &absentWorkspace{}
		processed, err := newConformanceStopWorker(t, harness, runtime, workspaces).ProcessNext(ctx)
		if !processed {
			t.Fatalf("stop worker ProcessNext() claimed nothing: %v", err)
		}
		if !errors.Is(err, errNoWorkspace) || workspaces.captures.Load() != 1 || runtime.removals.Load() != 0 {
			t.Fatalf("recovery stop = (error %v, captures %d, removals %d), want the terminal capture required and the resource kept",
				err, workspaces.captures.Load(), runtime.removals.Load())
		}
		requireNoDelivery(t, harness, conformanceRoute, "a recovery without its terminal capture publishes nothing")
	})
}

// unattendedStopLease outlasts every test, and so does the time to its first heartbeat.
// A heartbeat during the stop worker's own acknowledgement makes the worker report a lost lease.
const unattendedStopLease = 10 * time.Minute

func newConformanceStopWorker(t *testing.T, harness platformHarness, runtime turnexecution.ExactRuntimeCleaner, workspaces turnexecution.WorkspaceDiscarder) *turnexecution.StopWorker {
	t.Helper()
	worker, err := turnexecution.NewStopWorker(harness.StopJobs(), runtime, workspaces, turnexecution.StopWorkerConfig{
		ClaimOwner: "conformance-stop", LeaseDuration: unattendedStopLease, HeartbeatInterval: unattendedStopLease / 2,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

// neverCreatedRuntime is a runtime backend that never created a Runtime
// Process for the execution: it observes nothing, and stop and removal are
// no-ops it counts.
type neverCreatedRuntime struct {
	removals atomic.Int32
}

func (*neverCreatedRuntime) ObserveKeyExit(context.Context, execution.Key) (execution.ExitObservation, error) {
	return execution.ExitObservation{}, nil
}

func (*neverCreatedRuntime) EnsureKeyStopped(context.Context, execution.Key) error { return nil }

func (runtime *neverCreatedRuntime) EnsureKeyAbsent(context.Context, execution.Key) error {
	runtime.removals.Add(1)
	return nil
}

var errNoWorkspace = errors.New("no workspace exists to capture")

// absentWorkspace has no workspace: a capture fails, and cleanup and discard
// have nothing to remove beyond their fence.
type absentWorkspace struct {
	captures atomic.Int32
}

func (workspaces *absentWorkspace) Capture(context.Context, execution.CaptureRequest) (execution.CaptureRef, error) {
	workspaces.captures.Add(1)
	return execution.CaptureRef{}, errNoWorkspace
}

func (*absentWorkspace) Discard(ctx context.Context, _ execution.WorkspaceRef, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error { return nil })
}

func (*absentWorkspace) CleanupTurnPaths(ctx context.Context, _, _ string, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error { return nil })
}
