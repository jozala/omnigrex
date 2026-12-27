package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel/attribute"
)

var (
	_ turnexecution.Turn  = (*claimedTurn)(nil)
	_ session.TurnSession = (*turnSession)(nil)
	_ execution.Ledger    = executionLedger{}
	_ mcp.Ledger          = mutationLedger{}
)

// errAdmissionNotClosed reports a publication before mutation admission closed.
var errAdmissionNotClosed = errors.New("mutation admission is not closed")

type phase int

const (
	// phaseQueued is an accepted request whose execution is not claimed.
	phaseQueued phase = iota
	// phaseExecuting is a claimed execution; its lease may have expired.
	phaseExecuting
	// phaseRecovering is an execution fenced into durable recovery.
	phaseRecovering
	// phasePublished is a published result pending consumption.
	phasePublished
	// phaseConsumed is a finished Turn whose result was consumed.
	phaseConsumed
)

type turnState struct {
	id              string
	request         *requestState
	session         *sessionState
	key             execution.Key
	controlRevision int64
	phase           phase

	// claim is the lease generation of the current or last execution claim.
	claim          uint64
	leaseExpiresAt time.Time
	// fence is held shared by fenced operations and exclusively by every
	// transition that revokes the execution's authority.
	fence sync.RWMutex

	// retryOf is the ended Turn whose request this Turn's request retries,
	// or nil. The Turn continues that Turn's operation lineage.
	retryOf         *turnState
	ledger          mcp.Ledger
	admissionOpen   bool
	admissionClosed bool
	// prompt is the prompt evidence recorded by the first admission close
	// that carried it; nil before.
	prompt           *promptEvidence
	reservation      *execution.Reservation
	stateInitialized bool
	runtimeOOM       bool
	unprompted       bool
	neverStarted     bool
	result           *resultState
}

// lineageParent is the nearest retried Turn that the mutation ledger
// admitted, whose operation lineage this Turn continues, or "" for a Turn
// that starts its own lineage. A retried Turn that never opened mutation
// admission admitted nothing, so the lineage continues past it.
func (turn *turnState) lineageParent() string {
	for retried := turn.retryOf; retried != nil; retried = retried.retryOf {
		if retried.ledger != nil {
			return retried.id
		}
	}
	return ""
}

// unfinished reports whether the Turn keeps its Session busy.
func (turn *turnState) unfinished() bool {
	return turn.phase != phaseConsumed
}

func (turn *turnState) authority() execution.TurnAuthority {
	return execution.TurnAuthority{Key: turn.key, ControlRevision: turn.controlRevision}
}

func (turn *turnState) stateRef() execution.StateRef {
	record := turn.session.record
	return execution.StateRef{
		ID: record.ParticipantID, ParticipantID: record.ParticipantID, SessionID: record.ID,
		Backend: execution.BackendBinding{Family: "memory", Version: 1, Namespace: "turnexecution-memory"},
		Format:  "memory", RuntimeProfileSHA256: turn.session.binding.ContentSHA256, Image: turn.session.binding.Image,
	}
}

