package store_test

// Phase-one plan sections 8.1 and 11.3: the generic MCP gateway persists
// mutations and read evidence only through a registration-bound neutral
// ledger port (mcp.Ledger). One conformance suite specifies that port and runs
// against both bindings: the memory binding here, in the default unit gate,
// and the PostgreSQL binding in mcp_ledger_conformance_integration_test.go.
// Both runs live in this package because the PostgreSQL run reuses the Store
// integration fixtures; the suite itself never touches Store types.
//
// Conformance establishes matching port behavior, not identical SQL isolation
// or reproduction of legacy admission rules. Per-Session serialization is a
// gateway responsibility (section 8), so it is specified by the gateway
// capability tests rather than here.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// ledgerHarness provisions live Turn executions for one mcp.Ledger binding.
// Everything it does is outside the port contract: it stands in for the
// admission and execution owner that binds authority at registration.
type ledgerHarness interface {
	// NewLineage admits the first live Turn execution of a new, independent
	// operation lineage (its own Session), with mutation admission open.
	NewLineage(t *testing.T) ledgerTurn
}

// lineageHarness is a binding with retry lineage: a successor Turn replays
// its ancestors' mutations. The PostgreSQL binding has none (a Turn
// execution has no replay ancestor), so only the memory binding runs the
// lineage cases.
type lineageHarness interface {
	NewLineage(t *testing.T) ledgerTurn
	// Retry ends turn without success and admits its retry successor in the
	// same Session and operation lineage. Callers settle every admitted
	// mutation to a terminal state first.
	Retry(t *testing.T, turn ledgerTurn) ledgerTurn
}

// ledgerTurn controls one admitted Turn execution.
type ledgerTurn interface {
	// Ledger is the registration-bound ledger for this Turn execution.
	Ledger() mcp.Ledger
	// CloseAdmission closes new mutation admission while authority stays live.
	CloseAdmission(t *testing.T)
	// Revoke makes this Turn execution's authority stale, as a lost lease does.
	Revoke(t *testing.T)
	// Reads returns the durably recorded read evidence in recording order.
	Reads(t *testing.T) []mcp.ReadEvidence
}

const conformanceTool = "conformance_increment"

func conformanceRequest(operationID, arguments string) mcp.MutationRequest {
	return mcp.MutationRequest{
		OperationID: operationID, ToolName: conformanceTool, Arguments: json.RawMessage(arguments),
		Metadata: mcp.MutationMetadata{ExternalService: "conformance", ExternalResourceID: "counter-1"},
	}
}

func provenanceOf(ledger mcp.Ledger) mcp.MutationProvenance {
	key := ledger.Authority().Key
	return mcp.MutationProvenance{AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch}
}

func jsonEqual(t *testing.T, got, want json.RawMessage) bool {
	t.Helper()
	if len(got) == 0 || len(want) == 0 {
		return len(got) == len(want)
	}
	var gotValue, wantValue any
	if json.Unmarshal(got, &gotValue) != nil || json.Unmarshal(want, &wantValue) != nil {
		return false
	}
	gotCanonical, _ := json.Marshal(gotValue)
	wantCanonical, _ := json.Marshal(wantValue)
	return bytes.Equal(gotCanonical, wantCanonical)
}

func reserve(t *testing.T, ledger mcp.Ledger, request mcp.MutationRequest) mcp.MutationReservation {
	t.Helper()
	reservation, err := ledger.ReserveMutation(context.Background(), request)
	if err != nil {
		t.Fatalf("ReserveMutation(%s) error = %v", request.OperationID, err)
	}
	return reservation
}

func requireDefiniteRejection(t *testing.T, err error, cause error) {
	t.Helper()
	var rejection *mcp.MutationRejection
	if !errors.As(err, &rejection) {
		t.Fatalf("error = %v, want definite non-admission (*mcp.MutationRejection)", err)
	}
	if cause != nil && !errors.Is(err, cause) {
		t.Fatalf("rejection = %v, want cause %v", err, cause)
	}
}

