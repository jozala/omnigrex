package retention_test

// The retention Worker survives the removal of the legacy coordinator (phase
// two plan section 6.4, F1a and F1b). These tests pin its behavior against
// the neutral Collections and CollectionJob ports only, so they keep covering
// it after the legacy Assignment collection binding is deleted.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/retention"
)

const (
	collectedAssignmentOne = "aaaaaaaa-0000-4000-8000-000000000001"
	collectedAssignmentTwo = "bbbbbbbb-0000-4000-8000-000000000002"
	collectedSessionOne    = "cccccccc-0000-4000-8000-000000000001"
)

func TestWorkerAuthorizesBeforeDeduplicatedCleanupAndFinalizesTheExactTargets(t *testing.T) {
	targets := collectionTargets()
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{targets: targets}}}
	cleaner := &fakeCleaner{collections: collections}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want collected", processed, err)
	}
	if collections.owner != "retention-worker" || collections.lease != time.Second {
		t.Fatalf("ClaimCollection() = (%q, %s), want (retention-worker, 1s)", collections.owner, collections.lease)
	}
	if calls := cleaner.snapshot(); !slices.Equal(calls, []string{collectedAssignmentOne, collectedAssignmentTwo}) {
		t.Fatalf("CollectParticipant() calls = %v, want each Assignment once in canonical order", calls)
	}
	if cleaner.unauthorized {
		t.Fatal("CollectParticipant() ran before the job authorized deletion")
	}
	job := collections.claimed[0]
	if job.finalizations != 1 || !slices.Equal(job.finalized, targets) || job.failures != 0 {
		t.Fatalf("Finalize() = %d calls with %#v, failures %d; want the exact authorized targets once", job.finalizations, job.finalized, job.failures)
	}
}

func TestWorkerRejectsAnIncompleteOrNonCanonicalTargetSetBeforeAnyCleanup(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func([]retention.CleanupTarget) []retention.CleanupTarget
	}{
		{name: "empty", mutate: func([]retention.CleanupTarget) []retention.CleanupTarget { return nil }},
		{name: "alternate session path", mutate: func(targets []retention.CleanupTarget) []retention.CleanupTarget {
			targets[1].RuntimeStatePath = collectedPath(collectedAssignmentTwo)
			return targets
		}},
		{name: "session image mismatch", mutate: func(targets []retention.CleanupTarget) []retention.CleanupTarget {
			targets[1].RuntimeImageDigest = "sha256:other"
			return targets
		}},
		{name: "missing Assignment target", mutate: func(targets []retention.CleanupTarget) []retention.CleanupTarget {
			return targets[1:2]
		}},
		{name: "uppercase Assignment UUID", mutate: func(targets []retention.CleanupTarget) []retention.CleanupTarget {
			targets[0].AssignmentID = "AAAAAAAA-0000-4000-8000-000000000001"
			targets[0].RuntimeStatePath = collectedPath(targets[0].AssignmentID)
			return targets[:1]
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			collections := &fakeCollections{jobs: []*fakeCollectionJob{{targets: test.mutate(collectionTargets())}}}
			cleaner := &fakeCleaner{collections: collections}
			worker := newRetentionWorker(t, collections, cleaner, time.Second, time.Millisecond)

			processed, err := worker.ProcessNext(context.Background())
			if !processed || !errors.Is(err, retention.ErrInvalidCleanupTargets) {
				t.Fatalf("ProcessNext() = (%t, %v), want invalid targets", processed, err)
			}
			job := collections.claimed[0]
			if len(cleaner.snapshot()) != 0 || job.finalizations != 0 {
				t.Fatalf("cleanup/finalizations = (%d, %d), want none", len(cleaner.snapshot()), job.finalizations)
			}
			if job.failures != 1 || job.retryable {
				t.Fatalf("AcknowledgeFailure() = %d calls, retryable %t; want one terminal failure", job.failures, job.retryable)
			}
		})
	}
}

