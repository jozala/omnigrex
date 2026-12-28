package store_test

// V7 review round 1: the retry lineage edges that the carry-over 1
// conformance of turn_retry_lineage_conformance_test.go left open.
//
//   - A retry that never opened mutation admission admitted nothing to the
//     MCP ledger, so the lineage continues past it: a retry of that retry
//     replays what the Turn before it settled (memory lineageParent; the
//     PostgreSQL lineage root). Run on both bindings.
//   - A request cannot retry itself: Canonicalize refuses RetryOf == ID.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestMemoryRetryLineageSkipsANeverAdmittedRetry(t *testing.T) {
	t.Parallel()
	runRetryLineageSkipsANeverAdmittedRetry(t, newMemoryLineagePlatform)
}

func runRetryLineageSkipsANeverAdmittedRetry(t *testing.T, newPlatform lineagePlatformFactory) {
	ctx := context.Background()
	harness := &platformLineageHarness{platform: newPlatform(t)}
	first := harness.NewLineage(t).(*platformLedgerTurn)
	request := conformanceRequest("op-skip", `{"amount":5,"operation_id":"op-skip"}`)
	settled := settleMutation(t, first.Ledger(), request)
	harness.end(t, first)

	// The retry is claimed and fails before it opens mutation admission, as
	// a Turn whose launch fails does.
	unadmitted := platformRequest(first.session, "request-"+uuid.NewString(), "retry")
	unadmitted.RetryOf = first.request.ID
	acceptance := submitPlatform(t, first.session, unadmitted)
	claimed := claimPlatform(t, harness.platform, "lineage-unadmitted", 64)
	if claimed.Authority().Key.AgentTurnID != acceptance.AgentTurnID {
		t.Fatalf("claimed Turn %s, want the unadmitted retry %s", claimed.Authority().Key.AgentTurnID, acceptance.AgentTurnID)
	}
	if err := claimed.CloseMutationAdmission(ctx); err != nil {
		t.Fatalf("CloseMutationAdmission() of the unadmitted retry error = %v", err)
	}
	if err := claimed.PublishResult(ctx, failedTechnical()); err != nil {
		t.Fatalf("PublishResult() of the unadmitted retry error = %v", err)
	}
	consumeDelivery(t, requireDelivery(t, harness.platform, conformanceRoute, "lineage-consumer", time.Minute))

	retry := platformRequest(first.session, "request-"+uuid.NewString(), "retry")
	retry.RetryOf = unadmitted.ID
	third := harness.launch(t, first.session, retry)
	replayed := reserve(t, third.Ledger(), request)
	if replayed.ID != settled.ID || replayed.State != mcp.MutationSucceeded || replayed.Provenance != provenanceOf(first.Ledger()) {
		t.Fatalf("reservation of the retry of an unadmitted retry = %#v, want the first Turn's SUCCEEDED reservation", replayed)
	}
}

func TestCanonicalizeRefusesARequestThatRetriesItself(t *testing.T) {
	t.Parallel()
	request := turnexecution.TurnRequest{ID: "request-1", SessionID: uuid.NewString(), Route: conformanceRoute, Intent: []byte(`{"task":"retry"}`)}
	request.RetryOf = request.ID
	if _, err := turnexecution.Canonicalize(request); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
		t.Fatalf("Canonicalize(a request retrying itself) error = %v, want ErrTurnRequestInvalid", err)
	}
	request.RetryOf = "request-0"
	if _, err := turnexecution.Canonicalize(request); err != nil {
		t.Fatalf("Canonicalize(a retry of another request) error = %v, want it valid", err)
	}
}
