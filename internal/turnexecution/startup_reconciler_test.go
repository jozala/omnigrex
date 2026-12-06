package turnexecution_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestReconcilerRecoversExpiredTurnsBeforeLeavingTheirProcessesForRecoveryWorkers(t *testing.T) {
	expiredWithProcess := runtimeIdentity(1)
	expiredAbsent := runtimeIdentity(2)
	live := runtimeIdentity(3)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		expiredWithProcess: turnexecution.RuntimeExpired,
		expiredAbsent:      turnexecution.RuntimeExpired,
		live:               turnexecution.RuntimeLive,
	})
	runtimes := newFakeRuntimes(
		[]execution.ManagedProcess{
			{Identity: expiredWithProcess, Resource: "expired"},
			{Identity: live, Resource: "live"},
		}, nil, nil,
	)
	reconciler := newReconciler(t, turns, runtimes)

	result, err := reconciler.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if result.RecoveredAgentTurns != 2 || result.RemovedRuntimeIdentities != 0 || result.Passes != 3 {
		t.Fatalf("Reconcile() result = %#v", result)
	}
	if turns.disposition(expiredWithProcess) != turnexecution.RuntimeRecovery ||
		turns.disposition(expiredAbsent) != turnexecution.RuntimeRecovery ||
		turns.disposition(live) != turnexecution.RuntimeLive {
		t.Fatalf("durable dispositions after recovery = %#v", turns.states)
	}
	if len(runtimes.ensureAbsentCalls) != 0 || len(runtimes.ensureMalformedCalls) != 0 {
		t.Fatalf("recovery/live Runtime Processes were cleaned directly: %#v %#v", runtimes.ensureAbsentCalls, runtimes.ensureMalformedCalls)
	}
}

func TestReconcilerRemovesTerminalUnknownActiveDuplicateAndMalformedProcesses(t *testing.T) {
	terminal := runtimeIdentity(10)
	active := runtimeIdentity(11)
	unknown := runtimeIdentity(12)
	duplicate := runtimeIdentity(13)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		terminal:  turnexecution.RuntimeTerminal,
		active:    turnexecution.RuntimeActive,
		duplicate: turnexecution.RuntimeTerminal,
	})
	runtimes := newFakeRuntimes(
		[]execution.ManagedProcess{
			{Identity: terminal, Resource: "terminal"},
			{Identity: active, Resource: "active"},
			{Identity: unknown, Resource: "unknown"},
		},
		[]execution.DuplicateProcesses{{Identity: duplicate, Resources: []string{"duplicate-a", "duplicate-b"}}},
		[]execution.MalformedProcess{{Resource: "malformed", Reason: "invalid_execution_epoch"}},
	)
	reconciler := newReconciler(t, turns, runtimes)

	result, err := reconciler.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if result.RemovedRuntimeIdentities != 4 || result.RemovedMalformedProcesses != 1 || result.Passes != 3 {
		t.Fatalf("Reconcile() result = %#v", result)
	}
	if runtimes.exactCalls(duplicate) != 1 {
		t.Fatalf("duplicate EnsureAbsent() calls = %d, want one exact cleanup", runtimes.exactCalls(duplicate))
	}
	if len(runtimes.processes) != 0 || len(runtimes.duplicates) != 0 || len(runtimes.malformed) != 0 {
		t.Fatalf("remaining Runtime Processes = %#v %#v %#v", runtimes.processes, runtimes.duplicates, runtimes.malformed)
	}
}

func TestReconcilerIdempotentRerunDoesNotAdoptOrCleanRecoveryProcess(t *testing.T) {
	identity := runtimeIdentity(20)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		identity: turnexecution.RuntimeRecovery,
	})
	runtimes := newFakeRuntimes([]execution.ManagedProcess{{Identity: identity, Resource: "stale"}}, nil, nil)
	reconciler := newReconciler(t, turns, runtimes)

	for attempt := range 2 {
		result, err := reconciler.Reconcile(context.Background())
		if err != nil || result.RecoveredAgentTurns != 0 || result.RemovedRuntimeIdentities != 0 || result.Passes != 2 {
			t.Fatalf("Reconcile() rerun %d = (%#v, %v)", attempt, result, err)
		}
	}
	if len(runtimes.ensureAbsentCalls) != 0 {
		t.Fatalf("recovery Runtime Process cleanup calls = %#v", runtimes.ensureAbsentCalls)
	}
}