// Claim implements turnexecution.TurnSource. Capacity counts executing Turns
// whose lease is live, never pending results or expired executions.
func (platform *Platform) Claim(_ context.Context, owner string, leaseDuration time.Duration, concurrencyLimit int) (turnexecution.Claim, bool, error) {
	if !validOwner(owner) || !validLease(leaseDuration) || concurrencyLimit <= 0 || concurrencyLimit > 10_000 {
		return turnexecution.Claim{}, false, errors.New("claim memory Turn execution: invalid owner, lease, or concurrency limit")
	}
	platform.mutex.Lock()
	now := platform.now()
	occupied := 0
	var next *turnState
	for _, turn := range platform.turns {
		switch {
		case turn.phase == phaseExecuting && now.Before(turn.leaseExpiresAt):
			occupied++
		case turn.phase == phaseQueued && next == nil:
			next = turn
		}
	}
	if occupied >= concurrencyLimit || next == nil {
		platform.mutex.Unlock()
		return turnexecution.Claim{}, false, nil
	}
	next.phase, next.claim, next.leaseExpiresAt = phaseExecuting, platform.next(), now.Add(leaseDuration)
	claimed := &claimedTurn{platform: platform, turn: next, claim: next.claim}
	claimedExecution := Execution{
		Request: next.request.request.Clone(), Key: next.key, Runtime: next.session.binding,
		Ledger: mutationLedger{turn: claimed}, Session: claimed.currentSession, Ports: executionPorts{turn: claimed},
	}
	platform.mutex.Unlock()

	// The coordinator binds its hooks outside the platform lock. A failed
	// binding leaves the claim to expire into recovery, as a lost worker does.
	application, err := platform.applications.Bind(claimedExecution)
	if err != nil {
		return turnexecution.Claim{}, false, fmt.Errorf("bind claimed Turn application: %w", err)
	}
	if application == nil {
		return turnexecution.Claim{}, false, errors.New("bind claimed Turn application: no application")
	}
	return turnexecution.Claim{Turn: claimed, Application: application}, true, nil
}

// claimedTurn is the authority of one execution claim. Every operation
// re-checks the claim's live authority under the platform lock.
type claimedTurn struct {
	platform *Platform
	turn     *turnState
	claim    uint64
}

func (claimed *claimedTurn) String() string { return "memory Turn execution" }

// live reports whether the claim still holds live execution authority.
// Callers hold the platform mutex.
func (claimed *claimedTurn) live() bool {
	turn := claimed.turn
	return turn.phase == phaseExecuting && turn.claim == claimed.claim && claimed.platform.now().Before(turn.leaseExpiresAt)
}

// locked runs operation under the platform mutex when the claim is live.
func (claimed *claimedTurn) locked(operation func(*turnState) error) error {
	claimed.platform.mutex.Lock()
	defer claimed.platform.mutex.Unlock()
	if !claimed.live() {
		return execution.ErrAuthorityLost
	}
	return operation(claimed.turn)
}

func (claimed *claimedTurn) Authority() execution.TurnAuthority { return claimed.turn.authority() }

func (claimed *claimedTurn) Validate(context.Context) error {
	return claimed.locked(func(*turnState) error { return nil })
}

func (claimed *claimedTurn) Correlation() session.Correlation { return session.Correlation{} }

func (claimed *claimedTurn) Attributes() []attribute.KeyValue {
	key := claimed.turn.key
	return []attribute.KeyValue{
		attribute.String("turn_request_id", claimed.turn.request.request.ID),
		attribute.String("agent_session_id", key.AgentSessionID),
		attribute.String("agent_turn_id", key.AgentTurnID),
		attribute.String("execution_epoch", strconv.FormatInt(key.ExecutionEpoch, 10)),
	}
}