func requireAuthorityLost(t *testing.T, operation string, err error) {
	t.Helper()
	if !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("%s after revocation error = %v, want execution.ErrAuthorityLost", operation, err)
	}
}

func runLedgerConformance(t *testing.T, harness ledgerHarness) {
	ctx := context.Background()

	t.Run("bound authority", func(t *testing.T) {
		ledger := harness.NewLineage(t).Ledger()
		authority := ledger.Authority()
		if authority.Key.AgentSessionID == "" || authority.Key.AgentTurnID == "" || authority.Key.ExecutionEpoch <= 0 {
			t.Fatalf("Authority() = %#v, want a complete Turn execution identity", authority)
		}
		if err := ledger.Validate(ctx); err != nil {
			t.Fatalf("Validate() on live authority error = %v", err)
		}
		other := harness.NewLineage(t).Ledger().Authority()
		if other.Key.AgentSessionID == authority.Key.AgentSessionID {
			t.Fatalf("independent lineage reused Session %s", other.Key.AgentSessionID)
		}
	})

	t.Run("reservation identity", func(t *testing.T) {
		ledger := harness.NewLineage(t).Ledger()
		request := conformanceRequest("op-1", `{"amount":1,"operation_id":"op-1"}`)
		first := reserve(t, ledger, request)
		if first.ID == "" || first.State != mcp.MutationReserved || first.OperationID != "op-1" || first.ToolName != conformanceTool ||
			!jsonEqual(t, first.Arguments, request.Arguments) || first.Metadata != request.Metadata ||
			first.Provenance != provenanceOf(ledger) || len(first.Result) != 0 || first.LastError != "" {
			t.Fatalf("fresh reservation = %#v, want RESERVED with the request identity and this Turn's provenance", first)
		}
		again := reserve(t, ledger, request)
		if again.ID != first.ID || again.State != mcp.MutationReserved || again.Provenance != first.Provenance {
			t.Fatalf("identical reservation = %#v, want the existing reservation %s", again, first.ID)
		}
		second := reserve(t, ledger, conformanceRequest("op-2", `{"amount":1,"operation_id":"op-2"}`))
		if second.ID == first.ID || second.State != mcp.MutationReserved {
			t.Fatalf("second operation reservation = %#v, want a distinct RESERVED identity", second)
		}
	})

	t.Run("conditional state transitions", func(t *testing.T) {
		ledger := harness.NewLineage(t).Ledger()
		succeeded := reserve(t, ledger, conformanceRequest("op-succeed", `{"operation_id":"op-succeed"}`))
		failed := reserve(t, ledger, conformanceRequest("op-fail", `{"operation_id":"op-fail"}`))
		unknown := reserve(t, ledger, conformanceRequest("op-unknown", `{"operation_id":"op-unknown"}`))
		invalid := reserve(t, ledger, conformanceRequest("op-invalid-result", `{"operation_id":"op-invalid-result"}`))

		if err := ledger.CompleteMutation(ctx, failed.ID, json.RawMessage(`{}`)); !errors.Is(err, mcp.ErrMutationStateConflict) {
			t.Fatalf("CompleteMutation(RESERVED) error = %v, want ErrMutationStateConflict", err)
		}
		if err := ledger.MarkMutationUnknown(ctx, failed.ID, errors.New("ambiguous")); !errors.Is(err, mcp.ErrMutationStateConflict) {
			t.Fatalf("MarkMutationUnknown(RESERVED) error = %v, want ErrMutationStateConflict", err)
		}
		if err := ledger.StartMutation(ctx, succeeded.ID); err != nil {
			t.Fatalf("StartMutation() error = %v", err)
		}
		if err := ledger.StartMutation(ctx, succeeded.ID); !errors.Is(err, mcp.ErrMutationStateConflict) {
			t.Fatalf("second StartMutation() error = %v, want ErrMutationStateConflict", err)
		}
		if err := ledger.CompleteMutation(ctx, succeeded.ID, json.RawMessage(`{"value":1}`)); err != nil {
			t.Fatalf("CompleteMutation() error = %v", err)
		}
		for name, transition := range map[string]func() error{
			"CompleteMutation":    func() error { return ledger.CompleteMutation(ctx, succeeded.ID, json.RawMessage(`{"value":2}`)) },
			"FailMutation":        func() error { return ledger.FailMutation(ctx, succeeded.ID, errors.New("late failure")) },
			"MarkMutationUnknown": func() error { return ledger.MarkMutationUnknown(ctx, succeeded.ID, errors.New("late ambiguity")) },
		} {
			if err := transition(); !errors.Is(err, mcp.ErrMutationStateConflict) {
				t.Fatalf("%s(SUCCEEDED) error = %v, want ErrMutationStateConflict", name, err)
			}
		}
		observed := reserve(t, ledger, conformanceRequest("op-succeed", `{"operation_id":"op-succeed"}`))
		if observed.ID != succeeded.ID || observed.State != mcp.MutationSucceeded || !jsonEqual(t, observed.Result, json.RawMessage(`{"value":1}`)) {
			t.Fatalf("completed reservation = %#v, want SUCCEEDED with the first recorded result", observed)
		}

		if err := ledger.FailMutation(ctx, failed.ID, errors.New("conformance failure")); err != nil {
			t.Fatalf("FailMutation(RESERVED) error = %v", err)
		}
		observed = reserve(t, ledger, conformanceRequest("op-fail", `{"operation_id":"op-fail"}`))
		if observed.ID != failed.ID || observed.State != mcp.MutationFailed || observed.LastError != "conformance failure" || len(observed.Result) != 0 {
			t.Fatalf("failed reservation = %#v, want FAILED with its cause", observed)
		}

		if err := ledger.StartMutation(ctx, unknown.ID); err != nil {
			t.Fatalf("StartMutation() error = %v", err)
		}
		if err := ledger.MarkMutationUnknown(ctx, unknown.ID, errors.New("ambiguous")); err != nil {
			t.Fatalf("MarkMutationUnknown(IN_FLIGHT) error = %v", err)
		}
		if err := ledger.CompleteMutation(ctx, unknown.ID, json.RawMessage(`{}`)); !errors.Is(err, mcp.ErrMutationStateConflict) {
			t.Fatalf("CompleteMutation(UNKNOWN) error = %v, want ErrMutationStateConflict", err)
		}
		if observed = reserve(t, ledger, conformanceRequest("op-unknown", `{"operation_id":"op-unknown"}`)); observed.State != mcp.MutationUnknown {
			t.Fatalf("ambiguous reservation = %#v, want UNKNOWN", observed)
		}

		if err := ledger.StartMutation(ctx, invalid.ID); err != nil {
			t.Fatalf("StartMutation() error = %v", err)
		}
		if err := ledger.CompleteMutation(ctx, invalid.ID, json.RawMessage(`{`)); err == nil {
			t.Fatal("CompleteMutation() accepted an invalid JSON result")
		}
		if observed = reserve(t, ledger, conformanceRequest("op-invalid-result", `{"operation_id":"op-invalid-result"}`)); observed.State != mcp.MutationInFlight {
			t.Fatalf("reservation after rejected completion = %#v, want IN_FLIGHT", observed)
		}

		if err := ledger.StartMutation(ctx, "missing-reservation"); !errors.Is(err, mcp.ErrMutationStateConflict) {
			t.Fatalf("StartMutation(unknown ID) error = %v, want ErrMutationStateConflict", err)
		}
	})

	t.Run("same-Turn replay conflict", func(t *testing.T) {
		ledger := harness.NewLineage(t).Ledger()
		request := conformanceRequest("op-1", `{"amount":1,"operation_id":"op-1"}`)
		original := reserve(t, ledger, request)

		_, err := ledger.ReserveMutation(ctx, conformanceRequest("op-1", `{"amount":2,"operation_id":"op-1"}`))
		requireDefiniteRejection(t, err, mcp.ErrMutationOperationConflict)
		changedMetadata := request
		changedMetadata.Metadata.ExternalResourceID = "counter-2"
		_, err = ledger.ReserveMutation(ctx, changedMetadata)
		requireDefiniteRejection(t, err, mcp.ErrMutationOperationConflict)

		if again := reserve(t, ledger, request); again.ID != original.ID || again.State != mcp.MutationReserved {
			t.Fatalf("reservation after conflicts = %#v, want the original %s unchanged", again, original.ID)
		}
	})

	t.Run("admission closure", func(t *testing.T) {
		turn := harness.NewLineage(t)
		ledger := turn.Ledger()
		admitted := reserve(t, ledger, conformanceRequest("op-admitted", `{"operation_id":"op-admitted"}`))
		turn.CloseAdmission(t)

		_, err := ledger.ReserveMutation(ctx, conformanceRequest("op-late", `{"operation_id":"op-late"}`))
		requireDefiniteRejection(t, err, mcp.ErrMutationAdmissionClosed)
		if err := ledger.Validate(ctx); err != nil {
			t.Fatalf("Validate() after admission closure error = %v, want live authority", err)
		}
		// Draining: a mutation admitted before closure still reaches a durable outcome.
		if err := ledger.StartMutation(ctx, admitted.ID); err != nil {
			t.Fatalf("StartMutation(admitted before closure) error = %v", err)
		}
		if err := ledger.CompleteMutation(ctx, admitted.ID, json.RawMessage(`{"value":1}`)); err != nil {
			t.Fatalf("CompleteMutation(admitted before closure) error = %v", err)
		}
	})

	t.Run("definite and ambiguous non-admission", func(t *testing.T) {
		ledger := harness.NewLineage(t).Ledger()
		_, err := ledger.ReserveMutation(ctx, mcp.MutationRequest{ToolName: conformanceTool, Arguments: json.RawMessage(`{}`)})
		requireDefiniteRejection(t, err, nil)
		_, err = ledger.ReserveMutation(ctx, conformanceRequest("op-invalid", `{`))
		requireDefiniteRejection(t, err, nil)

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = ledger.ReserveMutation(canceled, conformanceRequest("op-ambiguous", `{"operation_id":"op-ambiguous"}`))
		var rejection *mcp.MutationRejection
		if err == nil || errors.As(err, &rejection) {
			t.Fatalf("ReserveMutation(interrupted persistence) error = %v, want an ambiguous failure that is not definite non-admission", err)
		}
		if retried := reserve(t, ledger, conformanceRequest("op-ambiguous", `{"operation_id":"op-ambiguous"}`)); retried.State != mcp.MutationReserved {
			t.Fatalf("reservation after ambiguous failure = %#v, want RESERVED", retried)
		}
	})

	t.Run("authority loss", func(t *testing.T) {
		turn := harness.NewLineage(t)
		ledger := turn.Ledger()
		request := conformanceRequest("op-1", `{"operation_id":"op-1"}`)
		inFlight := reserve(t, ledger, request)
		if err := ledger.StartMutation(ctx, inFlight.ID); err != nil {
			t.Fatal(err)
		}
		reserved := reserve(t, ledger, conformanceRequest("op-2", `{"operation_id":"op-2"}`))
		turn.Revoke(t)

		requireAuthorityLost(t, "Validate()", ledger.Validate(ctx))
		_, err := ledger.ReserveMutation(ctx, conformanceRequest("op-3", `{"operation_id":"op-3"}`))
		requireAuthorityLost(t, "ReserveMutation()", err)
		requireAuthorityLost(t, "StartMutation()", ledger.StartMutation(ctx, reserved.ID))
		requireAuthorityLost(t, "CompleteMutation()", ledger.CompleteMutation(ctx, inFlight.ID, json.RawMessage(`{}`)))
		requireAuthorityLost(t, "FailMutation()", ledger.FailMutation(ctx, inFlight.ID, errors.New("failure")))
		requireAuthorityLost(t, "MarkMutationUnknown()", ledger.MarkMutationUnknown(ctx, inFlight.ID, errors.New("ambiguous")))
		requireAuthorityLost(t, "AcknowledgeReplay()", ledger.AcknowledgeReplay(ctx, inFlight.ID, request))
		started := time.Now().UTC()
		requireAuthorityLost(t, "RecordRead()", ledger.RecordRead(ctx, mcp.ReadEvidence{
			ToolName: "conformance_read", Request: json.RawMessage(`{}`), Result: json.RawMessage(`{}`), StartedAt: started, FinishedAt: started,
		}))
	})

	t.Run("read evidence durability", func(t *testing.T) {
		turn := harness.NewLineage(t)
		ledger := turn.Ledger()
		started := time.Now().UTC().Truncate(time.Millisecond)
		succeeded := mcp.ReadEvidence{
			ToolName: "conformance_read", Request: json.RawMessage(`{"key":"counter-1"}`), Result: json.RawMessage(`{"value":3}`),
			StartedAt: started, FinishedAt: started.Add(5 * time.Millisecond),
		}
		failed := mcp.ReadEvidence{
			ToolName: "conformance_read", Request: json.RawMessage(`{"key":"missing"}`), LastError: "read tool failed",
			StartedAt: started, FinishedAt: started.Add(time.Millisecond),
		}
		if err := ledger.RecordRead(ctx, succeeded); err != nil {
			t.Fatalf("RecordRead(succeeded) error = %v", err)
		}
		if err := ledger.RecordRead(ctx, failed); err != nil {
			t.Fatalf("RecordRead(failed) error = %v", err)
		}
		for name, invalid := range map[string]mcp.ReadEvidence{
			"missing tool name":           {Request: json.RawMessage(`{}`), Result: json.RawMessage(`{}`), StartedAt: started, FinishedAt: started},
			"finished before started":     {ToolName: "conformance_read", Request: json.RawMessage(`{}`), Result: json.RawMessage(`{}`), StartedAt: started, FinishedAt: started.Add(-time.Millisecond)},
			"failure with a result":       {ToolName: "conformance_read", Request: json.RawMessage(`{}`), Result: json.RawMessage(`{}`), LastError: "failed", StartedAt: started, FinishedAt: started},
			"success with invalid result": {ToolName: "conformance_read", Request: json.RawMessage(`{}`), Result: json.RawMessage(`{`), StartedAt: started, FinishedAt: started},
		} {
			if err := ledger.RecordRead(ctx, invalid); err == nil {
				t.Fatalf("RecordRead(%s) succeeded, want rejection", name)
			}
		}
		turn.Revoke(t)
		requireAuthorityLost(t, "RecordRead()", ledger.RecordRead(ctx, succeeded))

		reads := turn.Reads(t)
		if len(reads) != 2 {
			t.Fatalf("durable reads = %#v, want exactly the two accepted records", reads)
		}
		if reads[0].ToolName != "conformance_read" || !jsonEqual(t, reads[0].Request, succeeded.Request) ||
			!jsonEqual(t, reads[0].Result, succeeded.Result) || reads[0].LastError != "" {
			t.Fatalf("first durable read = %#v, want the successful read", reads[0])
		}
		if reads[1].ToolName != "conformance_read" || !jsonEqual(t, reads[1].Request, failed.Request) ||
			len(reads[1].Result) != 0 || reads[1].LastError != "read tool failed" {
			t.Fatalf("second durable read = %#v, want the failed read without a result", reads[1])
		}
	})
}

