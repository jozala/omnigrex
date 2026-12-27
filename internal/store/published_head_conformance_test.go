package store_test

// The published heads of a Work Item, which the evidence of a published Change
// Proposal reads (decision 0080, amended 2026-12-27): one contract of the ports that
// both platform bindings give the Turns of the coordinator.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// boundExecution is what a binding gives the application of a claimed Turn.
type boundExecution struct {
	turnexecution.Turn
	ledger mcp.Ledger
	ports  mcp.TurnPorts
}

// publishingHarness claims executions with what their application is bound to.
type publishingHarness interface {
	platformHarness
	// NewSessionOf provisions a Session of a new Participant of the owner.
	NewSessionOf(t *testing.T, owner string) platformSession
	// ClaimBound claims the next runnable Turn execution.
	ClaimBound(t *testing.T) boundExecution
}

func runPublishedHeadConformance(t *testing.T, newHarness func(t *testing.T) publishingHarness) {
	t.Helper()
	harness, owner := newHarness(t), uuid.NewString()
	begin := func(owner string) boundExecution {
		session := harness.NewSessionOf(t, owner)
		submitPlatform(t, session, platformRequest(session, uuid.NewString(), "publish"))
		turn := harness.ClaimBound(t)
		bindRuntime(t, turn)
		return turn
	}
	publisher := begin(owner)
	if err := publisher.OpenMutationAdmission(t.Context()); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	head := func(digit string) string { return strings.Repeat(digit, 40) }
	for _, mutation := range []struct {
		head, tool string
		changed    bool
		settle     func(ledger mcp.Ledger, id string, result json.RawMessage) error
	}{
		{head: head("1"), tool: mcp.ToolPublishChanges, changed: true},
		{head: head("2"), tool: mcp.ToolPublishChanges},
		{head: head("3"), tool: mcp.ToolOpenPR, changed: true},
		{head: head("4"), tool: mcp.ToolPublishChanges, changed: true, settle: func(ledger mcp.Ledger, id string, _ json.RawMessage) error {
			return ledger.MarkMutationUnknown(t.Context(), id, errors.New("response lost"))
		}},
	} {
		reserved, err := publisher.ledger.ReserveMutation(t.Context(), mcp.MutationRequest{OperationID: "settle-" + mutation.head[:1], ToolName: mutation.tool, Arguments: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatalf("ReserveMutation(%s) error = %v", mutation.tool, err)
		}
		if err := publisher.ledger.StartMutation(t.Context(), reserved.ID); err != nil {
			t.Fatalf("StartMutation(%s) error = %v", mutation.tool, err)
		}
		settle := mutation.settle
		if settle == nil {
			settle = func(ledger mcp.Ledger, id string, result json.RawMessage) error {
				return ledger.CompleteMutation(t.Context(), id, result)
			}
		}
		if err := settle(publisher.ledger, reserved.ID, json.RawMessage(fmt.Sprintf(`{"head":%q,"branch":"omnigrex/w-1","changed":%t}`, mutation.head, mutation.changed))); err != nil {
			t.Fatalf("settle %s error = %v", mutation.tool, err)
		}
	}
	for reader, turn := range map[string]struct {
		boundExecution
		sees bool
	}{
		"the Turn that published":                        {publisher, true},
		"a Turn of another Participant of the Work Item": {begin(owner), true},
		"a Turn of another Work Item":                    {begin(uuid.NewString()), false},
	} {
		heads, ok := turn.ports.(mcpgithub.PublishedHeadPorts)
		if !ok {
			t.Fatalf("the ports %T know no published heads", turn.ports)
		}
		for what, tc := range map[string]struct {
			head string
			want bool
		}{
			"a published head":                       {head("1"), turn.sees},
			"a head with nothing to publish":         {head("2"), false},
			"the head of an opened Pull Request":     {head("3"), false},
			"a publication whose outcome is unknown": {head("4"), false},
			"a head that Omnigrex did not touch":     {head("5"), false},
		} {
			if got, err := heads.HasPublishedHead(t.Context(), tc.head); err != nil || got != tc.want {
				t.Errorf("%s: %s = %t, %v, want %t", reader, what, got, err, tc.want)
			}
		}
	}
}

func TestMemoryPublishedHeadConformance(t *testing.T) {
	t.Parallel()
	runPublishedHeadConformance(t, func(t *testing.T) publishingHarness { return newMemoryPlatformHarness(t).(*memoryPlatformHarness) })
}