func (claimed *claimedTurn) Refresh(_ context.Context, extension time.Duration) (time.Time, error) {
	if !validLease(extension) {
		return time.Time{}, errors.New("refresh memory Turn lease: invalid extension")
	}
	var expiresAt time.Time
	var cancelled bool
	err := claimed.locked(func(turn *turnState) error {
		turn.leaseExpiresAt = claimed.platform.now().Add(extension)
		expiresAt, cancelled = turn.leaseExpiresAt, turn.request.cancelled
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	if cancelled {
		return expiresAt, turnexecution.ErrCancellationRequested
	}
	return expiresAt, nil
}

// WithFence holds the claim's fence shared, so no revocation can complete
// while operation runs.
func (claimed *claimedTurn) WithFence(ctx context.Context, operation func(context.Context) error) error {
	claimed.turn.fence.RLock()
	defer claimed.turn.fence.RUnlock()
	if err := claimed.Validate(ctx); err != nil {
		return err
	}
	return operation(ctx)
}

func (claimed *claimedTurn) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	return claimed.WithFence(ctx, operation)
}

func (claimed *claimedTurn) State(context.Context) (execution.StateRef, error) {
	var ref execution.StateRef
	err := claimed.locked(func(turn *turnState) error {
		ref = turn.stateRef()
		return nil
	})
	return ref, err
}

func (claimed *claimedTurn) MarkStateInitialized(_ context.Context, ref execution.StateRef) error {
	return claimed.locked(func(turn *turnState) error {
		if ref != turn.stateRef() {
			return execution.ErrBindingMismatch
		}
		turn.stateInitialized = true
		return nil
	})
}

func (claimed *claimedTurn) Ledger() execution.Ledger { return executionLedger{turn: claimed} }

func (claimed *claimedTurn) Session(key execution.Key) (session.TurnSession, error) {
	if key != claimed.turn.key {
		return nil, session.ErrTurnIdentityMismatch
	}
	return &turnSession{turn: claimed}, nil
}

func (claimed *claimedTurn) currentSession(context.Context) (session.Record, error) {
	var record session.Record
	err := claimed.locked(func(turn *turnState) error {
		record = cloneRecord(turn.session.record)
		return nil
	})
	return record, err
}

func (claimed *claimedTurn) RecordRuntimeOOM(_ context.Context, resource string, exitCode int) error {
	if resource == "" || exitCode < 0 {
		return errors.New("record memory Runtime Process OOM: invalid evidence")
	}
	return claimed.locked(func(turn *turnState) error {
		turn.runtimeOOM = true
		return nil
	})
}

func (claimed *claimedTurn) RecordUnpromptedCleanup(context.Context) error {
	return claimed.locked(func(turn *turnState) error {
		turn.unprompted = true
		return nil
	})
}

// OpenMutationAdmission admits the execution to the mutation ledger. The
// ledger is bound at the first opening, so nothing is admitted before it.
func (claimed *claimedTurn) OpenMutationAdmission(context.Context) error {
	return claimed.locked(func(turn *turnState) error {
		if err := requireBoundRuntime(turn); err != nil {
			return err
		}
		if turn.admissionClosed {
			return mcp.ErrMutationAdmissionClosed
		}
		if turn.ledger == nil {
			ledger, err := claimed.platform.ledgers.Admit(memoryledger.Turn{Authority: turn.authority(), RetryOfTurnID: turn.lineageParent()})
			if err != nil {
				return err
			}
			turn.ledger = ledger
		}
		turn.admissionOpen = true
		return nil
	})
}

// CloseMutationAdmission closes admission under the live lease fence, also
// for a Session still CREATING: a pre-launch failure or cancellation closes
// admission and publishes its result without a bound runtime.
func (claimed *claimedTurn) CloseMutationAdmission(context.Context) error {
	return claimed.locked(claimed.platform.closeAdmissionLocked)
}

func (claimed *claimedTurn) CloseMutationAdmissionWithPromptEvidence(_ context.Context, stopReason string, class turnexecution.PromptErrorClassification) error {
	if (stopReason == "") == (class == "") {
		return errors.New("close memory mutation admission: exactly one prompt ending is required")
	}
	evidence := promptEvidence{stopReason: stopReason, class: class}
	earlyPrerequisite := stopReason == "" && turnexecution.SubscriptionPromptFailure(class)
	return claimed.locked(func(turn *turnState) error {
		// Recorded evidence replays only identically, as on PostgreSQL.
		if turn.prompt != nil && *turn.prompt != evidence {
			return errors.New("close memory mutation admission: prompt evidence conflicts with the recorded evidence")
		}
		// A prompt runs only while mutation admission is open, so new
		// evidence needs an open admission. Only a subscription failure found
		// before launch closes an admission that never opened, and only while
		// admission was not closed plainly: after a plain close the ending is
		// already decided. A refusal records nothing.
		if turn.prompt == nil && !turn.admissionOpen && (!earlyPrerequisite || turn.admissionClosed) {
			return fmt.Errorf("%w: prompt evidence needs open mutation admission", execution.ErrAuthorityLost)
		}
		// Only that early failure closes a Session still CREATING.
		if !earlyPrerequisite || turn.ledger != nil || turn.admissionOpen {
			if err := requireBoundRuntime(turn); err != nil {
				return err
			}
		}
		if err := claimed.platform.closeAdmissionLocked(turn); err != nil {
			return err
		}
		turn.prompt = &evidence
		return nil
	})
}

// promptEvidence is how the prompt of an execution ended: exactly one of a
// stop reason or an error classification.
type promptEvidence struct {
	stopReason string
	class      turnexecution.PromptErrorClassification
}

// requireBoundRuntime refuses opening admission and closing it with evidence
// that a prompt ran for an execution whose Session has no bound runtime yet,
// as the PostgreSQL binding does: a CREATING Session becomes ACTIVE only when
// the ready runtime binds it, and no prompt exists before that. The execution
// keeps its authority.
func requireBoundRuntime(turn *turnState) error {
	if turn.session.record.Status != session.StatusActive {
		return fmt.Errorf("%w: the Agent Session has no bound runtime", execution.ErrAuthorityLost)
	}
	return nil
}

func (platform *Platform) closeAdmissionLocked(turn *turnState) error {
	turn.admissionOpen, turn.admissionClosed = false, true
	if turn.ledger == nil {
		return nil
	}
	return platform.ledgers.CloseAdmission(turn.key)
}

func (claimed *claimedTurn) ListUnsettledMutations(context.Context) ([]turnexecution.UnsettledMutation, error) {
	var unsettled []turnexecution.UnsettledMutation
	err := claimed.locked(func(turn *turnState) error {
		for _, reservation := range claimed.platform.ledgers.Unsettled(turn.key) {
			unsettled = append(unsettled, turnexecution.UnsettledMutation{ID: reservation.ID, State: reservation.State})
		}
		return nil
	})
	return unsettled, err
}

func (claimed *claimedTurn) FailMutation(ctx context.Context, id string, cause error) error {
	return mutationLedger{turn: claimed}.FailMutation(ctx, id, cause)
}

func (claimed *claimedTurn) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	return mutationLedger{turn: claimed}.MarkMutationUnknown(ctx, id, cause)
}

