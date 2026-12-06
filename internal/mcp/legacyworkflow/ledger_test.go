package legacyworkflow

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
)

// Capabilities receive the Turn ports, never the ledger: they cannot reach
// reservation, settlement, or read recording outside the gateway's
// per-Session serialization and drain, and formatting never shows the lease.
func TestTurnPortsHideTheLedgerAndRedactTheLease(t *testing.T) {
	lease := store.AgentTurnLease{
		ID: "turn", AgentParticipantID: "participant", AgentSessionID: "session", ExecutionEpoch: 1,
		OwnerID: "owner", OwnerToken: "owner-token-secret",
	}
	ledger, err := NewLedger(&store.Store{}, lease)
	if err != nil {
		t.Fatal(err)
	}
	ports, ok := portsFor(ledger)
	if !ok {
		t.Fatal("ledger has no Turn ports")
	}
	var capabilityView mcp.TurnPorts = ports
	if _, ok := capabilityView.(execution.AuthorityFence); ok {
		t.Fatal("Turn ports expose the authority fence")
	}
	if _, ok := capabilityView.(mcp.Ledger); ok {
		t.Fatal("Turn ports expose the ledger")
	}
	if capabilityView.Authority() != ledger.Authority() {
		t.Fatal("Turn ports carry a different authority")
	}
	for _, value := range []any{ledger, ports} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
			if formatted := fmt.Sprintf(format, value); strings.Contains(formatted, "owner-token-secret") {
				t.Fatalf("%s formatted the owner token: %s", format, formatted)
			}
		}
	}
}
