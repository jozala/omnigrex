package store_test

// Phase-two V7 carry-over 1 (F1b D3): retry lineage of the MCP ledger,
// re-established where the coordinator defines retries. An infrastructure
// retry of a failed Turn is a new Turn request in the same Session that
// names the request it retries (turnexecution.TurnRequest.RetryOf). The
// retry Turn continues the ended Turn's operation lineage: a mutation the
// ended Turn settled replays its recorded reservation and result instead of
// executing again, so a retry never repeats a GitHub effect. Any other Turn,
// in the same Session or another, starts a lineage of its own.
//
// The cases run the mcp.Ledger lineage suite (runLedgerLineageConformance)
// over the ledger each platform binding binds to a claimed execution, so
// the memory platform here and PostgreSQL in
// turn_retry_lineage_conformance_integration_test.go must agree. The bare
// memoryledger lineage of mcp_ledger_conformance_test.go stays the
// reference.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

func TestMemoryTurnRetryLineageConformance(t *testing.T) {
	t.Parallel()
	runTurnRetryLineageConformance(t, newMemoryLineagePlatform)
}

// lineagePlatform is a platform binding whose claimed executions expose the
// mutation ledger the binding bound to each of them.
type lineagePlatform interface {
	platformHarness
	LedgerOf(t *testing.T, turn turnexecution.Turn) mcp.Ledger
}

type lineagePlatformFactory func(*testing.T) lineagePlatform

// boundLedgers records the mutation ledger bound to each claimed execution,
// keyed by its Turn.
type boundLedgers struct {
	mutex   sync.Mutex
	ledgers map[string]mcp.Ledger
}

func (bound *boundLedgers) record(turnID string, ledger mcp.Ledger) {
	bound.mutex.Lock()
	defer bound.mutex.Unlock()
	if bound.ledgers == nil {
		bound.ledgers = map[string]mcp.Ledger{}
	}
	bound.ledgers[turnID] = ledger
}

func (bound *boundLedgers) of(t *testing.T, turn turnexecution.Turn) mcp.Ledger {
	t.Helper()
	bound.mutex.Lock()
	defer bound.mutex.Unlock()
	ledger, found := bound.ledgers[turn.Authority().Key.AgentTurnID]
	if !found {
		t.Fatalf("no ledger was bound to Turn %s", turn.Authority().Key.AgentTurnID)
	}
	return ledger
}

type memoryLineagePlatform struct {
	*memoryPlatformHarness
	bound *boundLedgers
}

func newMemoryLineagePlatform(t *testing.T) lineagePlatform {
	t.Helper()
	bound, clock := &boundLedgers{}, &advancedClock{}
	platform, err := memory.New(memory.Config{
		Routes:       []turnexecution.ResultRoute{conformanceRoute, conformanceOtherRoute},
		Applications: ledgerRecordingApplications{bound: bound},
		Now:          clock.Now,
	})
	if err != nil {
		t.Fatalf("memory.New() error = %v", err)
	}
	return &memoryLineagePlatform{memoryPlatformHarness: &memoryPlatformHarness{platform: platform, clock: clock}, bound: bound}
}

func (platform *memoryLineagePlatform) LedgerOf(t *testing.T, turn turnexecution.Turn) mcp.Ledger {
	return platform.bound.of(t, turn)
}

type ledgerRecordingApplications struct{ bound *boundLedgers }

func (applications ledgerRecordingApplications) Bind(execution memory.Execution) (turnexecution.TurnApplication, error) {
	applications.bound.record(execution.Key.AgentTurnID, execution.Ledger)
	return inertApplication{}, nil
}

