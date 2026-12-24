package coordinator_test

// F2b (audit 39a and 39b, V3 r2 carry-over): an activation whose review
// watermark is not of the Work Item's associated Change Proposal has no
// review evidence at all. ObserveReview refuses with
// definition.ErrOutcomeEvidence before it reads GitHub, so a review on
// GitHub, whatever its ID, can never stand in for that activation's own.
// The refusal is what tells it apart from the watermark comparison, which
// reads the Change Proposal and its reviews first.

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
)

func TestReviewEvidenceIsRefusedForAnActivationWithoutTheAssociatedProposalsWatermark(t *testing.T) {
	// The coordinator holds the Reviewer App's credential, so nothing but
	// the refusal keeps ObserveReview from reading the Change Proposal.
	h := newHarness(t)
	reads := &countedChangeProposalReads{permissionGitHub: h.permissions}
	h.config.Provider.GitHub = reads
	h.config.Provider.ReviewerCredential = func(ctx context.Context, _, _ string, _ int64) (string, error) {
		return appCredentials{harness: h}.token(ctx, scenario.ReviewerApp)
	}
	var err error
	if err = h.recompose(h.config); err != nil {
		t.Fatalf("compose the coordinator: %v", err)
	}
	turn := launchLive(t, h, nil)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	// The published declaration associated the Turn's Change Proposal with
	// the Work Item; the development activation was submitted before any
	// association, so it recorded no watermark of that Change Proposal.
	item, err := turn.h.workItems.WorkItems.Get(context.Background(), turn.workItem)
	if err != nil {
		t.Fatal(err)
	}
	association, err := githubprovider.DecodePullRequest(item.ChangeProposal)
	if err != nil || association.ID == 0 {
		t.Fatalf("Change Proposal association = %s, %v, want the published Change Proposal", item.ChangeProposal, err)
	}
	activation := turn.recordedOutcome(t)
	if watermark, err := githubprovider.DecodeReviewWatermark(activation.EvidenceState); err != nil || watermark.ChangeProposal == association.ID {
		t.Fatalf("activation %+v already holds a watermark of Change Proposal %d (%v)", activation, association.ID, err)
	}

	_, ports := turn.h.stage.registered(t)
	review, ok := ports.(completestage.ReviewPorts)
	if !ok {
		t.Fatalf("the registered ports %T observe no review", ports)
	}
	before := reads.count.Load()
	evidence, err := review.ObserveReview(context.Background())
	if !errors.Is(err, definition.ErrOutcomeEvidence) {
		t.Fatalf("ObserveReview() = %+v, %v, want the refusal %v", evidence, err, definition.ErrOutcomeEvidence)
	}
	if got := reads.count.Load() - before; got != 0 {
		t.Errorf("ObserveReview() read the Change Proposal %d times before refusing, want the refusal before any GitHub read", got)
	}
}

// countedChangeProposalReads counts the Change Proposal and review reads of
// the coordinator's own GitHub, which ObserveReview reads through.
type countedChangeProposalReads struct {
	*permissionGitHub
	count atomic.Int32
}

func (github *countedChangeProposalReads) GetPullRequest(ctx context.Context, credential, owner, repository string, pullRequest int) (githubapi.PullRequest, error) {
	github.count.Add(1)
	return github.permissionGitHub.GetPullRequest(ctx, credential, owner, repository, pullRequest)
}

func (github *countedChangeProposalReads) ListPullRequestReviews(ctx context.Context, credential, owner, repository string, pullRequest int) ([]githubapi.Review, error) {
	github.count.Add(1)
	return github.permissionGitHub.ListPullRequestReviews(ctx, credential, owner, repository, pullRequest)
}
