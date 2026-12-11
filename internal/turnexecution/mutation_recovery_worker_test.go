package turnexecution_test

// The mutation recovery Worker survives the removal of the legacy coordinator
// (phase-two plan section 6.4, F1a and F1b). These tests pin it against the
// neutral MutationReconciliationJobs port and the gateway's capability-neutral
// reconciliation seam only, so they keep covering it after the legacy
// recovery binding is deleted.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	recoveredTurnID      = "turn-1"
	recoveredEpoch       = int64(4)
	recoveredSecretError = "credential-secret leaked by a dependency"
)

func TestMutationRecoveryReconcilesInInvocationOrderAndRecordsEachProvenOutcome(t *testing.T) {
	first := recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)
	second := recoveredMutation("10000000-0000-4000-8000-000000000012", mcp.MutationReconciling)
	job := &recoveryJob{mutations: []mcp.MutationReservation{first, second}}
	jobs := &recoveryJobs{jobs: []*recoveryJob{job}}
	reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{
		{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)},
		{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "ticket was not filed"},
	}}
	worker := newMutationRecoveryWorker(t, jobs, reconciler, time.Second, 100*time.Millisecond, time.Minute)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the recovery reconciled", processed, err)
	}
	if jobs.owner != "mutation-recovery" || jobs.lease != time.Second {
		t.Fatalf("ClaimMutationReconciliation() = (%q, %s), want (mutation-recovery, 1s)", jobs.owner, jobs.lease)
	}
	wantIDs := []string{first.ID, second.ID}
	if !reflect.DeepEqual(job.recoveries, wantIDs) || !reflect.DeepEqual(reconciler.mutationIDs, wantIDs) {
		t.Fatalf("recovery scopes %v, reconciliations %v; want both in invocation order %v", job.recoveries, reconciler.mutationIDs, wantIDs)
	}
	for _, scope := range reconciler.scopes {
		if scope.AgentTurnID != recoveredTurnID || scope.ExecutionEpoch != recoveredEpoch {
			t.Fatalf("reconciled scope = %#v, want the recovered execution's scope", scope)
		}
	}
	if len(job.recorded) != 2 || job.recorded[0].mutationID != first.ID || job.recorded[0].reconciliation.Disposition != mcp.ReconciliationFound ||
		job.recorded[1].mutationID != second.ID || job.recorded[1].reconciliation.LastError != "ticket was not filed" {
		t.Fatalf("recorded outcomes = %#v, want FOUND then DEFINITELY_FAILED", job.recorded)
	}
	wantSteps := []string{"prepare", "mutations", "recovery", "record", "recovery", "record", "complete", "complete-recovery"}
	if !reflect.DeepEqual(job.stepsSnapshot(), wantSteps) {
		t.Fatalf("job steps = %v, want %v", job.stepsSnapshot(), wantSteps)
	}
	if job.acknowledgements != 0 {
		t.Fatalf("AcknowledgeFailure() calls = %d, want none", job.acknowledgements)
	}
}

func TestMutationRecoveryFreshlyVerifiesASucceededMutationWithoutRecordingIt(t *testing.T) {
	succeeded := recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationSucceeded)
	succeeded.Result = json.RawMessage(`{"ticket":42}`)
	unknown := recoveredMutation("10000000-0000-4000-8000-000000000012", mcp.MutationUnknown)
	job := &recoveryJob{mutations: []mcp.MutationReservation{succeeded, unknown}}
	reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{
		{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)},
		{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":43}`)},
	}}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, time.Second, 100*time.Millisecond, time.Minute)

	if processed, err := worker.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the recovery reconciled", processed, err)
	}
	if !reflect.DeepEqual(reconciler.mutationIDs, []string{succeeded.ID, unknown.ID}) {
		t.Fatalf("reconciliations = %v, want the succeeded mutation verified before the unknown one", reconciler.mutationIDs)
	}
	if len(job.recorded) != 1 || job.recorded[0].mutationID != unknown.ID {
		t.Fatalf("recorded outcomes = %#v, want only the unknown mutation recorded", job.recorded)
	}
	if job.completions != 1 || job.recoveryCompletions != 1 || job.acknowledgements != 0 {
		t.Fatalf("barrier/recovery completions = (%d, %d), acknowledgements %d", job.completions, job.recoveryCompletions, job.acknowledgements)
	}
}