func TestWorkerPartialCleanupConsumesAnAttemptAndTheRetryIsIdempotent(t *testing.T) {
	targets := collectionTargets()
	first, second := &fakeCollectionJob{targets: targets, retryScheduled: true}, &fakeCollectionJob{targets: targets}
	collections := &fakeCollections{jobs: []*fakeCollectionJob{first, second}}
	cleaner := &fakeCleaner{collections: collections, results: []error{nil, errors.New("storage unavailable")}}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, 7*time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || err == nil {
		t.Fatalf("first ProcessNext() = (%t, %v), want the partial cleanup failure", processed, err)
	}
	if first.failures != 1 || !first.retryable || first.retryDelay != 7*time.Millisecond || first.finalizations != 0 {
		t.Fatalf("first failure = calls %d retryable %t delay %s, finalizations %d", first.failures, first.retryable, first.retryDelay, first.finalizations)
	}

	processed, err = worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("retry ProcessNext() = (%t, %v), want collected", processed, err)
	}
	want := []string{collectedAssignmentOne, collectedAssignmentTwo, collectedAssignmentOne, collectedAssignmentTwo}
	if calls := cleaner.snapshot(); !slices.Equal(calls, want) {
		t.Fatalf("cleanup calls = %v, want the retry to collect every Assignment again: %v", calls, want)
	}
	if second.authorizations != 1 || second.finalizations != 1 || !slices.Equal(second.finalized, targets) || second.failures != 0 {
		t.Fatalf("retry authorizations/finalizations/failures = (%d, %d, %d), finalized %#v",
			second.authorizations, second.finalizations, second.failures, second.finalized)
	}
}

func TestWorkerDoesNotCleanOrAcknowledgeAfterLosingAuthorization(t *testing.T) {
	fenceLost := retention.Classified(errors.New("collection generation changed"), retention.ErrCollectionFenceLost)
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{authorizeErr: fenceLost}}}
	cleaner := &fakeCleaner{collections: collections}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, retention.ErrCollectionFenceLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want fence loss", processed, err)
	}
	job := collections.claimed[0]
	if len(cleaner.snapshot()) != 0 || job.finalizations != 0 || job.failures != 0 {
		t.Fatalf("cleanup/finalization/failure calls = (%d, %d, %d), want none", len(cleaner.snapshot()), job.finalizations, job.failures)
	}
}

func TestWorkerDefersCollectionAsADurableWaitWithoutReportingFailure(t *testing.T) {
	deferred := retention.Classified(errors.New("Agent Turn recovery is unsettled"), retention.ErrCollectionDeferred)
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{authorizeErr: deferred, retryScheduled: true}}}
	cleaner := &fakeCleaner{collections: collections}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, 3*time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want an acknowledged wait", processed, err)
	}
	job := collections.claimed[0]
	if len(cleaner.snapshot()) != 0 || job.finalizations != 0 || job.failures != 1 || !job.retryable || job.retryDelay != 3*time.Millisecond {
		t.Fatalf("cleanup/finalization/failures = (%d, %d, %d), retryable %t, delay %s; want one retryable acknowledgement",
			len(cleaner.snapshot()), job.finalizations, job.failures, job.retryable, job.retryDelay)
	}
}

func TestWorkerReportsADeferralWhoseRetryWasNotScheduled(t *testing.T) {
	deferred := retention.Classified(errors.New("Agent Turn result is pending"), retention.ErrCollectionDeferred)
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{authorizeErr: deferred, retryScheduled: false}}}
	worker := newRetentionWorker(t, collections, &fakeCleaner{collections: collections}, time.Second, time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, retention.ErrCollectionDeferred) {
		t.Fatalf("ProcessNext() = (%t, %v), want the exhausted deferral reported", processed, err)
	}
	if job := collections.claimed[0]; job.failures != 1 || !job.retryable {
		t.Fatalf("AcknowledgeFailure() = %d calls, retryable %t; want one retryable acknowledgement", job.failures, job.retryable)
	}
}

func TestWorkerAcknowledgesAPermanentCollectionFailureWithoutRetry(t *testing.T) {
	permanent := retention.Classified(errors.New("collection generation is incomplete"), retention.ErrCollectionPermanent)
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{authorizeErr: permanent, retryScheduled: true}}}
	cleaner := &fakeCleaner{collections: collections}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, retention.ErrCollectionPermanent) {
		t.Fatalf("ProcessNext() = (%t, %v), want the permanent failure", processed, err)
	}
	job := collections.claimed[0]
	if len(cleaner.snapshot()) != 0 || job.failures != 1 || job.retryable {
		t.Fatalf("cleanup %d, AcknowledgeFailure() = %d calls retryable %t; want one terminal acknowledgement", len(cleaner.snapshot()), job.failures, job.retryable)
	}
}

func TestWorkerHeartbeatFenceLossCancelsCleanupWithoutFinalizationOrAcknowledgement(t *testing.T) {
	leaseLost := retention.Classified(errors.New("job lease lost"), retention.ErrCollectionFenceLost)
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{targets: collectionTargets(), heartbeatErr: leaseLost}}}
	cleaner := &fakeCleaner{collections: collections, blockUntilCanceled: true}
	worker := newRetentionWorker(t, collections, cleaner, 100*time.Millisecond, time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, retention.ErrCollectionFenceLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want lease loss", processed, err)
	}
	job := collections.claimed[0]
	if !cleaner.wasCanceled() || job.heartbeatCount() == 0 || job.finalizations != 0 || job.failures != 0 {
		t.Fatalf("canceled/heartbeats/finalizations/failures = (%t, %d, %d, %d)", cleaner.wasCanceled(), job.heartbeatCount(), job.finalizations, job.failures)
	}
	if job.heartbeatExtension != 100*time.Millisecond {
		t.Fatalf("Heartbeat() extension = %s, want the lease duration", job.heartbeatExtension)
	}
}