// BeginRecovery hands the drained execution to durable recovery: its
// authority is revoked and a stale-runtime stop job is enqueued.
func (claimed *claimedTurn) BeginRecovery(context.Context) error {
	claimed.turn.fence.Lock()
	defer claimed.turn.fence.Unlock()
	return claimed.locked(claimed.platform.recoverLocked)
}

// PublishResult implements turnexecution.Turn. The execution that published
// may replay the same result after a lost acknowledgment; a different result
// for the Turn/epoch is ErrResultConflict.
func (claimed *claimedTurn) PublishResult(_ context.Context, technical turnexecution.TechnicalResult) error {
	published, err := publication(claimed.turn, technical)
	if err != nil {
		return err
	}
	claimed.turn.fence.Lock()
	defer claimed.turn.fence.Unlock()
	platform := claimed.platform
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	turn := claimed.turn
	if turn.result != nil {
		if turn.result.claim != claimed.claim {
			return execution.ErrAuthorityLost
		}
		if turn.result.published.Digest != published.Digest {
			return turnexecution.ErrResultConflict
		}
		return nil
	}
	if !claimed.live() {
		return execution.ErrAuthorityLost
	}
	if technical.Recovery != nil {
		// Only the stop of fenced recovery publishes a recovered ending.
		return turnexecution.ErrResultInvalid
	}
	if err := technical.Validate(); err != nil {
		return err
	}
	if turn.admissionOpen || !turn.admissionClosed {
		return errAdmissionNotClosed
	}
	if len(platform.ledgers.Unsettled(turn.key)) != 0 {
		return turnexecution.ErrMutationsUnsettled
	}
	return platform.publishLocked(turn, published, claimed.claim)
}

// turnSession is durable Session coordination bound to one execution claim.
type turnSession struct{ turn *claimedTurn }

func (bound *turnSession) Authority() execution.TurnAuthority { return bound.turn.Authority() }

func (bound *turnSession) Validate(ctx context.Context) error { return bound.turn.Validate(ctx) }