func TestReconcilerFencesLiveDuplicatesBeforeCleanupAndConverges(t *testing.T) {
	identity := runtimeIdentity(21)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		identity: turnexecution.RuntimeLive,
	})
	runtimes := newFakeRuntimes(nil, []execution.DuplicateProcesses{{
		Identity: identity, Resources: []string{"live-a", "live-b"},
	}}, nil)
	reconciler := newReconciler(t, turns, runtimes)

	result, err := reconciler.Reconcile(context.Background())
	if err != nil || result.Passes != 3 || result.RemovedRuntimeIdentities != 1 {
		t.Fatalf("Reconcile() live duplicates = (%#v, %v), want converged cleanup", result, err)
	}
	if turns.disposition(identity) != turnexecution.RuntimeRecovery || turns.recoveryCount() != 1 ||
		runtimes.exactCalls(identity) != 1 || len(runtimes.duplicates) != 0 {
		t.Fatalf("live duplicate recovery = disposition %s, recoveries %d, cleanup calls %d, remaining %#v",
			turns.disposition(identity), turns.recoveryCount(), runtimes.exactCalls(identity), runtimes.duplicates)
	}
}

func TestReconcilerCleansEveryDuplicateUnderExistingRecoveryBarrier(t *testing.T) {
	identity := runtimeIdentity(22)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		identity: turnexecution.RuntimeRecovery,
	})
	runtimes := newFakeRuntimes(nil, []execution.DuplicateProcesses{{
		Identity: identity, Resources: []string{"recovery-a", "recovery-b"},
	}}, nil)
	reconciler := newReconciler(t, turns, runtimes)

	result, err := reconciler.Reconcile(context.Background())
	if err != nil || result.RemovedRuntimeIdentities != 1 || runtimes.exactCalls(identity) != 1 ||
		len(runtimes.duplicates) != 0 || turns.recoveryCount() != 0 {
		t.Fatalf("Reconcile() recovery duplicates = (%#v, %v), cleanup calls %d, remaining %#v, recoveries %d",
			result, err, runtimes.exactCalls(identity), runtimes.duplicates, turns.recoveryCount())
	}
}

func TestReconcilerCleanupKeepsLiveIdentityThatDiffersOnlyByRuntimeProfile(t *testing.T) {
	live := runtimeIdentity(25)
	staleProfile := live
	staleProfile.RuntimeProfileVersion = "v0"
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		live: turnexecution.RuntimeLive,
	})
	runtimes := newFakeRuntimes([]execution.ManagedProcess{
		{Identity: live, Resource: "live"},
		{Identity: staleProfile, Resource: "stale-profile"},
	}, nil, nil)
	reconciler := newReconciler(t, turns, runtimes)

	if _, err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(runtimes.processes) != 1 || runtimes.processes[0].Identity != live || runtimes.exactCalls(staleProfile) != 1 {
		t.Fatalf("remaining Runtime Processes = %#v, cleanup calls %#v", runtimes.processes, runtimes.ensureAbsentCalls)
	}
}

func TestConcurrentReconcilersConvergeWithoutCleaningLiveOrRecoveryProcesses(t *testing.T) {
	expired := runtimeIdentity(30)
	live := runtimeIdentity(31)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		expired: turnexecution.RuntimeExpired,
		live:    turnexecution.RuntimeLive,
	})
	runtimes := newFakeRuntimes([]execution.ManagedProcess{
		{Identity: expired, Resource: "expired"},
		{Identity: live, Resource: "live"},
	}, nil, nil)
	reconcilers := []*turnexecution.Reconciler{newReconciler(t, turns, runtimes), newReconciler(t, turns, runtimes)}
	start := make(chan struct{})
	errorsFound := make(chan error, len(reconcilers))
	var wait sync.WaitGroup
	for _, reconciler := range reconcilers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := reconciler.Reconcile(context.Background())
			errorsFound <- err
		}()
	}
	close(start)
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		if err != nil {
			t.Fatalf("concurrent Reconcile() error = %v", err)
		}
	}
	if turns.recoveries != 1 || turns.disposition(expired) != turnexecution.RuntimeRecovery {
		t.Fatalf("expired Turn recoveries = %d, disposition %s", turns.recoveries, turns.disposition(expired))
	}
	if len(runtimes.ensureAbsentCalls) != 0 {
		t.Fatalf("concurrent cleanup calls = %#v", runtimes.ensureAbsentCalls)
	}
}