func TestWorkerRetriesAnAmbiguousFinalizationAfterConfirmingEveryTarget(t *testing.T) {
	collections := &fakeCollections{jobs: []*fakeCollectionJob{{targets: collectionTargets(), finalizeErr: errors.New("commit outcome unknown"), retryScheduled: true}}}
	cleaner := &fakeCleaner{collections: collections}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, 3*time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || err == nil {
		t.Fatalf("ProcessNext() = (%t, %v), want the commit ambiguity", processed, err)
	}
	job := collections.claimed[0]
	if job.finalizations != 1 || job.failures != 1 || !job.retryable {
		t.Fatalf("finalizations/failures/retryable = (%d, %d, %t)", job.finalizations, job.failures, job.retryable)
	}
	if len(cleaner.snapshot()) != 2 {
		t.Fatalf("CollectParticipant() calls = %d, want every Assignment collected before finalization", len(cleaner.snapshot()))
	}
}

func TestWorkerReturnsIdleWithoutAClaim(t *testing.T) {
	collections := &fakeCollections{}
	cleaner := &fakeCleaner{collections: collections}
	worker := newRetentionWorker(t, collections, cleaner, time.Second, time.Millisecond)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || processed || len(cleaner.snapshot()) != 0 {
		t.Fatalf("ProcessNext() = (%t, %v), cleanup %d; want idle", processed, err, len(cleaner.snapshot()))
	}
}

func TestWorkerReturnsClaimFailure(t *testing.T) {
	claimErr := errors.New("database unavailable")
	collections := &fakeCollections{claimErr: claimErr}
	worker := newRetentionWorker(t, collections, &fakeCleaner{collections: collections}, time.Second, time.Millisecond)

	if processed, err := worker.ProcessNext(context.Background()); processed || !errors.Is(err, claimErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want the claim failure", processed, err)
	}
}

func TestNewWorkerValidatesItsComposition(t *testing.T) {
	valid := retention.WorkerConfig{
		ClaimOwner: "retention-worker", LeaseDuration: 2 * time.Microsecond,
		HeartbeatInterval: time.Microsecond, IdlePollInterval: time.Microsecond,
		RetryDelay: time.Microsecond,
	}
	if _, err := retention.NewWorker(&fakeCollections{}, &fakeCleaner{}, valid); err != nil {
		t.Fatalf("NewWorker() with a valid composition error = %v", err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*retention.WorkerConfig)
	}{
		{name: "empty owner", mutate: func(config *retention.WorkerConfig) { config.ClaimOwner = " " }},
		{name: "zero lease", mutate: func(config *retention.WorkerConfig) { config.LeaseDuration = 0 }},
		{name: "zero heartbeat", mutate: func(config *retention.WorkerConfig) { config.HeartbeatInterval = 0 }},
		{name: "heartbeat equals lease", mutate: func(config *retention.WorkerConfig) { config.HeartbeatInterval = config.LeaseDuration }},
		{name: "zero poll", mutate: func(config *retention.WorkerConfig) { config.IdlePollInterval = 0 }},
		{name: "zero retry", mutate: func(config *retention.WorkerConfig) { config.RetryDelay = 0 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			test.mutate(&config)
			if _, err := retention.NewWorker(&fakeCollections{}, &fakeCleaner{}, config); err == nil {
				t.Fatal("NewWorker() error = nil, want a validation error")
			}
		})
	}
	var nilCollections *fakeCollections
	if _, err := retention.NewWorker(nilCollections, &fakeCleaner{}, valid); err == nil {
		t.Fatal("NewWorker() with typed nil Collections error = nil")
	}
	var nilCleaner *fakeCleaner
	if _, err := retention.NewWorker(&fakeCollections{}, nilCleaner, valid); err == nil {
		t.Fatal("NewWorker() with typed nil Cleaner error = nil")
	}
}

func newRetentionWorker(t *testing.T, collections *fakeCollections, cleaner *fakeCleaner, lease, retry time.Duration) *retention.Worker {
	t.Helper()
	heartbeat := max(lease/5, time.Microsecond)
	worker, err := retention.NewWorker(collections, cleaner, retention.WorkerConfig{
		ClaimOwner: "retention-worker", LeaseDuration: lease, HeartbeatInterval: heartbeat,
		IdlePollInterval: time.Millisecond, RetryDelay: retry,
	})
	if err != nil {
		t.Fatalf("NewWorker() error = %v", err)
	}
	return worker
}

