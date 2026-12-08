package coordinator_test

// Phase-two V2 (carry-over 5 of the V1 PostgreSQL part, Q22): a Work Item
// has one Participant per Agent Profile, each with its own Agent Session,
// and Recovery rebuilds a lost execution's scope only for the Session of the
// Participant that the Turn's activation names. A persisted request and key
// that name another Participant's Session, even consistently, are refused:
// otherwise a reservation could be reconciled under the authority of a
// Session that never held the Turn.

import (
	"context"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
)

func TestRecoveryRefusesAnotherParticipantsSession(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	ctx := context.Background()
	item, err := turn.h.workItems.WorkItems.Get(ctx, turn.workItem)
	if err != nil {
		t.Fatal(err)
	}
	item.Participants = append(item.Participants, repository.Participant{ID: "participant-reviewer", Profile: "reviewer", SessionID: "session-reviewer"})
	if _, err := turn.h.workItems.WorkItems.Save(ctx, item); err != nil {
		t.Fatalf("Save() of the reviewer Participant error = %v", err)
	}
	reservation := turn.ledger.reservation(t, "declare-1")

	// The Turn's own Session is recovered.
	if _, err := turn.h.coordinator.Recovery(ctx, coordinator.RecoveredTurn{Request: turn.claimed.Request, Key: turn.claimed.Key}, reservation); err != nil {
		t.Fatalf("Recovery() of the Turn's own Session error = %v", err)
	}
	for name, session := range map[string]struct{ participant, session string }{
		"another Participant's Session":            {"participant-reviewer", "session-reviewer"},
		"its Session under the Turn's Participant": {turn.claimed.Key.AssignmentID, "session-reviewer"},
		"a Session of no Participant":              {turn.claimed.Key.AssignmentID, "session-unknown"},
	} {
		request, key := turn.claimed.Request, turn.claimed.Key
		request.SessionID, key.AgentSessionID, key.AssignmentID = session.session, session.session, session.participant
		_, err := turn.h.coordinator.Recovery(ctx, coordinator.RecoveredTurn{Request: request, Key: key}, reservation)
		if !errors.Is(err, mcp.ErrInvalidMutationReconciliation) {
			t.Errorf("%s: Recovery() error = %v, want ErrInvalidMutationReconciliation", name, err)
		}
	}
}
