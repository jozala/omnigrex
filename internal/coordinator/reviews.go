package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// actionReview is the action of a Review in Omnigrex.
const actionReview = "review"

// SubmitReview records the Review that a person gives in Omnigrex (UI-Q26):
// verdict, one of definition.ReviewApproved, ReviewChangesRequested, and
// ReviewCommented, on the current head of the Work Item's Change Proposal, with
// the submission's text and comments. A verdict fires the review trigger by the
// rules that a review on the Code Host does, but for the role of the person. A
// Work Item without a Change Proposal gets the Review without a commit, which
// starts nothing. The mirroring posts it on the Change Proposal, or on the
// Linked Issue without one. A Review that does not approve and says nothing is
// refused, and one of an unknown verdict or on impossible lines is ErrInvalid.
//
// The Review and what it starts are stored in one save of the Work Item, also
// when it starts nothing, so of two submissions of a key at once the later one
// is stale and finds the first.
func (coordinator *Coordinator) SubmitReview(ctx context.Context, workItem string, submission Submission, verdict string, comments []repository.InlineComment) (ActionResult, error) {
	submission, operation, err := submission.checked(actionReview)
	if err != nil {
		return ActionResult{}, err
	}
	comments = slices.Clone(comments)
	for index := range comments {
		comments[index].Path, comments[index].Text = storableText(comments[index].Path), storableText(comments[index].Text)
	}
	input, err := json.Marshal(integration.TriggerInput{Review: operation})
	if err != nil {
		return ActionResult{}, err
	}
	// stored is whether an earlier round of the loop may have stored the Review.
	stored := false
	for range staleRetries {
		// The Work Item is read before its conversation: a Review with the same
		// key that is stored in between makes the save stale.
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return ActionResult{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		if first, repeated, err := coordinator.acted(ctx, workItem, repository.EntryReview, operation, submission.By); err != nil || repeated {
			return first.unlessOwn(stored), err
		}
		if submission.Text == "" && len(comments) == 0 && verdict != definition.ReviewApproved {
			return ActionResult{Reason: "a Review that does not approve needs a text or a comment."}, nil
		}
		entry := repository.Entry{
			Kind: repository.EntryReview, Author: submission.By, At: coordinator.config.Now(), Text: submission.Text, Operation: operation,
			Review: &repository.Review{Verdict: verdict, Comments: comments},
		}
		event := humanEvent{kind: definition.TriggerReview, value: verdict, delivery: operation, actor: submission.By, input: input, review: &entry}
		admitted, err := coordinator.admitReview(ctx, event, item)
		if err != nil {
			return ActionResult{}, err
		}
		if !admitted.admits() {
			admitted = admission{next: item.Clone()}
		}
		err = coordinator.commit(ctx, event, item, admitted)
		if errors.Is(err, repository.ErrStale) || errors.Is(err, repository.ErrOutcomeUnknown) {
			stored = stored || errors.Is(err, repository.ErrOutcomeUnknown)
			continue
		}
		if err != nil {
			return ActionResult{}, fmt.Errorf("record a Review of Work Item %s: %w", workItem, err)
		}
		if err := coordinator.drain(ctx, workItem); err != nil {
			coordinator.config.Logger.WarnContext(ctx, "the effects of a Review did not all run; the effect worker runs them again", "work_item", workItem, "error", err)
		}
		return ActionResult{Accepted: true, By: submission.By}, nil
	}
	return ActionResult{}, fmt.Errorf("record the Review %s of Work Item %s: %w", operation, workItem, repository.ErrStale)
}

// admitReview decides what the Review of event starts, by the rules of a
// review on the Code Host, and completes its entry with the Change Proposal
// and the head that it judges, if the Work Item has one that is not replaced.
func (coordinator *Coordinator) admitReview(ctx context.Context, event humanEvent, item repository.WorkItem) (admission, error) {
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(item))
	if err != nil {
		return admission{}, err
	}
	reference, err := currentChangeProposal(ctx, reads, item)
	if err != nil || len(reference) == 0 {
		return admission{}, err
	}
	proposal, err := reads.ChangeProposal(ctx, reference)
	if err != nil || proposal.State == integration.ChangeProposalReplaced {
		return admission{}, err
	}
	event.review.ChangeProposal, event.review.Review.Commit, event.revision = proposal.Number, proposal.Head, proposal.Head
	if len(item.Attempts) == 0 {
		// Nobody started the Work Item, so no Workflow answers the Review.
		return admission{}, nil
	}
	item.ChangeProposal = reference
	return coordinator.admit(ctx, reads, event, item, nil)
}