func (bound *turnSession) ReserveRuntime(context.Context) (session.Record, error) {
	var record session.Record
	err := bound.turn.locked(func(turn *turnState) error {
		owner := turn.session
		if owner.record.RuntimeSessionID == "" {
			owner.record.RuntimeSessionID = uuid.NewString()
		}
		record = cloneRecord(owner.record)
		return nil
	})
	return record, err
}

func (bound *turnSession) BindRuntime(_ context.Context, ready agent.Ready) (session.Record, error) {
	var record session.Record
	err := bound.turn.locked(func(turn *turnState) error {
		owner := turn.session
		if ready.RuntimeSessionID == "" || ready.RuntimeSessionID != owner.record.RuntimeSessionID || len(ready.Capabilities) == 0 {
			return agent.ErrSession
		}
		owner.record.RuntimeCapabilities = bytes.Clone(ready.Capabilities)
		owner.record.Status = session.StatusActive
		record = cloneRecord(owner.record)
		return nil
	})
	return record, err
}

func (bound *turnSession) MarkStateInitialized(ctx context.Context, ref execution.StateRef) error {
	return bound.turn.MarkStateInitialized(ctx, ref)
}

func (bound *turnSession) ValidatePromptFence(_ context.Context, runtimeSessionID string) error {
	return bound.turn.locked(func(turn *turnState) error {
		record := turn.session.record
		if record.Status != session.StatusActive || runtimeSessionID == "" || runtimeSessionID != record.RuntimeSessionID {
			return agent.ErrSession
		}
		return nil
	})
}

func cloneRecord(record session.Record) session.Record {
	record.RuntimeCapabilities = bytes.Clone(record.RuntimeCapabilities)
	return record
}

// executionLedger admits Runtime Process creation of one execution claim.
// Reservation and phase transitions require live authority; resource facts
// returned by the backend are recorded for the exact key without it.
type executionLedger struct{ turn *claimedTurn }

func (ledger executionLedger) admit(key execution.Key, operation func(*turnState) error) error {
	return ledger.turn.locked(func(turn *turnState) error {
		if key != turn.key {
			return execution.ErrAuthorityLost
		}
		return operation(turn)
	})
}

func (ledger executionLedger) fact(key execution.Key, operation func(*turnState) error) error {
	platform := ledger.turn.platform
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	turn := ledger.turn.turn
	if key != turn.key {
		return execution.ErrConflict
	}
	return operation(turn)
}

func (ledger executionLedger) ReserveExecution(_ context.Context, key execution.Key, digest string) (execution.Reservation, bool, error) {
	var reservation execution.Reservation
	fresh := false
	err := ledger.admit(key, func(turn *turnState) error {
		if turn.reservation == nil {
			turn.reservation = &execution.Reservation{Key: key, Digest: digest, Phase: execution.Reserved}
			fresh = true
		} else if turn.reservation.Revoked || turn.reservation.Key != key || turn.reservation.Digest != digest {
			reservation = *turn.reservation
			return execution.ErrConflict
		}
		reservation = *turn.reservation
		return nil
	})
	return reservation, fresh && err == nil, err
}

func (ledger executionLedger) BeginExecutionPhase(_ context.Context, key execution.Key, next execution.Phase) error {
	if next != execution.Setup && next != execution.Main {
		return execution.ErrInvalidSpec
	}
	return ledger.admit(key, func(turn *turnState) error {
		reservation := turn.reservation
		if reservation == nil || reservation.Revoked || reservation.CreationSettled ||
			!(reservation.Phase == execution.Reserved || next == execution.Main && reservation.Phase == execution.Setup && reservation.SetupSettled) {
			return execution.ErrConflict
		}
		reservation.Phase = next
		return nil
	})
}

func (ledger executionLedger) BindSetupResource(_ context.Context, key execution.Key, resource execution.Ref) error {
	return ledger.fact(key, func(turn *turnState) error {
		reservation := turn.reservation
		if resource == "" || reservation == nil || reservation.Phase != execution.Setup || reservation.SetupSettled ||
			reservation.SetupResource != "" && reservation.SetupResource != resource {
			return execution.ErrConflict
		}
		reservation.SetupResource = resource
		return nil
	})
}

