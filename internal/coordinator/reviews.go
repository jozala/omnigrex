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

// ReviewCommit is the commit that a Review given now judges, the head of the Work
// Item's Change Proposal, or "" when there is none to judge. While the Code Host
// cannot be read, unknown is why nobody can tell (UI-Q41).
func (coordinator *Coordinator) ReviewCommit(ctx context.Context, workItem string) (commit, unknown string, err error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return "", "", fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	_, proposal, err := judged(ctx, coordinator.readsWhenNeeded(ctx, item), item)
	if unknown, failed := unread(err, "so nobody can tell which commit a Review judges"); failed && ctx.Err() == nil {
		coordinator.config.Logger.WarnContext(ctx, "the Code Host cannot be read, so the commit that a Review judges is not known", "work_item", workItem, "error", err)
		return "", unknown, nil
	}
	return proposal.Head, "", err
}

// judged is the Change Proposal that a Review of item judges, with its
// reference, or none: one that another one replaced under its number is not the
// Work Item's any more.
func judged(ctx context.Context, reads integration.Reads, item repository.WorkItem) (json.RawMessage, integration.ChangeProposal, error) {
	reference, err := currentChangeProposal(ctx, reads, item)
	if err != nil || len(reference) == 0 {
		return nil, integration.ChangeProposal{}, err
	}
	proposal, err := reads.ChangeProposal(ctx, reference)
	if err != nil || proposal.State == integration.ChangeProposalReplaced {
		return nil, integration.ChangeProposal{}, err
	}
	return reference, proposal, nil
}

// SubmitReview records the review that a person gives in Omnigrex (UI-Q26), with
// the submission's text: its verdict, one of definition.ReviewApproved,
// ReviewChangesRequested, and ReviewCommented, on its commit, which the person
// saw (ReviewCommit), with its comments. A Review of another commit than the
// head of the Work Item's Change Proposal is refused, since it says nothing about
// what there is now. A verdict fires the review trigger by the
// rules that a review on the Code Host does, but for the role of the person. A
// Work Item without a Change Proposal gets a Review without a commit, which
// starts nothing. The mirroring posts it on the Change Proposal, or on the
// Linked Issue without one. A Review that does not approve and says nothing is
// refused, and one of an unknown verdict or on impossible lines is ErrInvalid.
//
// The Review and what it starts are stored in one save of the Work Item, also
// when it starts nothing, so of two submissions of a key at once the later one
// is stale and finds the first.
func (coordinator *Coordinator) SubmitReview(ctx context.Context, workItem string, submission Submission, review repository.Review) (ActionResult, error) {
	submission, operation, err := submission.checked(actionReview)
	if err != nil {
		return ActionResult{}, err
	}
	review.Comments = slices.Clone(review.Comments)
	for index := range review.Comments {
		comment := &review.Comments[index]
		comment.Path, comment.Text = storableText(comment.Path), storableText(comment.Text)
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
		entry := repository.Entry{
			Kind: repository.EntryReview, Author: submission.By, At: coordinator.config.Now(), Text: submission.Text, Operation: operation, Review: &review,
		}
		if err := repository.ValidateEntry(entry); err != nil {
			return ActionResult{}, err
		}
		if submission.Text == "" && len(review.Comments) == 0 && review.Verdict != definition.ReviewApproved {
			return ActionResult{Reason: "a Review that does not approve needs a text or a comment."}, nil
		}
		event := humanEvent{kind: definition.TriggerReview, value: review.Verdict, delivery: operation, actor: submission.By, input: input, review: &entry}
		admitted, err := coordinator.admitReview(ctx, event, item)
		if reason := notAdmitted(""); errors.As(err, &reason) {
			// Looked up again: an equal submission may have been accepted since, and
			// what it started have moved the Change Proposal.
			if first, repeated, err := coordinator.acted(ctx, workItem, repository.EntryReview, operation, submission.By); err != nil || repeated {
				return first, err
			}
			return ActionResult{Reason: string(reason)}, nil
		}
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
	return ActionResult{}, fmt.Errorf("record a Review of Work Item %s: %w", workItem, repository.ErrStale)
}

// admitReview decides what the Review of event starts, by the rules of a
// review on the Code Host, and completes its entry with the Change Proposal that
// it judges, if there is one. It refuses a Review of another commit than its head.
func (coordinator *Coordinator) admitReview(ctx context.Context, event humanEvent, item repository.WorkItem) (admission, error) {
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(item))
	if err != nil {
		return admission{}, err
	}
	reference, proposal, err := judged(ctx, reads, item)
	if err != nil {
		return admission{}, err
	}
	switch commit := event.review.Review.Commit; {
	case commit == proposal.Head:
	case proposal.Head == "":
		return admission{}, refusal("the Work Item has no Change Proposal now, so there is no commit to review.")
	case commit == "":
		return admission{}, refusal("the Work Item has a Change Proposal by now. Look at it, then give the Review of its commit.")
	default:
		return admission{}, refusal("the Change Proposal is at another commit by now than the one that you reviewed. Look at what changed, then give the Review again.")
	}
	if len(reference) == 0 {
		return admission{}, nil
	}
	event.review.ChangeProposal, event.revision = proposal.Number, proposal.Head
	if len(item.Attempts) == 0 {
		// Nobody started the Work Item, so no Workflow answers the Review.
		return admission{}, nil
	}
	item.ChangeProposal = reference
	return coordinator.admit(ctx, reads, event, item, nil)
}