func TestConcurrentReconcilersCleanRecoveryDuplicatesWithoutRemovingValidLiveProcess(t *testing.T) {
	duplicate := runtimeIdentity(32)
	live := runtimeIdentity(33)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		duplicate: turnexecution.RuntimeRecovery,
		live:      turnexecution.RuntimeLive,
	})
	runtimes := newFakeRuntimes([]execution.ManagedProcess{{Identity: live, Resource: "live"}},
		[]execution.DuplicateProcesses{{Identity: duplicate, Resources: []string{"recovery-a", "recovery-b"}}}, nil)
	reconcilers := []*turnexecution.Reconciler{newReconciler(t, turns, runtimes), newReconciler(t, turns, runtimes)}
	start := make(chan struct{})
	errorsFound := make(chan error, len(reconcilers))
	var wait sync.WaitGroup
	for _, reconciler := range reconcilers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := reconciler.Reconcile(context.Background())
			errorsFound <- err
		}()
	}
	close(start)
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		if err != nil {
			t.Fatalf("concurrent Reconcile() error = %v", err)
		}
	}
	if runtimes.exactCalls(duplicate) == 0 || runtimes.exactCalls(live) != 0 ||
		len(runtimes.duplicates) != 0 || len(runtimes.processes) != 1 || runtimes.processes[0].Identity != live {
		t.Fatalf("concurrent cleanup calls duplicate/live = (%d, %d), remaining %#v %#v",
			runtimes.exactCalls(duplicate), runtimes.exactCalls(live), runtimes.duplicates, runtimes.processes)
	}
}

func TestReconcilerLeavesDuplicatesWhoseFenceWasLostToAConcurrentOwnerUntilReclassified(t *testing.T) {
	identity := runtimeIdentity(23)
	// The live owner finished between classification and the duplicate fence.
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{identity: turnexecution.RuntimeTerminal})
	turns.stale = map[execution.Key]turnexecution.RuntimeDisposition{identity: turnexecution.RuntimeLive}
	runtimes := newFakeRuntimes(nil, []execution.DuplicateProcesses{{Identity: identity, Resources: []string{"raced-a", "raced-b"}}}, nil)
	reconciler := newReconciler(t, turns, runtimes)

	result, err := reconciler.Reconcile(context.Background())
	if err != nil || result.Passes != 4 || result.RemovedRuntimeIdentities != 1 || result.RecoveredAgentTurns != 0 {
		t.Fatalf("Reconcile() after a lost duplicate fence = (%#v, %v), want cleanup only after reclassification", result, err)
	}
	if runtimes.exactCalls(identity) != 1 || turns.recoveryCount() != 0 || turns.disposition(identity) != turnexecution.RuntimeTerminal {
		t.Fatalf("lost fence cleanup calls %d, recoveries %d, disposition %s", runtimes.exactCalls(identity), turns.recoveryCount(), turns.disposition(identity))
	}
}

func TestReconcilerKeepsProcessesOfAnOwnerThatRenewedBeforeExpiredFencing(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(map[bool]string{false: "single process", true: "duplicates"}[duplicate], func(t *testing.T) {
			identity := runtimeIdentity(24)
			// The owner renewed its lease between classification and fencing.
			turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{identity: turnexecution.RuntimeLive})
			turns.stale = map[execution.Key]turnexecution.RuntimeDisposition{identity: turnexecution.RuntimeExpired}
			var runtimes *fakeRuntimes
			if duplicate {
				runtimes = newFakeRuntimes(nil, []execution.DuplicateProcesses{{Identity: identity, Resources: []string{"renewed-a", "renewed-b"}}}, nil)
			} else {
				runtimes = newFakeRuntimes([]execution.ManagedProcess{{Identity: identity, Resource: "renewed"}}, nil, nil)
			}
			reconciler := newReconciler(t, turns, runtimes)

			result, err := reconciler.Reconcile(context.Background())
			if err != nil {
				t.Fatalf("Reconcile() after a renewed owner = (%#v, %v)", result, err)
			}
			if !duplicate {
				if result.Passes != 2 || result.RemovedRuntimeIdentities != 0 || len(runtimes.ensureAbsentCalls) != 0 ||
					turns.recoveryCount() != 0 || turns.disposition(identity) != turnexecution.RuntimeLive {
					t.Fatalf("renewed live process = %#v, cleanup %v, recoveries %d, disposition %s",
						result, runtimes.ensureAbsentCalls, turns.recoveryCount(), turns.disposition(identity))
				}
				return
			}
			// A renewed owner's duplicates are fenced through the live path on the next pass.
			if result.Passes != 4 || result.RemovedRuntimeIdentities != 1 || runtimes.exactCalls(identity) != 1 ||
				turns.recoveryCount() != 1 || turns.disposition(identity) != turnexecution.RuntimeRecovery {
				t.Fatalf("renewed duplicates = %#v, cleanup calls %d, recoveries %d, disposition %s",
					result, runtimes.exactCalls(identity), turns.recoveryCount(), turns.disposition(identity))
			}
		})
	}
}

