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

// reviewNames names a Review by its verdict, for a person to read.
var reviewNames = map[string]string{
	definition.ReviewApproved: "a Review that approves", definition.ReviewChangesRequested: "a Review that requests changes",
	definition.ReviewCommented: "a Review that only comments",
}

// ReviewStart is what a Review with Verdict starts now: Stage, or nothing, for Reason.
// Warning is what else a person should know before (warning), such as that the Review
// moves the work to Human Handoff, and then there is no Reason.
type ReviewStart struct{ Verdict, Stage, Warning, Reason string }

// reviewing completes available with the commit that a Review of item given now
// judges, with what each verdict starts by the rules governed, or with why nobody can
// tell, and with why no agent reads a Review any more.
func (coordinator *Coordinator) reviewing(ctx context.Context, reads integration.Reads, item repository.WorkItem, governed func() (governing, error), available *Available) error {
	_, active := item.ActiveAttempt()
	if merged(item) && !active {
		available.ReviewUnread = refusalReason(integration.Refusal{Cause: integration.RefusedMerged})
	}
	reference, proposal, err := judged(ctx, reads, item)
	if unknown, failed := coordinator.missing(ctx, item, err, "so nobody can tell which commit a Review judges"); failed && ctx.Err() == nil {
		available.ReviewUnknown = unknown
		return nil
	}
	if err != nil || proposal.Head == "" {
		return err
	}
	available.ReviewCommit = proposal.Head
	if proposal.State == integration.ChangeProposalMerged && !active {
		available.ReviewUnread = refusalReason(integration.Refusal{Cause: integration.RefusedMerged, ChangeProposal: proposal.Number})
	}
	// What the merge or the closure hinders is the same for every verdict.
	hindered := available.ReviewUnread
	if hindered == "" && item.Closed {
		hindered = refusalReason(closedRefusal(humanEvent{}, item))
	}
	var on *governing
	if hindered == "" && len(item.Attempts) != 0 {
		loaded, err := governed()
		reason, failed := unread(err, "so nobody can tell what a Review starts")
		if err != nil && (!failed || ctx.Err() != nil) {
			return err
		}
		on, hindered = &loaded, reason
	}
	for _, verdict := range []string{definition.ReviewApproved, definition.ReviewChangesRequested, definition.ReviewCommented} {
		start := ReviewStart{Verdict: verdict, Reason: hindered}
		if hindered == "" {
			if start, err = coordinator.reviewStart(ctx, reads, item, on, verdict, reference, proposal.Head); err != nil {
				return err
			}
		}
		available.ReviewStarts = append(available.ReviewStarts, start)
	}
	return nil
}

// reviewStart is what a Review with verdict of the head of the Change Proposal
// reference starts by the rules on.
func (coordinator *Coordinator) reviewStart(ctx context.Context, reads integration.Reads, item repository.WorkItem, on *governing, verdict string, reference json.RawMessage, head string) (ReviewStart, error) {
	start := ReviewStart{Verdict: verdict}
	event := humanEvent{kind: definition.TriggerReview, value: verdict, delivery: actionReview + "-asked:" + verdict, revision: head, asked: true}
	admitted, err := coordinator.admitJudged(ctx, reads, event, item, on, reference)
	reason, failed := unread(err, "so nobody can tell what a Review starts")
	switch {
	case failed && ctx.Err() == nil:
		start.Reason = reason
	case err != nil:
		return ReviewStart{}, err
	case admitted.admits():
		requested, _ := requestOf(admitted.next, event.delivery)
		start.Stage, start.Warning = requested.Stage, warning(admitted, event.delivery, "In that case review the new commit.")
	default:
		start.Reason = admitted.reason
	}
	return start, nil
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
// saw (Available.ReviewCommit), with its comments. A Review of another commit than the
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
				return first.unlessOwn(stored), err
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
		result := ActionResult{Accepted: true, By: submission.By}
		result.WaitsFor, result.DroppedOnNewCommit = waiting(admitted.next, operation)
		return result, nil
	}
	return ActionResult{}, fmt.Errorf("record a Review of Work Item %s: %w", workItem, repository.ErrStale)
}

// admitReview decides what the Review of event starts, by the rules of a
// review on the Code Host, and completes its entry with the Change Proposal that
// it judges, if there is one. It refuses a Review of another commit than its head.
func (coordinator *Coordinator) admitReview(ctx context.Context, event humanEvent, item repository.WorkItem) (admission, error) {
	reads := coordinator.readsForPerson(ctx, coordinator.referenceOf(item))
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
	return coordinator.admitJudged(ctx, reads, event, item, nil, reference)
}

// admitJudged decides what the Review of event on the Change Proposal reference
// starts by the rules on, or nil to load them.
func (coordinator *Coordinator) admitJudged(ctx context.Context, reads integration.Reads, event humanEvent, item repository.WorkItem, on *governing, reference json.RawMessage) (admission, error) {
	if len(item.Attempts) == 0 {
		return admission{reason: "nobody started the Work Item yet, so no Workflow answers a Review."}, nil
	}
	associate(&item, reference)
	return coordinator.admit(ctx, reads, event, item, on)
}