func runTurnRetryLineageConformance(t *testing.T, newPlatform lineagePlatformFactory) {
	t.Run("ledger lineage", func(t *testing.T) {
		runLedgerLineageConformance(t, &platformLineageHarness{platform: newPlatform(t)})
	})

	t.Run("retry of a retry continues the first lineage", func(t *testing.T) {
		harness := &platformLineageHarness{platform: newPlatform(t)}
		first := harness.NewLineage(t)
		request := conformanceRequest("op-transitive", `{"amount":3,"operation_id":"op-transitive"}`)
		settled := settleMutation(t, first.Ledger(), request)
		second := harness.Retry(t, first)
		third := harness.Retry(t, second).Ledger()
		replayed := reserve(t, third, request)
		if replayed.ID != settled.ID || replayed.State != mcp.MutationSucceeded || replayed.Provenance != provenanceOf(first.Ledger()) {
			t.Fatalf("second retry reservation = %#v, want the first Turn's SUCCEEDED reservation", replayed)
		}
	})

	t.Run("a later Turn of the same Session that retries nothing starts its own lineage", func(t *testing.T) {
		harness := &platformLineageHarness{platform: newPlatform(t)}
		first := harness.NewLineage(t).(*platformLedgerTurn)
		request := conformanceRequest("op-own", `{"amount":4,"operation_id":"op-own"}`)
		settled := settleMutation(t, first.Ledger(), request)
		later := harness.next(t, first, "")
		fresh := reserve(t, later.Ledger(), request)
		if fresh.ID == settled.ID || fresh.State != mcp.MutationReserved || fresh.Provenance != provenanceOf(later.Ledger()) {
			t.Fatalf("later Turn reservation = %#v, want a fresh RESERVED reservation of its own", fresh)
		}
		if err := later.Ledger().AcknowledgeReplay(context.Background(), settled.ID, request); !errors.Is(err, mcp.ErrMutationOperationConflict) {
			t.Fatalf("AcknowledgeReplay(earlier Turn's reservation) error = %v, want ErrMutationOperationConflict", err)
		}
	})

	t.Run("a retry names an ended request of its own Session", func(t *testing.T) {
		platform := newPlatform(t)
		harness := &platformLineageHarness{platform: platform}
		other := harness.NewLineage(t).(*platformLedgerTurn)
		harness.end(t, other)
		first := harness.NewLineage(t).(*platformLedgerTurn)
		harness.end(t, first)
		for name, retryOf := range map[string]string{
			"unknown request":              "request-" + uuid.NewString(),
			"a request of another Session": other.request.ID,
		} {
			request := platformRequest(first.session, "request-"+uuid.NewString(), "retry")
			request.RetryOf = retryOf
			if _, err := first.session.Requests.Submit(context.Background(), request); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
				t.Fatalf("Submit(retry of %s) error = %v, want ErrTurnRequestInvalid", name, err)
			}
		}
		retry := platformRequest(first.session, "request-"+uuid.NewString(), "retry")
		retry.RetryOf = first.request.ID
		accepted := submitPlatform(t, first.session, retry)
		plain := retry
		plain.RetryOf = ""
		if _, err := first.session.Requests.Submit(context.Background(), plain); !errors.Is(err, turnexecution.ErrTurnRequestConflict) {
			t.Fatalf("Submit(the retry's identity without RetryOf) error = %v, want ErrTurnRequestConflict: the retried request is part of the request", err)
		}
		if replay, err := first.session.Requests.Submit(context.Background(), retry); err != nil || !replay.Existing || replay.AgentTurnID != accepted.AgentTurnID {
			t.Fatalf("Submit(the same retry) = (%#v, %v), want the existing acceptance", replay, err)
		}
	})
}

// settleMutation reserves, starts, and completes request in ledger.
func settleMutation(t *testing.T, ledger mcp.Ledger, request mcp.MutationRequest) mcp.MutationReservation {
	t.Helper()
	ctx := context.Background()
	reserved := reserve(t, ledger, request)
	if err := ledger.StartMutation(ctx, reserved.ID); err != nil {
		t.Fatalf("StartMutation() error = %v", err)
	}
	if err := ledger.CompleteMutation(ctx, reserved.ID, []byte(`{"value":1}`)); err != nil {
		t.Fatalf("CompleteMutation() error = %v", err)
	}
	return reserved
}