func TestReconcilerHonorsCancellationAndBoundsPersistentChurn(t *testing.T) {
	turns := newFakeTurnStore(nil)
	runtimes := newFakeRuntimes(nil, nil, nil)
	reconciler := newReconciler(t, turns, runtimes)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := reconciler.Reconcile(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Reconcile() canceled error = %v", err)
	}

	malformed := execution.MalformedProcess{Resource: "persistent", Reason: "incomplete_identity"}
	churning := &persistentMalformedRuntimes{malformed: malformed}
	bounded, err := turnexecution.NewReconciler(turns, churning, churning, churning, turnexecution.ReconcilerOptions{
		MaxPasses: 2, MaxRuntimeProcesses: 10, MaxRecoveries: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := bounded.Reconcile(context.Background()); !errors.Is(err, turnexecution.ErrReconciliationUnstable) || result.Passes != 2 {
		t.Fatalf("bounded Reconcile() = (%#v, %v)", result, err)
	}
}

func TestReconcilerAllowsExactRecoveryBoundAndDoesNotRecoverBeyondIt(t *testing.T) {
	first := runtimeIdentity(40)
	second := runtimeIdentity(41)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		first: turnexecution.RuntimeExpired,
	})
	runtimes := newFakeRuntimes(nil, nil, nil)
	exact, err := turnexecution.NewReconciler(turns, runtimes, runtimes, runtimes, turnexecution.ReconcilerOptions{
		MaxPasses: 4, MaxRuntimeProcesses: 10, MaxRecoveries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := exact.Reconcile(context.Background()); err != nil || result.RecoveredAgentTurns != 1 {
		t.Fatalf("exact-bound Reconcile() = (%#v, %v)", result, err)
	}

	turns = newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		first: turnexecution.RuntimeExpired, second: turnexecution.RuntimeExpired,
	})
	overflow, err := turnexecution.NewReconciler(turns, runtimes, runtimes, runtimes, turnexecution.ReconcilerOptions{
		MaxPasses: 4, MaxRuntimeProcesses: 10, MaxRecoveries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := overflow.Reconcile(context.Background())
	if !errors.Is(err, turnexecution.ErrReconciliationUnstable) || result.RecoveredAgentTurns != 1 || turns.recoveries != 1 {
		t.Fatalf("overflow Reconcile() = (%#v, %v), durable recoveries %d", result, err, turns.recoveries)
	}
}

func TestMonitorLeavesLiveTurnUntouchedThenRecoversItAfterExpiry(t *testing.T) {
	identity := runtimeIdentity(50)
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		identity: turnexecution.RuntimeLive,
	})
	monitor, err := turnexecution.NewMonitor(turns, turnexecution.MonitorOptions{
		PollInterval: time.Millisecond, MaxRecoveriesPerPoll: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- monitor.Run(ctx) }()
	time.Sleep(5 * time.Millisecond)
	if turns.disposition(identity) != turnexecution.RuntimeLive || turns.recoveryCount() != 0 {
		t.Fatalf("live Turn changed before expiry: %s with %d recoveries", turns.disposition(identity), turns.recoveryCount())
	}
	turns.mu.Lock()
	turns.states[identity] = turnexecution.RuntimeExpired
	turns.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for turns.disposition(identity) != turnexecution.RuntimeRecovery && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if turns.disposition(identity) != turnexecution.RuntimeRecovery || turns.recoveryCount() != 1 {
		t.Fatalf("expired Turn was not periodically recovered: %s with %d recoveries", turns.disposition(identity), turns.recoveryCount())
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() cancellation error = %v", err)
	}
}

func TestConcurrentMonitorsRecoverEachExpiredTurnOnce(t *testing.T) {
	turns := newFakeTurnStore(map[execution.Key]turnexecution.RuntimeDisposition{
		runtimeIdentity(60): turnexecution.RuntimeExpired,
		runtimeIdentity(61): turnexecution.RuntimeExpired,
	})
	monitors := make([]*turnexecution.Monitor, 2)
	for index := range monitors {
		monitor, err := turnexecution.NewMonitor(turns, turnexecution.MonitorOptions{
			PollInterval: time.Millisecond, MaxRecoveriesPerPoll: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		monitors[index] = monitor
	}
	start := make(chan struct{})
	results := make(chan error, len(monitors))
	for _, monitor := range monitors {
		go func() {
			<-start
			_, err := monitor.Reconcile(context.Background())
			results <- err
		}()
	}
	close(start)
	for range monitors {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if turns.recoveries != 2 {
		t.Fatalf("concurrent monitor recoveries = %d, want 2", turns.recoveries)
	}
}

func newReconciler(t *testing.T, turns turnexecution.RuntimeAuthority, runtimes *fakeRuntimes) *turnexecution.Reconciler {
	t.Helper()
	reconciler, err := turnexecution.NewReconciler(turns, runtimes, runtimes, runtimes, turnexecution.ReconcilerOptions{
		MaxPasses: 10, MaxRuntimeProcesses: 100, MaxRecoveries: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	return reconciler
}

func runtimeIdentity(number int) execution.Key {
	return execution.Key{
		AssignmentID:          fmt.Sprintf("10000000-0000-4000-8000-%012d", number),
		AgentSessionID:        fmt.Sprintf("20000000-0000-4000-8000-%012d", number),
		AgentTurnID:           fmt.Sprintf("30000000-0000-4000-8000-%012d", number),
		ExecutionEpoch:        int64(number + 1),
		RuntimeProfileName:    "pi-rpc",
		RuntimeProfileVersion: "v1",
	}
}

type fakeTurnStore struct {
	mu         sync.Mutex
	states     map[execution.Key]turnexecution.RuntimeDisposition
	recoveries int
	// stale holds one outdated classification per identity, modelling an
	// owner whose state changes between classification and fencing.
	stale map[execution.Key]turnexecution.RuntimeDisposition
}

func newFakeTurnStore(states map[execution.Key]turnexecution.RuntimeDisposition) *fakeTurnStore {
	return &fakeTurnStore{states: states}
}

func (turns *fakeTurnStore) RecoverNextExpired(context.Context) (bool, error) {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	for identity, disposition := range turns.states {
		if disposition == turnexecution.RuntimeExpired {
			turns.states[identity] = turnexecution.RuntimeRecovery
			turns.recoveries++
			return true, nil
		}
	}
	return false, nil
}

func (turns *fakeTurnStore) HasRecoverableExpired(context.Context) (bool, error) {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	for _, disposition := range turns.states {
		if disposition == turnexecution.RuntimeExpired {
			return true, nil
		}
	}
	return false, nil
}

func (turns *fakeTurnStore) ClassifyRuntime(_ context.Context, identity execution.Key) (turnexecution.RuntimeDisposition, bool, error) {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	if disposition, ok := turns.stale[identity]; ok {
		delete(turns.stale, identity)
		return disposition, true, nil
	}
	disposition, found := turns.states[identity]
	return disposition, found, nil
}

func (turns *fakeTurnStore) FenceDuplicateRuntime(_ context.Context, identity execution.Key) error {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	disposition, found := turns.states[identity]
	if !found {
		return errFenceLost
	}
	if disposition == turnexecution.RuntimeRecovery {
		return nil
	}
	if disposition != turnexecution.RuntimeLive {
		return errFenceLost
	}
	turns.states[identity] = turnexecution.RuntimeRecovery
	turns.recoveries++
	return nil
}

func (turns *fakeTurnStore) RecoverExpired(_ context.Context, key execution.Key) error {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	for identity, disposition := range turns.states {
		if identity.AgentTurnID != key.AgentTurnID || identity.ExecutionEpoch != key.ExecutionEpoch {
			continue
		}
		if disposition == turnexecution.RuntimeRecovery {
			return nil
		}
		if disposition != turnexecution.RuntimeExpired {
			return fmt.Errorf("recover: %w", turnexecution.ErrExecutionNotExpired)
		}
		turns.states[identity] = turnexecution.RuntimeRecovery
		turns.recoveries++
		return nil
	}
	return errFenceLost
}

// errFenceLost is the durable authority's classified loss of the execution fence.
var errFenceLost = fmt.Errorf("%w: agent turn fence lost", execution.ErrAuthorityLost)

func (turns *fakeTurnStore) disposition(identity execution.Key) turnexecution.RuntimeDisposition {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	return turns.states[identity]
}

func (turns *fakeTurnStore) recoveryCount() int {
	turns.mu.Lock()
	defer turns.mu.Unlock()
	return turns.recoveries
}

type fakeRuntimes struct {
	mu                   sync.Mutex
	processes            []execution.ManagedProcess
	duplicates           []execution.DuplicateProcesses
	malformed            []execution.MalformedProcess
	ensureAbsentCalls    []execution.Key
	ensureMalformedCalls []execution.MalformedProcess
}

func newFakeRuntimes(processes []execution.ManagedProcess, duplicates []execution.DuplicateProcesses, malformed []execution.MalformedProcess) *fakeRuntimes {
	return &fakeRuntimes{processes: processes, duplicates: duplicates, malformed: malformed}
}

func (runtimes *fakeRuntimes) List(context.Context) (execution.Snapshot, error) {
	runtimes.mu.Lock()
	defer runtimes.mu.Unlock()
	return execution.Snapshot{
		Processes:  append([]execution.ManagedProcess(nil), runtimes.processes...),
		Duplicates: append([]execution.DuplicateProcesses(nil), runtimes.duplicates...),
		Malformed:  append([]execution.MalformedProcess(nil), runtimes.malformed...),
	}, nil
}

func (runtimes *fakeRuntimes) EnsureOrphansAbsent(ctx context.Context, identity execution.Key, _ []string) error {
	return runtimes.EnsureAbsent(ctx, identity)
}

func (runtimes *fakeRuntimes) EnsureAbsent(_ context.Context, identity execution.Key) error {
	runtimes.mu.Lock()
	defer runtimes.mu.Unlock()
	runtimes.ensureAbsentCalls = append(runtimes.ensureAbsentCalls, identity)
	processes := runtimes.processes[:0]
	for _, process := range runtimes.processes {
		if process.Identity != identity {
			processes = append(processes, process)
		}
	}
	runtimes.processes = processes
	duplicates := runtimes.duplicates[:0]
	for _, duplicate := range runtimes.duplicates {
		if duplicate.Identity != identity {
			duplicates = append(duplicates, duplicate)
		}
	}
	runtimes.duplicates = duplicates
	return nil
}

func (runtimes *fakeRuntimes) EnsureMalformedAbsent(_ context.Context, malformed execution.MalformedProcess) error {
	runtimes.mu.Lock()
	defer runtimes.mu.Unlock()
	runtimes.ensureMalformedCalls = append(runtimes.ensureMalformedCalls, malformed)
	remaining := runtimes.malformed[:0]
	for _, candidate := range runtimes.malformed {
		if candidate != malformed {
			remaining = append(remaining, candidate)
		}
	}
	runtimes.malformed = remaining
	return nil
}

func (runtimes *fakeRuntimes) exactCalls(identity execution.Key) int {
	runtimes.mu.Lock()
	defer runtimes.mu.Unlock()
	count := 0
	for _, candidate := range runtimes.ensureAbsentCalls {
		if candidate == identity {
			count++
		}
	}
	return count
}

type persistentMalformedRuntimes struct {
	malformed execution.MalformedProcess
}

func (runtimes *persistentMalformedRuntimes) List(context.Context) (execution.Snapshot, error) {
	return execution.Snapshot{Malformed: []execution.MalformedProcess{runtimes.malformed}}, nil
}

func (*persistentMalformedRuntimes) EnsureAbsent(context.Context, execution.Key) error {
	return nil
}
func (*persistentMalformedRuntimes) EnsureOrphansAbsent(context.Context, execution.Key, []string) error {
	return nil
}

func (*persistentMalformedRuntimes) EnsureMalformedAbsent(context.Context, execution.MalformedProcess) error {
	return nil
}