// runLedgerLineageConformance specifies retry lineage: a successor Turn in
// the same Session replays its ancestors' mutations.
func runLedgerLineageConformance(t *testing.T, harness lineageHarness) {
	ctx := context.Background()

	t.Run("successor authority", func(t *testing.T) {
		turn := harness.NewLineage(t)
		ledger := turn.Ledger()
		authority := ledger.Authority()
		successor := harness.Retry(t, turn).Ledger()
		next := successor.Authority()
		if next.Key.AgentSessionID != authority.Key.AgentSessionID || next.Key.AgentTurnID == authority.Key.AgentTurnID {
			t.Fatalf("retry authority = %#v, want a new Turn in Session %s", next, authority.Key.AgentSessionID)
		}
		if err := successor.Validate(ctx); err != nil {
			t.Fatalf("successor Validate() error = %v", err)
		}
		requireAuthorityLost(t, "ended predecessor Validate()", ledger.Validate(ctx))
	})

	t.Run("successor replay", func(t *testing.T) {
		turn := harness.NewLineage(t)
		ancestor := turn.Ledger()
		succeededRequest := conformanceRequest("op-succeed", `{"amount":7,"operation_id":"op-succeed"}`)
		failedRequest := conformanceRequest("op-fail", `{"amount":1,"operation_id":"op-fail"}`)
		succeeded := reserve(t, ancestor, succeededRequest)
		if err := ancestor.StartMutation(ctx, succeeded.ID); err != nil {
			t.Fatal(err)
		}
		if err := ancestor.CompleteMutation(ctx, succeeded.ID, json.RawMessage(`{"value":7}`)); err != nil {
			t.Fatal(err)
		}
		failed := reserve(t, ancestor, failedRequest)
		if err := ancestor.FailMutation(ctx, failed.ID, errors.New("conformance failure")); err != nil {
			t.Fatal(err)
		}
		ancestorProvenance := provenanceOf(ancestor)

		successor := harness.Retry(t, turn).Ledger()
		replayed := reserve(t, successor, succeededRequest)
		if replayed.ID != succeeded.ID || replayed.State != mcp.MutationSucceeded || replayed.Provenance != ancestorProvenance ||
			!jsonEqual(t, replayed.Result, json.RawMessage(`{"value":7}`)) {
			t.Fatalf("successor reservation = %#v, want the ancestor's SUCCEEDED reservation with ancestor provenance", replayed)
		}
		for range 2 {
			if err := successor.AcknowledgeReplay(ctx, replayed.ID, succeededRequest); err != nil {
				t.Fatalf("AcknowledgeReplay() error = %v, want idempotent acknowledgment", err)
			}
		}
		replayedFailure := reserve(t, successor, failedRequest)
		if replayedFailure.ID != failed.ID || replayedFailure.State != mcp.MutationFailed || replayedFailure.LastError != "conformance failure" ||
			replayedFailure.Provenance != ancestorProvenance {
			t.Fatalf("successor failed reservation = %#v, want the ancestor's FAILED reservation", replayedFailure)
		}
		if err := successor.AcknowledgeReplay(ctx, replayedFailure.ID, failedRequest); err != nil {
			t.Fatalf("AcknowledgeReplay(FAILED) error = %v", err)
		}

		_, err := successor.ReserveMutation(ctx, conformanceRequest("op-succeed", `{"amount":9,"operation_id":"op-succeed"}`))
		requireDefiniteRejection(t, err, mcp.ErrMutationOperationConflict)
		if err := successor.AcknowledgeReplay(ctx, "missing-reservation", succeededRequest); !errors.Is(err, mcp.ErrMutationOperationConflict) {
			t.Fatalf("AcknowledgeReplay(unknown source) error = %v, want ErrMutationOperationConflict", err)
		}
		if err := successor.AcknowledgeReplay(ctx, failed.ID, succeededRequest); !errors.Is(err, mcp.ErrMutationOperationConflict) {
			t.Fatalf("AcknowledgeReplay(mismatched source) error = %v, want ErrMutationOperationConflict", err)
		}
		if err := successor.StartMutation(ctx, succeeded.ID); !errors.Is(err, mcp.ErrMutationStateConflict) {
			t.Fatalf("successor StartMutation(ancestor reservation) error = %v, want ErrMutationStateConflict", err)
		}

		unrelated := harness.NewLineage(t).Ledger()
		fresh := reserve(t, unrelated, succeededRequest)
		if fresh.ID == succeeded.ID || fresh.State != mcp.MutationReserved || fresh.Provenance != provenanceOf(unrelated) {
			t.Fatalf("unrelated lineage reservation = %#v, want a fresh RESERVED reservation of its own", fresh)
		}
	})

}

