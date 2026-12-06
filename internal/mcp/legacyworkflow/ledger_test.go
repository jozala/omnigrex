package legacyworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
)

func fencedLease() store.AgentTurnLease {
	return store.AgentTurnLease{
		AgentTurn: store.AgentTurn{
			AgentTurnSpec: store.AgentTurnSpec{AgentSessionID: "session", ControlRevision: 5},
			ID:            "turn", AgentParticipantID: "participant", ExecutionEpoch: 3,
		},
		JobLease: store.JobLease{Job: store.Job{LeaseToken: "job-lease-secret", JobSpec: store.JobSpec{
			AgentParticipantID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 3,
		}}},
		OwnerID: "owner", OwnerToken: "owner-token-secret",
		RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
	}
}

// The ledger reuses the store's Agent Turn fence: for one lease it reports
// exactly the Session fence's authority, including the Runtime Profile, and
// classifies fence loss the same way.
func TestLedgerAndSessionFenceShareOneAuthority(t *testing.T) {
	database, lease := &store.Store{}, fencedLease()
	turn, err := database.AgentTurnSession(lease, lease.ExecutionKey())
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := NewLedger(database, lease)
	if err != nil {
		t.Fatal(err)
	}
	want := execution.TurnAuthority{Key: execution.Key{
		AssignmentID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 3,
		RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
	}, ControlRevision: 5}
	if ledger.Authority() != turn.Authority() || ledger.Authority() != want {
		t.Fatalf("ledger authority = %#v, Session authority = %#v, want %#v", ledger.Authority(), turn.Authority(), want)
	}

	// Malformed lease material loses the fence before any database access.
	lost := lease
	lost.OwnerToken = ""
	if ledger, err = NewLedger(database, lost); err != nil {
		t.Fatal(err)
	}
	if turn, err = database.AgentTurnSession(lost, lost.ExecutionKey()); err != nil {
		t.Fatal(err)
	}
	ledgerErr, sessionErr := ledger.Validate(t.Context()), turn.Validate(t.Context())
	for name, err := range map[string]error{"ledger": ledgerErr, "Session": sessionErr} {
		if !errors.Is(err, store.ErrAgentTurnFenceLost) || !errors.Is(err, execution.ErrAuthorityLost) {
			t.Fatalf("%s Validate() = %v, want fence loss classified as authority loss", name, err)
		}
	}
	if ledgerErr.Error() != sessionErr.Error() {
		t.Fatalf("ledger fence loss %q differs from Session fence loss %q", ledgerErr, sessionErr)
	}
}

func TestLedgerRejectsLeaseOutsideTheFence(t *testing.T) {
	lease := fencedLease()
	lease.JobLease.AgentTurnID = "other"
	if ledger, err := NewLedger(&store.Store{}, lease); !errors.Is(err, mcp.ErrInvalidConfiguration) || ledger != nil {
		t.Fatalf("NewLedger() = (%v, %v), want invalid configuration", ledger, err)
	}
}

// Capabilities receive the Turn ports, never the ledger: they cannot reach
// reservation, settlement, or read recording outside the gateway's
// per-Session serialization and drain, and formatting never shows the lease.
func TestTurnPortsHideTheLedgerAndRedactTheLease(t *testing.T) {
	ledger, err := NewLedger(&store.Store{}, fencedLease())
	if err != nil {
		t.Fatal(err)
	}
	var capabilityView mcp.TurnPorts = ledger.ports()
	if _, ok := capabilityView.(execution.AuthorityFence); ok {
		t.Fatal("Turn ports expose the authority fence")
	}
	if _, ok := capabilityView.(mcp.Ledger); ok {
		t.Fatal("Turn ports expose the ledger")
	}
	if capabilityView.Authority() != ledger.Authority() {
		t.Fatal("Turn ports carry a different authority")
	}
	for _, value := range []any{ledger, ledger.ports()} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
			if formatted := fmt.Sprintf(format, value); strings.Contains(formatted, "secret") {
				t.Fatalf("%s formatted lease material: %s", format, formatted)
			}
		}
	}
}

// readStore records the read evidence the ledger persists.
type readStore struct {
	Store
	leases []store.AgentTurnLease
	reads  []store.ReadInvocation
}

func (s *readStore) AgentTurnAuthority(lease store.AgentTurnLease) (execution.AuthorityFence, error) {
	return (&store.Store{}).AgentTurnAuthority(lease)
}

func (s *readStore) RecordReadInvocation(_ context.Context, lease store.AgentTurnLease, read store.ReadInvocation) (store.ReadInvocationRecord, error) {
	s.leases, s.reads = append(s.leases, lease), append(s.reads, read)
	return store.ReadInvocationRecord{}, nil
}

func TestRecordReadPersistsTheExactEvidenceUnderTheTurnLease(t *testing.T) {
	durable, lease := &readStore{}, fencedLease()
	ledger, err := NewLedger(durable, lease)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	evidence := mcp.ReadEvidence{
		ToolName: mcp.ToolGetIssue, Request: json.RawMessage(`{"number":12}`), Result: json.RawMessage(`{"title":"Issue"}`),
		LastError: "partial", StartedAt: started, FinishedAt: started.Add(time.Second),
	}
	if err := ledger.RecordRead(t.Context(), evidence); err != nil {
		t.Fatal(err)
	}
	want := store.ReadInvocation{
		ToolName: mcp.ToolGetIssue, Request: json.RawMessage(`{"number":12}`), Result: json.RawMessage(`{"title":"Issue"}`),
		LastError: "partial", StartedAt: started, FinishedAt: started.Add(time.Second),
	}
	if len(durable.reads) != 1 || !reflect.DeepEqual(durable.reads[0], want) {
		t.Fatalf("recorded reads = %#v, want %#v", durable.reads, want)
	}
	if len(durable.leases) != 1 || !reflect.DeepEqual(durable.leases[0], lease) {
		t.Fatal("read was not recorded under the Turn lease")
	}
}