func TestMutationRecoveryRequiresFoundForASucceededMutation(t *testing.T) {
	for _, result := range []mcp.MutationReconciliation{
		{Disposition: mcp.ReconciliationUnresolved},
		{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "ticket is missing"},
	} {
		t.Run(string(result.Disposition), func(t *testing.T) {
			job := &recoveryJob{
				mutations: []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationSucceeded)},
				failure:   turnexecution.MutationReconciliationFailure{Escalated: false},
			}
			worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, &recoveryReconciler{results: []mcp.MutationReconciliation{result}}, time.Second, 100*time.Millisecond, time.Minute)

			processed, err := worker.ProcessNext(context.Background())
			if !processed || !errors.Is(err, turnexecution.ErrMutationReconciliationUnresolved) {
				t.Fatalf("ProcessNext() = (%t, %v), want the verification unresolved", processed, err)
			}
			if job.acknowledgements != 1 || job.completions != 0 || job.recoveryCompletions != 0 || len(job.recorded) != 0 {
				t.Fatalf("acknowledgements %d, barrier completions %d, recovery completions %d, recorded %d; want only the failure acknowledged",
					job.acknowledgements, job.completions, job.recoveryCompletions, len(job.recorded))
			}
		})
	}
}

func TestMutationRecoveryAcknowledgesInconclusiveAttemptsAndCompletesAnEscalatedRecovery(t *testing.T) {
	for _, test := range []struct {
		name         string
		result       mcp.MutationReconciliation
		reconcileErr error
		escalated    bool
		want         error
	}{
		{name: "unresolved", result: mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}, want: turnexecution.ErrMutationReconciliationUnresolved},
		{name: "dependency", reconcileErr: errors.New(recoveredSecretError), want: turnexecution.ErrMutationReconciliationDependency},
		{name: "unresolved on the final attempt", result: mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}, escalated: true, want: turnexecution.ErrMutationReconciliationUnresolved},
		{name: "dependency on the final attempt", reconcileErr: errors.New(recoveredSecretError), escalated: true, want: turnexecution.ErrMutationReconciliationDependency},
		{name: "invalid hook outcome", result: mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{`)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			job := &recoveryJob{
				mutations: []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)},
				failure:   turnexecution.MutationReconciliationFailure{Escalated: test.escalated},
			}
			reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{test.result}, err: test.reconcileErr}
			worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, time.Second, 100*time.Millisecond, 45*time.Second)

			processed, err := worker.ProcessNext(context.Background())
			if !processed || err == nil || test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("ProcessNext() = (%t, %v), want %v", processed, err, test.want)
			}
			if strings.Contains(err.Error(), "credential-secret") || job.acknowledgedCause != nil && strings.Contains(job.acknowledgedCause.Error(), "credential-secret") {
				t.Fatalf("ProcessNext() error %v or acknowledged cause %v disclosed the dependency failure", err, job.acknowledgedCause)
			}
			wantRecoveryCompletions := 0
			if test.escalated {
				wantRecoveryCompletions = 1
			}
			if job.acknowledgements != 1 || job.acknowledgedDelay != 45*time.Second || job.recoveryCompletions != wantRecoveryCompletions ||
				job.completions != 0 || len(job.recorded) != 0 {
				t.Fatalf("acknowledgements %d after %s, recovery completions %d, barrier completions %d, recorded %d",
					job.acknowledgements, job.acknowledgedDelay, job.recoveryCompletions, job.completions, len(job.recorded))
			}
		})
	}
}

func TestMutationRecoveryTreatsAnUnauthorizedReservationAsUnprovable(t *testing.T) {
	unauthorized := recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)
	job := &recoveryJob{
		mutations:   []mcp.MutationReservation{unauthorized},
		recoveryErr: map[string]error{unauthorized.ID: mcp.ErrInvalidMutationReconciliation},
	}
	reconciler := &recoveryReconciler{}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, time.Second, 100*time.Millisecond, time.Minute)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrMutationReconciliationDependency) {
		t.Fatalf("ProcessNext() = (%t, %v), want a dependency failure", processed, err)
	}
	if len(reconciler.mutationIDs) != 0 || len(job.recorded) != 0 || job.completions != 0 || job.acknowledgements != 1 {
		t.Fatalf("reconciliations %v, recorded %d, barrier completions %d, acknowledgements %d; want the reservation never dispatched",
			reconciler.mutationIDs, len(job.recorded), job.completions, job.acknowledgements)
	}
}

func TestMutationRecoveryStopsAtAnOutOfOrderReservation(t *testing.T) {
	first := recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)
	second := recoveredMutation("10000000-0000-4000-8000-000000000012", mcp.MutationUnknown)
	outOfOrder := errors.New("reservation is out of invocation order")
	job := &recoveryJob{mutations: []mcp.MutationReservation{first, second}, recoveryErr: map[string]error{second.ID: outOfOrder}}
	reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)}}}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, time.Second, 100*time.Millisecond, time.Minute)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, outOfOrder) {
		t.Fatalf("ProcessNext() = (%t, %v), want the ordering failure", processed, err)
	}
	if !reflect.DeepEqual(reconciler.mutationIDs, []string{first.ID}) || len(job.recorded) != 1 || job.completions != 0 || job.acknowledgements != 1 {
		t.Fatalf("reconciliations %v, recorded %d, barrier completions %d, acknowledgements %d; want reconciliation stopped at the second reservation",
			reconciler.mutationIDs, len(job.recorded), job.completions, job.acknowledgements)
	}
}

func TestMutationRecoveryDoesNotAcknowledgeAfterLosingAuthority(t *testing.T) {
	authorityLost := errors.Join(errors.New("recovery fence lost"), execution.ErrAuthorityLost)
	for _, test := range []struct {
		name string
		job  *recoveryJob
	}{
		{name: "before reading the recovery", job: &recoveryJob{prepareErr: authorityLost}},
		{name: "while recording an outcome", job: &recoveryJob{
			mutations: []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)},
			recordErr: authorityLost,
		}},
		{name: "while completing the barrier", job: &recoveryJob{completeErr: authorityLost}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)}}}
			worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{test.job}}, reconciler, time.Second, 100*time.Millisecond, time.Minute)

			processed, err := worker.ProcessNext(context.Background())
			if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
				t.Fatalf("ProcessNext() = (%t, %v), want the authority loss", processed, err)
			}
			if test.job.acknowledgements != 0 || test.job.recoveryCompletions != 0 {
				t.Fatalf("acknowledgements %d, recovery completions %d; want a stale Worker to write nothing", test.job.acknowledgements, test.job.recoveryCompletions)
			}
		})
	}
}

func TestMutationRecoveryReturnsAnAcknowledgementAuthorityLossWithoutCompletingRecovery(t *testing.T) {
	job := &recoveryJob{
		mutations:      []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)},
		failure:        turnexecution.MutationReconciliationFailure{Escalated: true},
		acknowledgeErr: errors.Join(errors.New("job lease lost"), execution.ErrAuthorityLost),
	}
	reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{{Disposition: mcp.ReconciliationUnresolved}}}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, time.Second, 100*time.Millisecond, time.Minute)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want the acknowledgement authority loss", processed, err)
	}
	if job.acknowledgements != 1 || job.recoveryCompletions != 0 {
		t.Fatalf("acknowledgements %d, recovery completions %d; want no recovery completion after the loss", job.acknowledgements, job.recoveryCompletions)
	}
}

func TestMutationRecoveryHeartbeatLossCancelsReconciliationWithoutAcknowledgement(t *testing.T) {
	job := &recoveryJob{
		mutations:    []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)},
		heartbeatErr: errors.Join(errors.New("job lease lost"), execution.ErrAuthorityLost),
	}
	reconciler := &recoveryReconciler{blockUntilCanceled: true}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, 100*time.Millisecond, 5*time.Millisecond, time.Minute)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want the heartbeat authority loss", processed, err)
	}
	if !reconciler.wasCanceled() || job.heartbeatCount() == 0 || job.acknowledgements != 0 || job.completions != 0 || len(job.recorded) != 0 {
		t.Fatalf("canceled %t, heartbeats %d, acknowledgements %d, completions %d, recorded %d",
			reconciler.wasCanceled(), job.heartbeatCount(), job.acknowledgements, job.completions, len(job.recorded))
	}
}

func TestMutationRecoveryHeartbeatsWhileReconciliationIsActive(t *testing.T) {
	job := &recoveryJob{mutations: []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)}}
	reconciler := &recoveryReconciler{
		results: []mcp.MutationReconciliation{{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)}},
		started: make(chan struct{}), release: make(chan struct{}),
	}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, 100*time.Millisecond, 5*time.Millisecond, time.Second)
	done := make(chan error, 1)
	go func() {
		_, err := worker.ProcessNext(context.Background())
		done <- err
	}()
	<-reconciler.started
	awaitCondition(t, "a heartbeat during reconciliation", func() bool { return job.heartbeatCount() > 0 })
	close(reconciler.release)
	if err := <-done; err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	if job.heartbeatExtensionSnapshot() != 100*time.Millisecond {
		t.Fatalf("Heartbeat() extension = %s, want the lease duration", job.heartbeatExtensionSnapshot())
	}
}

// The worker never waits in-process for a Runtime Process stop that may
// keep failing (decision 0074, slice V11): its binding claims a job only
// once the stop is durable (TestMutationReconciliationIsClaimableOnlyOnce
// TheRuntimeStopIsDurable in the store), and an attempt whose Prepare still
// finds the stop pending ends at once, reconciling nothing, completing
// nothing, and acknowledging no failed attempt: it releases the job's lease
// (fix round 1, integrity N2), so the attempt is not spent through the
// lease's expiry and cannot end in a misleading exhaustion. The job's
// binding offers the release as Release(context.Context) error. The
// heartbeat and its loss
// during reconciliation stay covered by the HeartbeatLoss and
// HeartbeatsWhileReconciliationIsActive tests.
func TestMutationRecoveryNeverWaitsInProcessForTheRuntimeStop(t *testing.T) {
	job := &recoveryJob{
		mutations:   []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)},
		waitForStop: true,
	}
	reconciler := &recoveryReconciler{
		results: []mcp.MutationReconciliation{{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)}},
	}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, reconciler, 100*time.Millisecond, 5*time.Millisecond, time.Second)
	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrRecoveryUnsettled) {
		t.Fatalf("ProcessNext() = (%t, %v), want the unsettled stop returned at once", processed, err)
	}
	if job.prepareCount() != 1 {
		t.Fatalf("Prepare() calls = %d, want one, without polling", job.prepareCount())
	}
	reconciler.mutex.Lock()
	reconciled := len(reconciler.mutationIDs)
	reconciler.mutex.Unlock()
	if reconciled != 0 {
		t.Fatalf("reconciled mutations = %d, want none before the runtime stop is durable", reconciled)
	}
	if job.acknowledgements != 0 || job.completions != 0 || job.recoveryCompletions != 0 {
		t.Fatalf("acknowledgements %d, barrier completions %d, recovery completions %d; want none for a stop that is not durable",
			job.acknowledgements, job.completions, job.recoveryCompletions)
	}
	if releases := job.releaseCount(); releases != 1 {
		t.Fatalf("Release() calls = %d, want the claimed lease released once", releases)
	}
}

func TestMutationRecoverySettlesWhenTheRecoveredTurnIsNotYetCompletable(t *testing.T) {
	job := &recoveryJob{completeRecoveryErr: errors.Join(errors.New("result not durable"), turnexecution.ErrRecoveryUnsettled)}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, &recoveryReconciler{}, time.Second, 100*time.Millisecond, time.Minute)

	if processed, err := worker.ProcessNext(context.Background()); !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want the barrier completed and the recovery left to its owner", processed, err)
	}
	if job.completions != 1 || job.recoveryCompletions != 1 || job.acknowledgements != 0 {
		t.Fatalf("barrier/recovery completions = (%d, %d), acknowledgements %d", job.completions, job.recoveryCompletions, job.acknowledgements)
	}
}

func TestMutationRecoveryReturnsARecoveryCompletionFailureWithoutAcknowledgement(t *testing.T) {
	completionErr := errors.New("database unavailable")
	job := &recoveryJob{completeRecoveryErr: completionErr}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{job}}, &recoveryReconciler{}, time.Second, 100*time.Millisecond, time.Minute)

	if processed, err := worker.ProcessNext(context.Background()); !processed || !errors.Is(err, completionErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want the recovery completion failure", processed, err)
	}
	if job.completions != 1 || job.acknowledgements != 0 {
		t.Fatalf("barrier completions %d, acknowledgements %d; want the proven barrier kept without a failed attempt", job.completions, job.acknowledgements)
	}
}

func TestMutationRecoveryReturnsIdleWithoutAClaimAndReportsClaimFailures(t *testing.T) {
	worker := newMutationRecoveryWorker(t, &recoveryJobs{}, &recoveryReconciler{}, time.Second, 100*time.Millisecond, time.Minute)
	if processed, err := worker.ProcessNext(context.Background()); processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want idle", processed, err)
	}
	claimErr := errors.New("database unavailable")
	worker = newMutationRecoveryWorker(t, &recoveryJobs{claimErr: claimErr}, &recoveryReconciler{}, time.Second, 100*time.Millisecond, time.Minute)
	if processed, err := worker.ProcessNext(context.Background()); processed || !errors.Is(err, claimErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want the claim failure", processed, err)
	}
}

func TestMutationRecoveryRecordsTheOwnersTelemetryAndClassifiesAuthorityLoss(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })

	unresolved := &recoveryJob{
		attributes:        []attribute.KeyValue{attribute.String("owner_id", "owner-1")},
		prepareAttributes: []attribute.KeyValue{attribute.String("agent_turn_id", recoveredTurnID)},
		mutations:         []mcp.MutationReservation{recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)},
		failure:           turnexecution.MutationReconciliationFailure{Attributes: []attribute.KeyValue{attribute.Int("attempt", 2)}},
	}
	fenced := &recoveryJob{
		attributes: []attribute.KeyValue{attribute.String("owner_id", "owner-2")},
		prepareErr: errors.Join(errors.New("recovery fence lost"), execution.ErrAuthorityLost),
	}
	reconciler := &recoveryReconciler{results: []mcp.MutationReconciliation{{Disposition: mcp.ReconciliationUnresolved}}}
	worker := newMutationRecoveryWorker(t, &recoveryJobs{jobs: []*recoveryJob{unresolved, fenced}}, reconciler, time.Second, 100*time.Millisecond, time.Minute)

	if _, err := worker.ProcessNext(context.Background()); !errors.Is(err, turnexecution.ErrMutationReconciliationUnresolved) {
		t.Fatalf("first ProcessNext() error = %v, want unresolved", err)
	}
	if _, err := worker.ProcessNext(context.Background()); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("second ProcessNext() error = %v, want the authority loss", err)
	}

	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("ended spans = %d, want one per claimed job", len(spans))
	}
	first := spanAttributes(spans[0])
	if spans[0].Name() != string(telemetry.MutationRecover) || first["owner_id"] != "owner-1" || first["agent_turn_id"] != recoveredTurnID ||
		first["attempt"] != "2" || first["outcome"] != string(telemetry.Failure) {
		t.Fatalf("unresolved span %q attributes = %v, want the claim, recovery and attempt attributes with a failure outcome", spans[0].Name(), first)
	}
	second := spanAttributes(spans[1])
	if second["owner_id"] != "owner-2" || second["outcome"] != string(telemetry.Cancelled) || second["failure_category"] != "fence_lost" {
		t.Fatalf("authority loss span attributes = %v, want a cancelled fence_lost outcome", second)
	}
}

func TestMutationRecoveryRunReportsFailuresAndPollsUntilItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	claimErr := errors.New("database unavailable")
	jobs := &recoveryJobs{onClaim: func(calls int) error {
		switch calls {
		case 1, 2:
			return claimErr
		case 4:
			cancel()
		}
		return nil
	}}
	var reported atomic.Int32
	worker, err := turnexecution.NewMutationRecoveryWorker(jobs, &recoveryReconciler{}, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: "mutation-recovery", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Minute,
		OnError: func(err error) {
			if !errors.Is(err, claimErr) {
				t.Errorf("reported error = %v, want the claim failure", err)
			}
			reported.Add(1)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := worker.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if jobs.claimCalls.Load() != 4 || reported.Load() != 2 {
		t.Fatalf("claim calls/reports = (%d, %d), want (4, 2)", jobs.claimCalls.Load(), reported.Load())
	}
}

func TestMutationRecoveryDispatchesThroughTheGatewayReconciliationSeam(t *testing.T) {
	hooked := recoveredMutation("10000000-0000-4000-8000-000000000011", mcp.MutationUnknown)
	hooked.ToolName = recoveryHookedTool
	unhooked := recoveredMutation("10000000-0000-4000-8000-000000000012", mcp.MutationUnknown)
	unhooked.ToolName = recoveryUnhookedTool
	hook := &recoveryHook{result: mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)}}
	gateway, err := mcp.New(mcp.Config{
		EndpointURL:  "https://gateway.internal/mcp",
		Capabilities: []mcp.Capability{hookedRecoveryCapability{hook: hook}, unhookedRecoveryCapability{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	job := &recoveryJob{mutations: []mcp.MutationReservation{hooked, unhooked}}
	worker, err := turnexecution.NewMutationRecoveryWorker(&recoveryJobs{jobs: []*recoveryJob{job}}, gateway, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: "mutation-recovery", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrMutationReconciliationUnresolved) {
		t.Fatalf("ProcessNext() = (%t, %v), want the hookless capability's mutation unresolved", processed, err)
	}
	if len(hook.reservations) != 1 || hook.reservations[0] != hooked.ID {
		t.Fatalf("hook reconciliations = %v, want only the owning capability's mutation", hook.reservations)
	}
	if len(job.recorded) != 1 || job.recorded[0].mutationID != hooked.ID || string(job.recorded[0].reconciliation.Result) != `{"ticket":42}` {
		t.Fatalf("recorded outcomes = %#v, want the hook's FOUND outcome only", job.recorded)
	}
	if job.completions != 0 || job.acknowledgements != 1 {
		t.Fatalf("barrier completions %d, acknowledgements %d; want the unresolved attempt acknowledged", job.completions, job.acknowledgements)
	}
}

func TestNewMutationRecoveryWorkerValidatesItsComposition(t *testing.T) {
	valid := turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: "mutation-recovery", LeaseDuration: time.Second, HeartbeatInterval: time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	}
	if _, err := turnexecution.NewMutationRecoveryWorker(&recoveryJobs{}, &recoveryReconciler{}, valid); err != nil {
		t.Fatalf("NewMutationRecoveryWorker() with a valid composition error = %v", err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*turnexecution.MutationRecoveryWorkerConfig)
	}{
		{name: "empty owner", mutate: func(config *turnexecution.MutationRecoveryWorkerConfig) { config.ClaimOwner = " " }},
		{name: "zero lease", mutate: func(config *turnexecution.MutationRecoveryWorkerConfig) { config.LeaseDuration = 0 }},
		{name: "zero heartbeat", mutate: func(config *turnexecution.MutationRecoveryWorkerConfig) { config.HeartbeatInterval = 0 }},
		{name: "heartbeat equals lease", mutate: func(config *turnexecution.MutationRecoveryWorkerConfig) {
			config.HeartbeatInterval = config.LeaseDuration
		}},
		{name: "zero polling", mutate: func(config *turnexecution.MutationRecoveryWorkerConfig) { config.IdlePollInterval = 0 }},
		{name: "zero retry", mutate: func(config *turnexecution.MutationRecoveryWorkerConfig) { config.RetryDelay = 0 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			test.mutate(&config)
			if _, err := turnexecution.NewMutationRecoveryWorker(&recoveryJobs{}, &recoveryReconciler{}, config); !errors.Is(err, turnexecution.ErrInvalidMutationRecoveryWorker) {
				t.Fatalf("NewMutationRecoveryWorker() error = %v, want ErrInvalidMutationRecoveryWorker", err)
			}
		})
	}
	var nilJobs *recoveryJobs
	if _, err := turnexecution.NewMutationRecoveryWorker(nilJobs, &recoveryReconciler{}, valid); !errors.Is(err, turnexecution.ErrInvalidMutationRecoveryWorker) {
		t.Fatalf("NewMutationRecoveryWorker() with typed nil jobs error = %v", err)
	}
	var nilReconciler *recoveryReconciler
	if _, err := turnexecution.NewMutationRecoveryWorker(&recoveryJobs{}, nilReconciler, valid); !errors.Is(err, turnexecution.ErrInvalidMutationRecoveryWorker) {
		t.Fatalf("NewMutationRecoveryWorker() with typed nil reconciler error = %v", err)
	}
}

func newMutationRecoveryWorker(t *testing.T, jobs *recoveryJobs, reconciler *recoveryReconciler, lease, heartbeat, retry time.Duration) *turnexecution.MutationRecoveryWorker {
	t.Helper()
	worker, err := turnexecution.NewMutationRecoveryWorker(jobs, reconciler, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: "mutation-recovery", LeaseDuration: lease, HeartbeatInterval: heartbeat,
		IdlePollInterval: time.Millisecond, RetryDelay: retry,
	})
	if err != nil {
		t.Fatalf("NewMutationRecoveryWorker() error = %v", err)
	}
	return worker
}

func recoveredMutation(id string, state mcp.MutationState) mcp.MutationReservation {
	return mcp.MutationReservation{
		ID: id, Provenance: mcp.MutationProvenance{AgentTurnID: recoveredTurnID, ExecutionEpoch: recoveredEpoch},
		OperationID: "operation-" + id, ToolName: recoveryHookedTool,
		Arguments: json.RawMessage(`{"operation_id":"operation-` + id + `","title":"disk full"}`), State: state,
	}
}

func awaitCondition(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.After(time.Second)
	for !condition() {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		case <-time.After(time.Millisecond):
		}
	}
}

func spanAttributes(span sdktrace.ReadOnlySpan) map[string]string {
	attributes := make(map[string]string)
	for _, attribute := range span.Attributes() {
		attributes[string(attribute.Key)] = attribute.Value.Emit()
	}
	return attributes
}

type recoveryJobs struct {
	mutex      sync.Mutex
	jobs       []*recoveryJob
	claimErr   error
	claimCalls atomic.Int32
	onClaim    func(calls int) error
	owner      string
	lease      time.Duration
}

func (jobs *recoveryJobs) ClaimMutationReconciliation(_ context.Context, owner string, lease time.Duration) (turnexecution.MutationReconciliationJob, bool, error) {
	calls := int(jobs.claimCalls.Add(1))
	if jobs.onClaim != nil {
		if err := jobs.onClaim(calls); err != nil {
			return nil, false, err
		}
	}
	jobs.mutex.Lock()
	defer jobs.mutex.Unlock()
	jobs.owner, jobs.lease = owner, lease
	if jobs.claimErr != nil {
		return nil, false, jobs.claimErr
	}
	if len(jobs.jobs) == 0 {
		return nil, false, nil
	}
	job := jobs.jobs[0]
	jobs.jobs = jobs.jobs[1:]
	return job, true, nil
}

type recordedReconciliation struct {
	mutationID     string
	reconciliation mcp.MutationReconciliation
}

// recoveryJob is the durable authority of one claimed reconciliation job of
// the expired execution recoveredTurnID at recoveredEpoch.
type recoveryJob struct {
	mutex sync.Mutex

	attributes          []attribute.KeyValue
	prepareAttributes   []attribute.KeyValue
	prepareErr          error
	prepareCalls        int
	waitForStop         bool
	mutations           []mcp.MutationReservation
	recoveryErr         map[string]error
	recoveries          []string
	recorded            []recordedReconciliation
	recordErr           error
	completions         int
	completeErr         error
	recoveryCompletions int
	releases            int
	completeRecoveryErr error
	heartbeats          int
	heartbeatExtension  time.Duration
	heartbeatErr        error
	acknowledgements    int
	acknowledgedCause   error
	acknowledgedDelay   time.Duration
	failure             turnexecution.MutationReconciliationFailure
	acknowledgeErr      error
	steps               []string
}

func (job *recoveryJob) step(name string) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.steps = append(job.steps, name)
}

func (job *recoveryJob) stepsSnapshot() []string {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	var steps []string
	for _, step := range job.steps {
		// Prepare repeats while the runtime stop is pending; record it once.
		if step == "prepare" && len(steps) != 0 && steps[len(steps)-1] == "prepare" {
			continue
		}
		steps = append(steps, step)
	}
	return steps
}

func (job *recoveryJob) Attributes() []attribute.KeyValue { return job.attributes }

func (job *recoveryJob) Heartbeat(_ context.Context, extension time.Duration) error {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.heartbeats++
	job.heartbeatExtension = extension
	return job.heartbeatErr
}

func (job *recoveryJob) heartbeatCount() int {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.heartbeats
}

func (job *recoveryJob) heartbeatExtensionSnapshot() time.Duration {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.heartbeatExtension
}

func (job *recoveryJob) Prepare(context.Context) ([]attribute.KeyValue, error) {
	job.step("prepare")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.prepareCalls++
	if job.waitForStop {
		return nil, errors.Join(errors.New("runtime stop is not durable"), turnexecution.ErrRecoveryUnsettled)
	}
	return job.prepareAttributes, job.prepareErr
}

func (job *recoveryJob) prepareCount() int {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.prepareCalls
}

func (job *recoveryJob) Mutations(context.Context) ([]mcp.MutationReservation, error) {
	job.step("mutations")
	return append([]mcp.MutationReservation(nil), job.mutations...), nil
}

func (job *recoveryJob) Recovery(_ context.Context, mutation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	job.step("recovery")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.recoveries = append(job.recoveries, mutation.ID)
	if err := job.recoveryErr[mutation.ID]; err != nil {
		return mcp.MutationRecovery{}, err
	}
	key := execution.Key{AssignmentID: "assignment-1", AgentSessionID: "session-1", AgentTurnID: recoveredTurnID, ExecutionEpoch: recoveredEpoch}
	return mcp.MutationRecovery{
		Scope: mcp.ToolScope{
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
		},
		Ports:        recoveryTurnPorts{authority: execution.TurnAuthority{Key: key}},
		AllowedTools: []string{recoveryHookedTool, recoveryUnhookedTool},
	}, nil
}

func (job *recoveryJob) RecordOutcome(_ context.Context, mutationID string, reconciliation mcp.MutationReconciliation) error {
	job.step("record")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	if job.recordErr != nil {
		return job.recordErr
	}
	job.recorded = append(job.recorded, recordedReconciliation{mutationID: mutationID, reconciliation: reconciliation})
	return nil
}

func (job *recoveryJob) Complete(context.Context) error {
	job.step("complete")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.completions++
	return job.completeErr
}

func (job *recoveryJob) CompleteRecovery(context.Context) error {
	job.step("complete-recovery")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.recoveryCompletions++
	return job.completeRecoveryErr
}

// Release records the release of the job's lease without a spent attempt.
func (job *recoveryJob) Release(context.Context) error {
	job.step("release")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.releases++
	return nil
}

func (job *recoveryJob) releaseCount() int {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.releases
}

func (job *recoveryJob) AcknowledgeFailure(_ context.Context, cause error, delay time.Duration) (turnexecution.MutationReconciliationFailure, error) {
	job.step("acknowledge")
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.acknowledgements++
	job.acknowledgedCause, job.acknowledgedDelay = cause, delay
	return job.failure, job.acknowledgeErr
}

type recoveryTurnPorts struct{ authority execution.TurnAuthority }

func (ports recoveryTurnPorts) Authority() execution.TurnAuthority { return ports.authority }

type recoveryReconciler struct {
	mutex              sync.Mutex
	mutationIDs        []string
	scopes             []mcp.ToolScope
	results            []mcp.MutationReconciliation
	err                error
	started            chan struct{}
	release            chan struct{}
	blockUntilCanceled bool
	canceled           bool
}

func (reconciler *recoveryReconciler) ReconcileMutation(ctx context.Context, recovery mcp.MutationRecovery, mutation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	reconciler.mutex.Lock()
	reconciler.mutationIDs = append(reconciler.mutationIDs, mutation.ID)
	reconciler.scopes = append(reconciler.scopes, recovery.Scope)
	reconciler.mutex.Unlock()
	if reconciler.started != nil {
		close(reconciler.started)
		<-reconciler.release
	}
	if reconciler.blockUntilCanceled {
		<-ctx.Done()
		reconciler.mutex.Lock()
		reconciler.canceled = true
		reconciler.mutex.Unlock()
		return mcp.MutationReconciliation{}, ctx.Err()
	}
	if reconciler.err != nil {
		return mcp.MutationReconciliation{}, reconciler.err
	}
	reconciler.mutex.Lock()
	defer reconciler.mutex.Unlock()
	if len(reconciler.results) == 0 {
		return mcp.MutationReconciliation{}, errors.New("unexpected reconciliation")
	}
	result := reconciler.results[0]
	reconciler.results = reconciler.results[1:]
	return result, nil
}

func (reconciler *recoveryReconciler) wasCanceled() bool {
	reconciler.mutex.Lock()
	defer reconciler.mutex.Unlock()
	return reconciler.canceled
}

const (
	// recoveryHookedTool reconciles its own mutations through the hook.
	recoveryHookedTool = "recovery_ticket_file"
	// recoveryUnhookedTool has no reconciliation hook.
	recoveryUnhookedTool = "recovery_beacon_send"
)

func recoveryToolDefinition(name string) mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: name, Description: "Send a request whose outcome may stay unknown.", Class: mcp.MutationTool,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"operation_id", "title"},
			"properties": map[string]any{
				"operation_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"title":        map[string]any{"type": "string", "minLength": 1, "maxLength": 64},
			},
		},
	}
}

type recoveryHook struct {
	result       mcp.MutationReconciliation
	reservations []string
}

type hookedRecoveryCapability struct{ hook *recoveryHook }

func (hookedRecoveryCapability) Definition() mcp.ToolDefinition {
	return recoveryToolDefinition(recoveryHookedTool)
}

func (hookedRecoveryCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "tickets", ExternalResourceID: "queue-7"}, nil
}

func (hookedRecoveryCapability) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, errors.New("recovery never executes a tool")
}

func (capability hookedRecoveryCapability) ReconcileMutation(_ context.Context, _ mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	capability.hook.reservations = append(capability.hook.reservations, reservation.ID)
	return capability.hook.result, nil
}

type unhookedRecoveryCapability struct{}

func (unhookedRecoveryCapability) Definition() mcp.ToolDefinition {
	return recoveryToolDefinition(recoveryUnhookedTool)
}

func (unhookedRecoveryCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "beacons", ExternalResourceID: "beacon-3"}, nil
}

func (unhookedRecoveryCapability) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, errors.New("recovery never executes a tool")
}