func TestMemoryMCPLedgerConformance(t *testing.T) {
	t.Parallel()
	harness := &memoryLedgerHarness{ledgers: memoryledger.New()}
	runLedgerConformance(t, harness)
	runLedgerLineageConformance(t, harness)
}

type memoryLedgerHarness struct {
	ledgers *memoryledger.Ledgers
	next    int
}

func (harness *memoryLedgerHarness) NewLineage(t *testing.T) ledgerTurn {
	t.Helper()
	harness.next++
	session := fmt.Sprintf("session-%d", harness.next)
	return harness.admit(t, memoryledger.Turn{Authority: execution.TurnAuthority{
		Key: execution.Key{
			AssignmentID: fmt.Sprintf("participant-%d", harness.next), AgentSessionID: session,
			AgentTurnID: session + "-turn-1", ExecutionEpoch: 1,
			RuntimeProfileName: "conformance", RuntimeProfileVersion: "v1",
		},
		ControlRevision: 1,
	}})
}

func (harness *memoryLedgerHarness) admit(t *testing.T, turn memoryledger.Turn) *memoryLedgerTurn {
	t.Helper()
	ledger, err := harness.ledgers.Admit(turn)
	if err != nil {
		t.Fatalf("Admit(%s) error = %v", turn.Authority.Key.AgentTurnID, err)
	}
	return &memoryLedgerTurn{harness: harness, authority: turn.Authority, ledger: ledger, number: 1}
}