// platformLineageHarness drives the lineage suite through a platform binding:
// a lineage starts as the first Turn of a new Session, and a retry ends its
// Turn with a failed result, consumes it, and submits the retry request.
type platformLineageHarness struct {
	platform lineagePlatform
}

func (harness *platformLineageHarness) NewLineage(t *testing.T) ledgerTurn {
	t.Helper()
	session := harness.platform.NewSession(t)
	request := platformRequest(session, "request-"+uuid.NewString(), "lineage")
	return harness.launch(t, session, request)
}

func (harness *platformLineageHarness) Retry(t *testing.T, ended ledgerTurn) ledgerTurn {
	t.Helper()
	turn := ended.(*platformLedgerTurn)
	return harness.next(t, turn, turn.request.ID)
}

// next ends turn and runs the next request of its Session, retrying retryOf.
func (harness *platformLineageHarness) next(t *testing.T, turn *platformLedgerTurn, retryOf string) *platformLedgerTurn {
	t.Helper()
	harness.end(t, turn)
	request := platformRequest(turn.session, "request-"+uuid.NewString(), "retry")
	request.RetryOf = retryOf
	return harness.launch(t, turn.session, request)
}

func (harness *platformLineageHarness) launch(t *testing.T, session platformSession, request turnexecution.TurnRequest) *platformLedgerTurn {
	t.Helper()
	acceptance := submitPlatform(t, session, request)
	claimed := claimPlatform(t, harness.platform, "lineage-"+uuid.NewString()[:8], 64)
	if claimed.Authority().Key.AgentTurnID != acceptance.AgentTurnID {
		t.Fatalf("claimed Turn %s, want %s", claimed.Authority().Key.AgentTurnID, acceptance.AgentTurnID)
	}
	bindRuntime(t, claimed)
	if err := claimed.OpenMutationAdmission(context.Background()); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	return &platformLedgerTurn{harness: harness, session: session, request: request, turn: claimed, ledger: harness.platform.LedgerOf(t, claimed)}
}

// end fails turn's prompt, publishes its failed result, and consumes it, as
// a coordinator does before it retries the Turn.
func (harness *platformLineageHarness) end(t *testing.T, turn *platformLedgerTurn) {
	t.Helper()
	ctx := context.Background()
	if !turn.closed {
		if err := turn.turn.CloseMutationAdmissionWithPromptEvidence(ctx, "", turnexecution.PromptErrorFailure); err != nil {
			t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
		}
		turn.closed = true
	}
	if err := turn.turn.PublishResult(ctx, failedTechnical()); err != nil {
		t.Fatalf("PublishResult() error = %v", err)
	}
	consumeDelivery(t, requireDelivery(t, harness.platform, conformanceRoute, "lineage-consumer", time.Minute))
}

type platformLedgerTurn struct {
	harness *platformLineageHarness
	session platformSession
	request turnexecution.TurnRequest
	turn    turnexecution.Turn
	ledger  mcp.Ledger
	closed  bool
}

func (turn *platformLedgerTurn) Ledger() mcp.Ledger { return turn.ledger }

func (turn *platformLedgerTurn) CloseAdmission(t *testing.T) {
	t.Helper()
	if err := turn.turn.CloseMutationAdmission(context.Background()); err != nil {
		t.Fatalf("CloseMutationAdmission() error = %v", err)
	}
	turn.closed = true
}

// Revoke ends the Turn: its result is published and consumed.
func (turn *platformLedgerTurn) Revoke(t *testing.T) {
	t.Helper()
	turn.harness.end(t, turn)
}

func (*platformLedgerTurn) Reads(t *testing.T) []mcp.ReadEvidence {
	t.Helper()
	t.Fatal("the lineage suite reads no read evidence")
	return nil
}
