package coordinator_test

// F2b (ledger carry-over from V1p r1): the proposed Git tip of a
// publish_changes reservation has one implementation, the claimed
// execution's platform ports, which the execution platform binds to the
// claim's own lease. The ports the coordinator registers for a Turn pass
// the tip on to the claimed Turn's Ports; no second, execution-key based
// publication port of the coordinator records it.

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// recordedTip is one proposed publication tip a platform port recorded.
type recordedTip struct {
	mutationID, tip string
}

// platformTips are the platform ports of one claimed execution, which
// record the proposed publication tips that reach them.
type platformTips struct {
	authority execution.TurnAuthority

	mutex    sync.Mutex
	recorded []recordedTip
}

func (ports *platformTips) Authority() execution.TurnAuthority { return ports.authority }

func (ports *platformTips) RecordProposedPublicationTip(_ context.Context, mutationID, tip string) error {
	ports.mutex.Lock()
	defer ports.mutex.Unlock()
	ports.recorded = append(ports.recorded, recordedTip{mutationID: mutationID, tip: tip})
	return nil
}

func (ports *platformTips) tips() []recordedTip {
	ports.mutex.Lock()
	defer ports.mutex.Unlock()
	return slices.Clone(ports.recorded)
}

// hexObjectID reports whether value is a full hexadecimal Git object ID.
func hexObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

// launchLive launches the development Turn of a newly bound Issue on h
// with a recording ledger, the claimed execution's platform ports that
// ports returns for the claim's authority (the harness's own when nil), and
// its MCP session initialized.
func launchLive(t *testing.T, h *harness, ports func(execution.TurnAuthority) mcp.TurnPorts) *liveTurn {
	t.Helper()
	claimed := h.claimed(h.bind(h.openIssue()))
	ledger := newRecordingLedger(claimed.Ledger.Authority())
	claimed.Ledger = ledger
	if ports != nil {
		claimed.Ports = ports(ledger.Authority())
	}
	hooks, err := h.launch(claimed)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := hooks.RegisterCapabilities(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("RegisterCapabilities() error = %v", err)
	}
	t.Cleanup(func() { h.gateway.Revoke(registered.Registration) })
	turn := &liveTurn{h: h, ledger: ledger, registration: registered.Registration, grant: registered.Grant, claimed: claimed}
	turn.post(t, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"coordinator-test","version":"1.0.0"}}}`, http.StatusOK)
	turn.post(t, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, http.StatusAccepted)
	decoded, err := coordinator.DecodeTurn(claimed.Request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	turn.workItem = decoded.WorkItem
	return turn
}

func TestPublishChangesRecordsItsProposedTipThroughTheClaimedExecutionsPorts(t *testing.T) {
	var platform *platformTips
	turn := launchLive(t, newHarness(t), func(authority execution.TurnAuthority) mcp.TurnPorts {
		platform = &platformTips{authority: authority}
		return platform
	})
	ledger := turn.ledger

	turn.succeed(t, mcp.ToolPublishChanges, "publish-1", map[string]any{"message": "Add the greeting"})

	reservation := ledger.reservation(t, "publish-1")
	if reservation.State != mcp.MutationSucceeded {
		t.Fatalf("publish-1 = %+v, want it SUCCEEDED", reservation)
	}
	tips := platform.tips()
	if len(tips) != 1 {
		t.Fatalf("proposed publication tips the claimed execution's ports recorded = %+v, want exactly the one of publish-1: "+
			"the coordinator must pass the tip on to the claimed Turn's Ports, its only implementation", tips)
	}
	if tips[0].mutationID != reservation.ID || !hexObjectID(tips[0].tip) {
		t.Errorf("recorded tip = %+v, want a full Git object ID for reservation %s", tips[0], reservation.ID)
	}
}