func (ledger executionLedger) RecordSetupStopped(_ context.Context, key execution.Key, resource execution.Ref) error {
	return ledger.fact(key, func(turn *turnState) error {
		reservation := turn.reservation
		if resource == "" || reservation == nil || reservation.SetupResource != resource {
			return execution.ErrConflict
		}
		reservation.SetupSettled = true
		return nil
	})
}

func (ledger executionLedger) BindExecution(_ context.Context, key execution.Key, resource execution.Ref) error {
	return ledger.fact(key, func(turn *turnState) error {
		reservation := turn.reservation
		if resource == "" || reservation == nil || reservation.Phase != execution.Main ||
			!(reservation.Resource == "" && !reservation.CreationSettled || reservation.Resource == resource) {
			return execution.ErrConflict
		}
		reservation.Resource, reservation.CreationSettled = resource, true
		return nil
	})
}

func (ledger executionLedger) RecordNoExecution(_ context.Context, key execution.Key) error {
	return ledger.fact(key, func(turn *turnState) error {
		reservation := turn.reservation
		if reservation == nil || reservation.Resource != "" || reservation.SetupResource != "" && !reservation.SetupSettled {
			return execution.ErrConflict
		}
		reservation.CreationSettled = true
		return nil
	})
}

func (ledger executionLedger) RevokeExecution(_ context.Context, key execution.Key) (execution.Reservation, bool, error) {
	var reservation execution.Reservation
	err := ledger.fact(key, func(turn *turnState) error {
		reservation = revokeExecutionLocked(turn)
		return nil
	})
	return reservation, err == nil, err
}

// revokeExecutionLocked denies further dispatch of the exact execution. A
// reservation that never left its reserved phase dispatched nothing.
func revokeExecutionLocked(turn *turnState) execution.Reservation {
	if turn.reservation == nil {
		turn.reservation = &execution.Reservation{Key: turn.key, Phase: execution.Reserved}
	}
	turn.reservation.Revoked = true
	turn.reservation.CreationSettled = turn.reservation.CreationSettled || turn.reservation.Phase == execution.Reserved
	return *turn.reservation
}

// executionPorts are the platform's capability view of one execution
// claim's ledger.
type executionPorts struct{ turn *claimedTurn }

func (ports executionPorts) Authority() execution.TurnAuthority { return ports.turn.Authority() }

// HasPriorSuccessfulReview reports, under the claim's live authority and
// open mutation admission, whether the execution's Turn already submitted a
// review successfully.
func (ports executionPorts) HasPriorSuccessfulReview(context.Context) (bool, error) {
	submitted := false
	err := ports.turn.locked(func(turn *turnState) error {
		if turn.ledger == nil || !turn.admissionOpen || turn.admissionClosed {
			return mcp.ErrMutationAdmissionClosed
		}
		submitted = ports.turn.platform.ledgers.Succeeded(turn.key, mcp.ToolSubmitReview)
		return nil
	})
	return submitted, err
}

// HasPublishedHead reports, under the claim's live authority, whether a
// publication of any Turn of the execution's Work Item moved the branch to head.
func (ports executionPorts) HasPublishedHead(_ context.Context, head string) (bool, error) {
	published := false
	err := ports.turn.locked(func(turn *turnState) error {
		for _, publisher := range ports.turn.platform.turns {
			if publisher.session == turn.session || turn.session.workItem != "" && publisher.session.workItem == turn.session.workItem {
				published = published || ports.turn.platform.ledgers.Published(publisher.id, head)
			}
		}
		return nil
	})
	return published, err
}

// RecordProposedPublicationTip accepts the proposed Git tip of a
// publish_changes reservation under the claim's live authority and open
// mutation admission, as the PostgreSQL binding records it under the
// claim's lease. The memory platform keeps no publication recovery
// evidence, so it records nothing.
func (ports executionPorts) RecordProposedPublicationTip(context.Context, string, string) error {
	return ports.turn.locked(func(turn *turnState) error {
		if turn.ledger == nil || !turn.admissionOpen || turn.admissionClosed {
			return mcp.ErrMutationAdmissionClosed
		}
		return nil
	})
}