func collectedPath(assignmentID string) string {
	return "assignment-" + assignmentID + "/runtime-state"
}

func collectionTargets() []retention.CleanupTarget {
	return []retention.CleanupTarget{
		{AssignmentID: collectedAssignmentOne, RuntimeStatePath: collectedPath(collectedAssignmentOne), RuntimeImageDigest: "sha256:one"},
		{AssignmentID: collectedAssignmentOne, SessionID: collectedSessionOne, RuntimeStatePath: collectedPath(collectedAssignmentOne), RuntimeImageDigest: "sha256:one"},
		{AssignmentID: collectedAssignmentTwo, RuntimeStatePath: collectedPath(collectedAssignmentTwo), RuntimeImageDigest: "sha256:two"},
	}
}

// fakeCollections hands out its jobs in order, one per claim.
type fakeCollections struct {
	mutex    sync.Mutex
	jobs     []*fakeCollectionJob
	claimed  []*fakeCollectionJob
	claimErr error
	owner    string
	lease    time.Duration
}

func (collections *fakeCollections) ClaimCollection(_ context.Context, owner string, lease time.Duration) (retention.CollectionJob, bool, error) {
	collections.mutex.Lock()
	defer collections.mutex.Unlock()
	collections.owner, collections.lease = owner, lease
	if collections.claimErr != nil {
		return nil, false, collections.claimErr
	}
	if len(collections.jobs) == 0 {
		return nil, false, nil
	}
	job := collections.jobs[0]
	collections.jobs = collections.jobs[1:]
	collections.claimed = append(collections.claimed, job)
	return job, true, nil
}

func (collections *fakeCollections) authorized() bool {
	collections.mutex.Lock()
	defer collections.mutex.Unlock()
	if len(collections.claimed) == 0 {
		return false
	}
	job := collections.claimed[len(collections.claimed)-1]
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.authorized
}

type fakeCollectionJob struct {
	mutex sync.Mutex

	targets            []retention.CleanupTarget
	authorizeErr       error
	authorizations     int
	authorized         bool
	heartbeats         int
	heartbeatExtension time.Duration
	heartbeatErr       error
	finalizations      int
	finalized          []retention.CleanupTarget
	finalizeErr        error
	failures           int
	retryable          bool
	retryDelay         time.Duration
	retryScheduled     bool
}

func (job *fakeCollectionJob) Heartbeat(_ context.Context, extension time.Duration) error {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.heartbeats++
	job.heartbeatExtension = extension
	return job.heartbeatErr
}

func (job *fakeCollectionJob) heartbeatCount() int {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.heartbeats
}

func (job *fakeCollectionJob) Authorize(context.Context) ([]retention.CleanupTarget, error) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.authorizations++
	if job.authorizeErr != nil {
		return nil, job.authorizeErr
	}
	job.authorized = true
	return slices.Clone(job.targets), nil
}

func (job *fakeCollectionJob) Finalize(_ context.Context, targets []retention.CleanupTarget) error {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.finalizations++
	job.finalized = slices.Clone(targets)
	return job.finalizeErr
}

func (job *fakeCollectionJob) AcknowledgeFailure(_ context.Context, _ error, retryable bool, delay time.Duration) (bool, error) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.failures++
	job.retryable, job.retryDelay = retryable, delay
	return retryable && job.retryScheduled, nil
}

type fakeCleaner struct {
	mutex              sync.Mutex
	collections        *fakeCollections
	calls              []string
	results            []error
	unauthorized       bool
	blockUntilCanceled bool
	canceled           bool
}

func (cleaner *fakeCleaner) CollectParticipant(ctx context.Context, assignmentID string) error {
	authorized := cleaner.collections != nil && cleaner.collections.authorized()
	cleaner.mutex.Lock()
	cleaner.calls = append(cleaner.calls, assignmentID)
	cleaner.unauthorized = cleaner.unauthorized || !authorized
	block := cleaner.blockUntilCanceled
	var result error
	if len(cleaner.results) != 0 {
		result = cleaner.results[0]
		cleaner.results = cleaner.results[1:]
	}
	cleaner.mutex.Unlock()
	if block {
		<-ctx.Done()
		cleaner.mutex.Lock()
		cleaner.canceled = true
		cleaner.mutex.Unlock()
		return ctx.Err()
	}
	return result
}

func (cleaner *fakeCleaner) snapshot() []string {
	cleaner.mutex.Lock()
	defer cleaner.mutex.Unlock()
	return slices.Clone(cleaner.calls)
}

func (cleaner *fakeCleaner) wasCanceled() bool {
	cleaner.mutex.Lock()
	defer cleaner.mutex.Unlock()
	return cleaner.canceled
}
