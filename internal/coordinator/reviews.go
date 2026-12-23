package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Submission is what a person submits with a Human Action in Omnigrex
// (UI-Q12, Q18, decision 0108). The core records By as who acted and checks no
// role of theirs, which is the caller's decision. Key makes a repeated
// submission act once.
type Submission struct {
	By   repository.Person
	Key  string
	Text string
}

// checked is the submission of the action with a text that every store can
// hold, and the operation that its entry has. A submission without a key or a
// person is ErrInvalid.
func (submission Submission) checked(action string) (Submission, string, error) {
	person := submission.By
	if submission.Key == "" || strings.ContainsRune(submission.Key, 0) || person.Kind != repository.PersonOmnigrexUser || person.Name == "" || person.ExternalID == "" {
		return Submission{}, "", fmt.Errorf("a Human Action needs its idempotency key and the Omnigrex user who acts: %w", repository.ErrInvalid)
	}
	if submission.Text = storable(submission.Text); strings.TrimSpace(submission.Text) == "" {
		submission.Text = ""
	}
	return submission, action + ":" + submission.Key, nil
}

// storable is text as every store can hold it.
func storable(text string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "")
}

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
	submission, operation, err := submission.checked("review")
	if err != nil {
		return repository.Entry{}, err
	}
	if submission.Text == "" && len(comments) == 0 && verdict != definition.ReviewApproved {
		return repository.Entry{}, fmt.Errorf("a Review that does not approve needs a text or a comment: %w", repository.ErrInvalid)
	}
	comments = slices.Clone(comments)
	for index := range comments {
		comments[index].Path, comments[index].Text = storable(comments[index].Path), storable(comments[index].Text)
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
		reads, err := coordinator.reads(ctx, "", referenceOf(item))
		if err != nil {
			return repository.Entry{}, err
		}
		proposal, reference, err := coordinator.currentChangeProposal(ctx, reads, item)
		if err != nil {
			return repository.Entry{}, err
		}
		event := humanEvent{kind: definition.TriggerReview, value: verdict, delivery: operation, actor: submission.By, input: input, review: &entry}
		outcome := ignored
		if len(reference) != 0 {
			entry.ChangeProposal, entry.Review.Commit = proposal.Number, proposal.Head
			event.revision = proposal.Head
			reviewed := item.Clone()
			reviewed.ChangeProposal = reference
			outcome, err = coordinator.fire(ctx, reads, event, reviewed)
		}
		if err == nil && outcome != changed && outcome != refused {
			next := item.Clone()
			next.Entries = []repository.Entry{entry}
			_, err = coordinator.saveChange(ctx, next)
		}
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

// currentChangeProposal reads the Work Item's Change Proposal with its
// reference: its association, or, before an outcome recorded one, the one that
// a resume would adopt (Q20). The reference is nil without one.
func (coordinator *Coordinator) currentChangeProposal(ctx context.Context, reads integration.Reads, item repository.WorkItem) (integration.ChangeProposal, json.RawMessage, error) {
	reference := item.ChangeProposal
	if len(reference) == 0 {
		branch, err := reads.Branch(ctx)
		if err != nil || len(branch.Adoptable) == 0 {
			return integration.ChangeProposal{}, nil, err
		}
		reference = branch.Adoptable
	}
	proposal, err := reads.ChangeProposal(ctx, reference)
	if err != nil || proposal.State == integration.ChangeProposalReplaced {
		return integration.ChangeProposal{}, nil, err
	}
	return proposal, reference, nil
}
