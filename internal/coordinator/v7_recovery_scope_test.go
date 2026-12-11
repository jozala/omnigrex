package coordinator_test

// V7 review round 1: the recovery scope of a Turn that worked on a Change
// Proposal, so far pinned only by the Pi gate lost-terminal-mutation-
// response. Recovery rebuilds the GitHub context of a recovered Turn from
// its persisted Turn intent: the Change Proposal the Turn was pinned to (its
// identity, Omnigrex's head branch of the Issue, and its Pull Request), and
// the head the Turn checked out, so that a lost submit_review of a recovered
// Reviewer Turn reconciles against that exact head. A Turn whose intent
// names no Change Proposal recovers none.
//
// The intent of this Turn froze no refs: Recovery then takes the head
// branch as Omnigrex's branch of the Issue and carries no base branch. An
// intent that froze its head and base branches recovers those (V7 r2 M9,
// v7_r2_recovery_test.go). The Reviewer App's actor ID is not known to the
// coordinator, so the scope does not carry it.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

type githubRecoveryContext interface {
	GitHubRecovery() mcpgithub.Recovery
}

func recoveredGitHub(t *testing.T, recovery mcp.MutationRecovery) mcpgithub.Recovery {
	t.Helper()
	context, ok := recovery.Scope.Context.(githubRecoveryContext)
	if !ok {
		t.Fatalf("recovered scope context %T carries no GitHub recovery", recovery.Scope.Context)
	}
	return context.GitHubRecovery()
}

func TestRecoveryCarriesTheChangeProposalOfTheTurn(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	reservation := turn.ledger.reservation(t, "declare-1")
	ctx := context.Background()

	plain, err := turn.h.coordinator.Recovery(ctx, coordinator.RecoveredTurn{Request: turn.claimed.Request, Key: turn.claimed.Key}, reservation)
	if err != nil {
		t.Fatalf("Recovery() error = %v", err)
	}
	if github := recoveredGitHub(t, plain); github.ChangeProposal != nil || github.TurnChangeProposalID != "" || github.ExpectedHeadSHA != "" {
		t.Errorf("recovered GitHub context of a Turn without a Change Proposal = %+v, want none", github)
	}

	// The persisted intent of a Turn that worked on the Change Proposal, as
	// a review Stage Turn's names it.
	decoded, err := coordinator.DecodeTurn(turn.claimed.Request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	const head = "0123456789abcdef0123456789abcdef01234567"
	reference, err := githubprovider.EncodePullRequest(githubprovider.PullRequest{ID: 9001, Number: 2})
	if err != nil {
		t.Fatal(err)
	}
	decoded.ChangeProposal = &coordinator.TurnChangeProposal{Reference: reference, Head: head}
	intent, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	request := turn.claimed.Request
	request.Intent = intent
	recovery, err := turn.h.coordinator.Recovery(ctx, coordinator.RecoveredTurn{Request: request, Key: turn.claimed.Key}, reservation)
	if err != nil {
		t.Fatalf("Recovery() of a Turn on the Change Proposal error = %v", err)
	}
	github := recoveredGitHub(t, recovery)
	want := mcpgithub.RecoveredChangeProposal{ID: "9001", HeadRef: "omnigrex/issue-1", PullRequestID: 9001, PullRequestNumber: 2}
	if github.ChangeProposal == nil || *github.ChangeProposal != want {
		t.Errorf("recovered Change Proposal = %+v, want %+v", github.ChangeProposal, want)
	}
	if github.TurnChangeProposalID != "9001" || github.ExpectedHeadSHA != head {
		t.Errorf("recovered Turn pin = (%q, %q), want the Change Proposal 9001 at %s", github.TurnChangeProposalID, github.ExpectedHeadSHA, head)
	}
	subject, err := githubprovider.DecodeSubject(decoded.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if github.WorkflowID != decoded.WorkItem || github.Role != decoded.Role || github.Issue.Number != subject.Issue.Number {
		t.Errorf("recovered GitHub context = %+v, want the Turn's Work Item, Role, and Issue", github)
	}
}
