package microsandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
)

func TestStopWorkerRecoversLostRemovalAcknowledgementWithSealedCapture(t *testing.T) {
	ctx := t.Context()
	backend, driver, ledger := testBackend(t)
	request := testRequest()
	engine, err := backend.New(request, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Create(ctx, request, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := backend.EnsureKeyStopped(ctx, request.Key); err != nil {
		t.Fatal(err)
	}
	if !ledger.records[request.Key].CreationSettled || driver.resources[nameFor(request.Key)].Status != "Stopped" {
		t.Fatal("fixture did not settle creation and confirm the main VM stopped")
	}

	// This logical receipt represents terminal evidence sealed before removal.
	// Capture below only loads it, like Lifecycle.Capture's CaptureLedger path;
	// it cannot obtain fresh evidence from the missing VM.
	sealed := execution.CaptureRef{Request: execution.CaptureRequest{
		Workspace: execution.WorkspaceRef{Key: request.Key}, OperationID: request.Key.AgentTurnID,
		Purpose: execution.TerminalCapture,
	}, SHA256: strings.Repeat("a", 64)}
	workspaces := &sealedStopWorkerWorkspace{sealed: sealed}
	// The provider removed the resource, but the caller lost the reply before
	// persisting Removed. Preserve the native journal's settled stop receipt.
	delete(driver.resources, nameFor(request.Key))
	if err := backend.locked(ctx, request.Key, func(record *operation) error {
		if !record.Created || !record.Stopped || record.Removed || record.ResourceID == "" {
			t.Fatalf("lost-removal fixture has no pending acknowledgement: %+v", record)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertStopWorkerMissingExitUnknown(t, backend, request.Key)

	// Scratch cleanup must receive the native absence receipt, not merely an
	// empty inventory or an unknown exit observation.
	workspaces.beforeCleanup = func(ctx context.Context) error {
		return backend.locked(ctx, request.Key, func(record *operation) error {
			if !record.Stopped || !record.Removed {
				return execution.ErrUnknownEffect
			}
			return nil
		})
	}
	durable, worker := newNativeStopWorker(t, backend, request.Key, workspaces)
	processed, err := worker.ProcessNext(ctx)
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want successful removal reconciliation", processed, err)
	}
	if len(durable.stopped) != 1 || !reflect.DeepEqual(durable.stopped[0], durable.lease) || !durable.scratchCleanedAtAcknowledgement {
		t.Fatalf("stop acknowledgement = %+v, scratch cleaned before acknowledgement = %t", durable.stopped, durable.scratchCleanedAtAcknowledgement)
	}
	if len(durable.failures) != 0 || durable.oomRecords != 0 || durable.neverStartedRecords != 0 {
		t.Fatalf("missing exit caused failure/OOM/no-start attribution: failures %v, OOM %d, no-start %d", durable.failures, durable.oomRecords, durable.neverStartedRecords)
	}
	if !reflect.DeepEqual(workspaces.returnedCaptures, []execution.CaptureRef{sealed}) || workspaces.sealed != sealed {
		t.Fatalf("retained capture = %+v, want original sealed receipt %+v", workspaces.returnedCaptures, sealed)
	}
	if workspaces.scratchAssignment != request.Key.AssignmentID || workspaces.scratchTurn != request.Key.AgentTurnID || workspaces.discards != 0 {
		t.Fatalf("scratch cleanup identity = %q/%q, discards = %d", workspaces.scratchAssignment, workspaces.scratchTurn, workspaces.discards)
	}
	if len(driver.resources) != 0 || driver.creates != 1 || driver.stops != 1 || driver.removes != 0 || !ledger.records[request.Key].Revoked {
		t.Fatal("recovery recreated or acted on the missing VM instead of reconciling authoritative absence")
	}
	if durable.cleanupFences == 0 {
		t.Fatal("recovery bypassed the cleanup fence")
	}
}

func TestStopWorkerDoesNotAcknowledgeMissingUnresolvedCreation(t *testing.T) {
	ctx := t.Context()
	backend, driver, ledger := testBackend(t)
	request := testRequest()
	driver.createErr = errors.New("creation acknowledgement lost")
	engine, err := backend.New(request, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Create(ctx, request, io.Discard); !errors.Is(err, execution.ErrUnknownEffect) {
		t.Fatalf("Create() = %v, want unresolved creation", err)
	}
	delete(driver.resources, nameFor(request.Key))
	assertStopWorkerMissingExitUnknown(t, backend, request.Key)
	workspaces := &sealedStopWorkerWorkspace{}
	durable, worker := newNativeStopWorker(t, backend, request.Key, workspaces)
	processed, err := worker.ProcessNext(ctx)
	if !processed || !errors.Is(err, execution.ErrUnknownEffect) || !strings.Contains(err.Error(), "confirm stale Runtime Process stopped") {
		t.Fatalf("ProcessNext() = (%t, %v), want unresolved stop failure", processed, err)
	}
	if len(durable.stopped) != 0 || len(durable.failures) != 1 || !errors.Is(durable.failures[0], execution.ErrUnknownEffect) {
		t.Fatalf("unresolved cleanup acknowledgements: stopped %+v, failures %v", durable.stopped, durable.failures)
	}
	if durable.oomRecords != 0 || durable.neverStartedRecords != 0 || workspaces.captureCalls != 0 || workspaces.scratchCleaned || workspaces.discards != 0 {
		t.Fatal("unresolved creation fabricated evidence or authorized workspace cleanup")
	}
	reservation := ledger.records[request.Key]
	if reservation.CreationSettled || reservation.Phase != execution.Main || !reservation.Revoked {
		t.Fatalf("unresolved creation lost its revoked, unsettled reservation: %+v", reservation)
	}
	if err := backend.locked(ctx, request.Key, func(record *operation) error {
		if record.Stopped || record.Removed {
			t.Fatalf("unresolved creation issued a cleanup receipt: %+v", record)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertStopWorkerMissingExitUnknown(t *testing.T, backend *Backend, key execution.Key) {
	t.Helper()
	observation, err := backend.ObserveKeyExit(t.Context(), key)
	if err != nil || observation != (execution.ExitObservation{}) {
		t.Fatalf("missing VM exit = %+v, %v, want unknown without exited/no-start/OOM evidence", observation, err)
	}
}

func newNativeStopWorker(t *testing.T, backend *Backend, key execution.Key, workspaces *sealedStopWorkerWorkspace) (*nativeStopWorkerStore, *turnexecution.StopWorker) {
	t.Helper()
	durable := &nativeStopWorkerStore{key: key, workspaces: workspaces, lease: nativeStopJob{
		ID: "40000000-0000-4000-8000-000000000001", LeaseOwner: "native-stop-worker",
		LeaseToken: "50000000-0000-4000-8000-000000000001",
	}}
	worker, err := turnexecution.NewStopWorker(durable, backend, workspaces, turnexecution.StopWorkerConfig{
		ClaimOwner: durable.lease.LeaseOwner, LeaseDuration: time.Minute, HeartbeatInterval: time.Second,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return durable, worker
}

// nativeStopJob is the identity of the one claimed stale-runtime stop job.
type nativeStopJob struct {
	ID, LeaseOwner, LeaseToken string
}

var errNativeRecoveryFenceLost = fmt.Errorf("%w: recovery fence lost", execution.ErrAuthorityLost)

type nativeStopWorkerStore struct {
	key                             execution.Key
	lease                           nativeStopJob
	workspaces                      *sealedStopWorkerWorkspace
	claimed                         bool
	cleanupFences                   int
	stopped                         []nativeStopJob
	failures                        []error
	oomRecords, neverStartedRecords int
	scratchCleanedAtAcknowledgement bool
}

var _ turnexecution.StopJobs = (*nativeStopWorkerStore)(nil)

func (durable *nativeStopWorkerStore) ClaimStaleRuntimeStop(_ context.Context, owner string, _ time.Duration) (turnexecution.StopJob, bool, error) {
	if owner != durable.lease.LeaseOwner {
		return nil, false, execution.ErrConflict
	}
	if durable.claimed {
		return nil, false, nil
	}
	durable.claimed = true
	return &nativeClaimedStop{store: durable, lease: durable.lease}, true, nil
}

type nativeClaimedStop struct {
	store *nativeStopWorkerStore
	lease nativeStopJob
}

func (job *nativeClaimedStop) checkLease() error {
	if job.lease != job.store.lease {
		return errNativeRecoveryFenceLost
	}
	return nil
}

func (*nativeClaimedStop) Attributes() []attribute.KeyValue { return nil }

func (job *nativeClaimedStop) Key() (execution.Key, error) {
	key := job.store.key
	key.RuntimeProfileName, key.RuntimeProfileVersion = "", ""
	return key, nil
}

func (job *nativeClaimedStop) Heartbeat(context.Context, time.Duration) error {
	return job.checkLease()
}

func (job *nativeClaimedStop) CleanupContext(context.Context) (turnexecution.StopCleanup, error) {
	durable := job.store
	return turnexecution.StopCleanup{
		AssignmentID:       durable.key.AssignmentID,
		RuntimeProfileName: durable.key.RuntimeProfileName, RuntimeProfileVersion: durable.key.RuntimeProfileVersion,
	}, job.checkLease()
}

func (job *nativeClaimedStop) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	if err := job.checkLease(); err != nil {
		return err
	}
	job.store.cleanupFences++
	return operation(ctx)
}

func (job *nativeClaimedStop) RecordRuntimeOOM(context.Context, string, int) error {
	job.store.oomRecords++
	return job.checkLease()
}

func (job *nativeClaimedStop) RecordNeverStarted(context.Context, string) error {
	job.store.neverStartedRecords++
	return job.checkLease()
}

func (job *nativeClaimedStop) TerminalCaptureRequired(context.Context) (bool, error) {
	return true, nil
}

func (job *nativeClaimedStop) AcknowledgeStopped(context.Context) error {
	if err := job.checkLease(); err != nil {
		return err
	}
	job.store.stopped = append(job.store.stopped, job.lease)
	job.store.scratchCleanedAtAcknowledgement = job.store.workspaces.scratchCleaned
	return nil
}

func (job *nativeClaimedStop) AcknowledgeStopFailure(_ context.Context, cause error, _ time.Duration) error {
	job.store.failures = append(job.store.failures, cause)
	return job.checkLease()
}

type sealedStopWorkerWorkspace struct {
	sealed                         execution.CaptureRef
	returnedCaptures               []execution.CaptureRef
	captureCalls, discards         int
	beforeCleanup                  func(context.Context) error
	scratchAssignment, scratchTurn string
	scratchCleaned                 bool
}

var _ turnexecution.WorkspaceDiscarder = (*sealedStopWorkerWorkspace)(nil)

func (workspaces *sealedStopWorkerWorkspace) Capture(_ context.Context, request execution.CaptureRequest) (execution.CaptureRef, error) {
	workspaces.captureCalls++
	if workspaces.sealed.Request != request || workspaces.sealed.SHA256 == "" {
		return execution.CaptureRef{}, execution.ErrNotFound
	}
	workspaces.returnedCaptures = append(workspaces.returnedCaptures, workspaces.sealed)
	return workspaces.sealed, nil
}

func (workspaces *sealedStopWorkerWorkspace) CleanupTurnPaths(ctx context.Context, assignmentID, turnID string, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(ctx context.Context) error {
		if workspaces.beforeCleanup != nil {
			if err := workspaces.beforeCleanup(ctx); err != nil {
				return err
			}
		}
		workspaces.scratchAssignment, workspaces.scratchTurn = assignmentID, turnID
		workspaces.scratchCleaned = true
		return nil
	})
}

func (workspaces *sealedStopWorkerWorkspace) Discard(ctx context.Context, _ execution.WorkspaceRef, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error {
		workspaces.discards++
		return nil
	})
}