type memoryLedgerTurn struct {
	harness   *memoryLedgerHarness
	authority execution.TurnAuthority
	ledger    mcp.Ledger
	number    int
}

func (turn *memoryLedgerTurn) Ledger() mcp.Ledger { return turn.ledger }

func (harness *memoryLedgerHarness) Retry(t *testing.T, ended ledgerTurn) ledgerTurn {
	t.Helper()
	turn := ended.(*memoryLedgerTurn)
	turn.Revoke(t)
	next := turn.authority
	next.Key.AgentTurnID = fmt.Sprintf("%s-turn-%d", next.Key.AgentSessionID, turn.number+1)
	successor := turn.harness.admit(t, memoryledger.Turn{Authority: next, RetryOfTurnID: turn.authority.Key.AgentTurnID})
	successor.number = turn.number + 1
	return successor
}

func (turn *memoryLedgerTurn) CloseAdmission(t *testing.T) {
	t.Helper()
	if err := turn.harness.ledgers.CloseAdmission(turn.authority.Key); err != nil {
		t.Fatalf("CloseAdmission() error = %v", err)
	}
}

func (turn *memoryLedgerTurn) Revoke(t *testing.T) {
	t.Helper()
	if err := turn.harness.ledgers.Revoke(turn.authority.Key); err != nil {
		t.Fatalf("Revoke() error = %v", err)
	}
}

func (turn *memoryLedgerTurn) Reads(*testing.T) []mcp.ReadEvidence {
	return turn.harness.ledgers.Reads(turn.authority.Key)
}
