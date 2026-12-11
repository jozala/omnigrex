package coordinator_test

// V7 fix round 2 (M9): Recovery takes a recovered Turn's head and base
// branches from the Change Proposal its persisted intent froze, so that a
// recovered open_pr or publish_changes reconciles against the base the Turn
// launched on, not one read again later. This also holds for a Turn that
// adopted the branch's open Pull Request, whose Work Item has no Change
// Proposal association: the intent is the only record of the refs.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// frozenProposalIntent returns the Turn's request whose intent names the
// Change Proposal #2 on base branch release, as freezeGrant froze it.
func frozenProposalIntent(t *testing.T, turn *liveTurn) (frozenProposal, coordinator.RecoveredTurn) {
	t.Helper()
	decoded, err := coordinator.DecodeTurn(turn.claimed.Request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	proposal := frozenProposal{
		PullRequest: githubprovider.PullRequest{
			ID: 9001, Number: 2, HeadRef: "omnigrex/issue-1", BaseRef: "release", BaseRepositoryID: 9123,
		},
		Head: "0123456789abcdef0123456789abcdef01234567",
	}
	reference, err := githubprovider.EncodePullRequest(proposal.PullRequest)
	if err != nil {
		t.Fatal(err)
	}
	decoded.ChangeProposal = &coordinator.TurnChangeProposal{Reference: reference, Head: proposal.Head}
	intent, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	request := turn.claimed.Request
	request.Intent = intent
	return proposal, coordinator.RecoveredTurn{Request: request, Key: turn.claimed.Key}
}

// frozenProposal is the Change Proposal a Turn's intent froze: the GitHub
// provider's reference and the head.
type frozenProposal struct {
	githubprovider.PullRequest
	Head string
}

func wantFrozenRefs(t *testing.T, recovery mcp.MutationRecovery, proposal frozenProposal) {
	t.Helper()
	github := recoveredGitHub(t, recovery)
	want := mcpgithub.RecoveredChangeProposal{ID: "9001", HeadRef: proposal.HeadRef, BaseRef: proposal.BaseRef, PullRequestID: proposal.ID, PullRequestNumber: proposal.Number}
	if github.ChangeProposal == nil || *github.ChangeProposal != want {
		t.Errorf("recovered Change Proposal = %+v, want %+v from the frozen intent", github.ChangeProposal, want)
	}
	if github.TurnChangeProposalID != "9001" || github.ExpectedHeadSHA != proposal.Head {
		t.Errorf("recovered Turn pin = (%q, %q), want the Change Proposal 9001 at %s", github.TurnChangeProposalID, github.ExpectedHeadSHA, proposal.Head)
	}
}

// M9: a recovered declaration of a Turn on the Change Proposal carries the
// head and base branches its intent froze.
func TestRecoveryTakesTheRefsFromTheFrozenIntent(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	proposal, recovered := frozenProposalIntent(t, turn)

	recovery, err := turn.h.coordinator.Recovery(context.Background(), recovered, turn.ledger.reservation(t, "declare-1"))
	if err != nil {
		t.Fatalf("Recovery() error = %v", err)
	}
	wantFrozenRefs(t, recovery, proposal)
}

// M9: a Turn that adopted the branch's open Pull Request has no Change
// Proposal association; its lost publish_changes is admitted for recovery
// with the head and base branches of the adopted Pull Request its intent
// froze.
func TestRecoveryOfAnAdoptedTurnTakesTheRefsFromTheFrozenIntent(t *testing.T) {
	turn := newLiveTurn(t)
	turn.succeed(t, mcp.ToolPublishChanges, "publish-1", map[string]any{"message": "Add the greeting"})
	item, err := turn.h.workItems.WorkItems.Get(context.Background(), turn.workItem)
	if err != nil {
		t.Fatal(err)
	}
	if len(item.ChangeProposal) != 0 {
		t.Fatalf("Change Proposal association = %s, want none for an adopting Turn", item.ChangeProposal)
	}
	proposal, recovered := frozenProposalIntent(t, turn)
	reservation := turn.ledger.reservation(t, "publish-1")
	// The platform's persisted publication evidence of the reservation.
	recovered.Publication = &mcpgithub.PublicationRecord{MutationReservation: reservation, InvocationNumber: 1}

	recovery, err := turn.h.coordinator.Recovery(context.Background(), recovered, reservation)
	if err != nil {
		t.Fatalf("Recovery() of the adopted Turn's publish_changes error = %v", err)
	}
	wantFrozenRefs(t, recovery, proposal)
}