// WithSnapshotInstallationFence runs apply, the installation of a
// refreshed default-branch snapshot in the execution's workspace, under the
// claim's live authority and open mutation admission, as the PostgreSQL
// binding runs it under the claim's lease.
func (ports executionPorts) WithSnapshotInstallationFence(ctx context.Context, key execution.Key, apply func(context.Context) error) error {
	return ports.turn.locked(func(turn *turnState) error {
		if turn.ledger == nil || !turn.admissionOpen || turn.admissionClosed || key != turn.key {
			return mcp.ErrMutationAdmissionClosed
		}
		return apply(ctx)
	})
}

// ReplayReservation implements mcp.ReplayReservationPorts, the replay
// source that the PostgreSQL binding's ledger keeps too: a reservation that
// the execution's ledger returned, from which a replay of a mutation that an
// earlier Turn of its retry lineage settled restores its result.
func (ports executionPorts) ReplayReservation(id string) (mcp.MutationReservation, bool) {
	return ports.turn.platform.ledgers.Returned(ports.turn.Authority().Key, id)
}

// mutationLedger is the registration-bound mutation ledger of one execution
// claim. It re-checks the claim's live authority under the platform lock
// before every ledger operation. Before mutation admission first opened the
// execution has no ledger and nothing to record.
type mutationLedger struct{ turn *claimedTurn }

func (ledger mutationLedger) Authority() execution.TurnAuthority { return ledger.turn.Authority() }

func (ledger mutationLedger) Validate(ctx context.Context) error { return ledger.turn.Validate(ctx) }

func (ledger mutationLedger) bound(operation func(mcp.Ledger) error) error {
	return ledger.turn.locked(func(turn *turnState) error {
		if turn.ledger == nil {
			return &mcp.MutationRejection{Cause: mcp.ErrMutationAdmissionClosed}
		}
		return operation(turn.ledger)
	})
}

func (ledger mutationLedger) ReserveMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	var reservation mcp.MutationReservation
	err := ledger.bound(func(bound mcp.Ledger) error {
		var err error
		reservation, err = bound.ReserveMutation(ctx, request)
		return err
	})
	return reservation, err
}

// FindMutation implements mcp.MutationFinder through the bound ledger; a
// ledger without it finds nothing.
func (ledger mutationLedger) FindMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, bool, error) {
	var reservation mcp.MutationReservation
	var found bool
	err := ledger.bound(func(bound mcp.Ledger) error {
		finder, ok := bound.(mcp.MutationFinder)
		if !ok {
			return nil
		}
		var err error
		reservation, found, err = finder.FindMutation(ctx, request)
		return err
	})
	return reservation, found, err
}

func (ledger mutationLedger) AcknowledgeReplay(ctx context.Context, id string, request mcp.MutationRequest) error {
	return ledger.bound(func(bound mcp.Ledger) error { return bound.AcknowledgeReplay(ctx, id, request) })
}

func (ledger mutationLedger) StartMutation(ctx context.Context, id string) error {
	return ledger.bound(func(bound mcp.Ledger) error { return bound.StartMutation(ctx, id) })
}

func (ledger mutationLedger) CompleteMutation(ctx context.Context, id string, result json.RawMessage) error {
	return ledger.bound(func(bound mcp.Ledger) error { return bound.CompleteMutation(ctx, id, result) })
}

func (ledger mutationLedger) FailMutation(ctx context.Context, id string, cause error) error {
	return ledger.bound(func(bound mcp.Ledger) error { return bound.FailMutation(ctx, id, cause) })
}

func (ledger mutationLedger) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	return ledger.bound(func(bound mcp.Ledger) error { return bound.MarkMutationUnknown(ctx, id, cause) })
}

func (ledger mutationLedger) RecordRead(ctx context.Context, read mcp.ReadEvidence) error {
	return ledger.bound(func(bound mcp.Ledger) error { return bound.RecordRead(ctx, read) })
}
