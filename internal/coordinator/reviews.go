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
// starts nothing. It returns the recorded Review, for a repeated key the first
// one.
//
// The Review and what it starts are stored in one save of the Work Item, also
// when it starts nothing, so of two submissions of a key at once the later one
// is stale and finds the first.
func (coordinator *Coordinator) SubmitReview(ctx context.Context, workItem string, submission Submission, verdict string, comments []repository.InlineComment) (repository.Entry, error) {
	submission, operation, err := submission.checked(actionReview)
	if err != nil {
		return repository.Entry{}, err
	}
	if submission.Text == "" && len(comments) == 0 && verdict != definition.ReviewApproved {
		return repository.Entry{}, fmt.Errorf("a Review that does not approve needs a text or a comment: %w", repository.ErrInvalid)
	}
	comments = slices.Clone(comments)
	for index := range comments {
		comments[index].Path, comments[index].Text = storableText(comments[index].Path), storableText(comments[index].Text)
	}
	input, err := json.Marshal(integration.TriggerInput{Review: operation})
	if err != nil {
		return repository.Entry{}, err
	}
	for range staleRetries {
		// The Work Item is read before its conversation: a Review with the same
		// key that is stored in between makes the save stale.
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return repository.Entry{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		if recorded, err := coordinator.recordedReview(ctx, workItem, operation); err != nil {
			return repository.Entry{}, err
		} else if recorded != nil {
			return *recorded, nil
		}
		entry := repository.Entry{
			Kind: repository.EntryReview, Author: submission.By, At: coordinator.config.Now(), Text: submission.Text, Operation: operation,
			Review: &repository.Review{Verdict: verdict, Comments: comments},
		}
		event := humanEvent{kind: definition.TriggerReview, value: verdict, delivery: operation, actor: submission.By, input: input, review: &entry}
		admitted, err := coordinator.admitReview(ctx, event, item)
		if err != nil {
			return repository.Entry{}, err
		}
		if !admitted.admits() {
			admitted = admission{next: item.Clone()}
		}
		err = coordinator.commit(ctx, event, item, admitted)
		if errors.Is(err, repository.ErrStale) || errors.Is(err, repository.ErrOutcomeUnknown) {
			continue
		}
		if err != nil {
			return repository.Entry{}, fmt.Errorf("record a Review of Work Item %s: %w", workItem, err)
		}
		if err := coordinator.drain(ctx, workItem); err != nil {
			coordinator.config.Logger.WarnContext(ctx, "the effects of a Review did not all run; the effect worker runs them again", "work_item", workItem, "error", err)
		}
		recorded, err := coordinator.recordedReview(ctx, workItem, operation)
		if err != nil || recorded == nil {
			return repository.Entry{}, errors.Join(err, fmt.Errorf("read the Review %s of Work Item %s", operation, workItem))
		}
		return *recorded, nil
	}
	return repository.Entry{}, fmt.Errorf("record the Review %s of Work Item %s: %w", operation, workItem, repository.ErrStale)
}

// admitReview decides what the Review of event starts, by the rules of a
// review on the Code Host, and completes its entry with the Change Proposal
// and the head that it judges, if the Work Item has one that is not replaced.
func (coordinator *Coordinator) admitReview(ctx context.Context, event humanEvent, item repository.WorkItem) (admission, error) {
	reads, err := coordinator.reads(ctx, "", referenceOf(item))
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
	item.ChangeProposal = reference
	return coordinator.admit(ctx, reads, event, item, nil)
}
