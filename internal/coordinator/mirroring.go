package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Mirror handles the next thing that is due in the mirroring of a Work Item to
// its Linked Issue, and reports whether there was any (UI-Q41): it posts one
// entry of the conversation, in their order, or creates the Issue or writes its
// title, description, and state. It runs beside the Workflow, whose effects
// never wait for it. A try that fails is retried like an effect, and given up
// after its retries, or at once when no retry can cure it, so nothing after it
// waits for good; the failure then shows on the Work Item (MirroringFailures)
// and is logged. It is no error of the worker; only a repository failure is.
func (coordinator *Coordinator) Mirror(ctx context.Context) (bool, error) {
	mirroring := coordinator.config.Repositories.Mirroring
	due, err := mirroring.Due(ctx, coordinator.config.Now(), 1)
	if err != nil || len(due) == 0 {
		return false, err
	}
	claimed := due[0]
	claimed.Tries++
	claimed.ClaimedUntil = coordinator.config.Now().Add(effectLease)
	if err := mirroring.Save(ctx, due[0], claimed); errors.Is(err, repository.ErrStale) {
		return true, nil
	} else if err != nil {
		return true, err
	}
	// handled is what the try was about, also when it failed.
	var handled int64
	written := false
	failure := coordinator.tryClaimed(ctx, "the mirroring", claimed.ClaimedUntil, func(ctx context.Context) (err error) {
		if claimed.Lane == repository.MirrorConversation {
			handled, written, err = coordinator.mirrorConversation(ctx, claimed)
		} else {
			handled, err = coordinator.mirrorIssue(ctx, claimed.WorkItem)
			written = err == nil
		}
		return err
	})
	if failure != nil && handled == 0 {
		// Nothing was tried, since the Work Item could not be read. The lane is
		// due again when the claim ends.
		return true, failure
	}
	next := claimed
	next.ClaimedUntil = time.Time{}
	now := coordinator.config.Now()
	givenUp := failure != nil && (claimed.Tries >= maxEffectTries || errors.Is(failure, integration.ErrPermanent))
	if failure == nil || givenUp {
		next.Handled, next.Tries, next.NotBefore = handled, 0, time.Time{}
	} else {
		next.NotBefore = now.Add(firstEffectRetry << (claimed.Tries - 1))
	}
	if givenUp {
		next.Failure, next.FailedAt = recordedError(failure), now
	} else if written {
		next.Failure, next.FailedAt = "", time.Time{}
	}
	if err := mirroring.Save(ctx, claimed, next); errors.Is(err, repository.ErrStale) {
		// Another worker took the lane over after the claim's lease.
		return true, nil
	} else if err != nil {
		return true, err
	}
	if givenUp {
		coordinator.config.Logger.ErrorContext(ctx, "the mirroring of a Work Item to its Linked Issue gave something up; the Workflow goes on",
			"work_item", claimed.WorkItem, "lane", string(claimed.Lane), "number", handled, "tries", claimed.Tries, "error", next.Failure)
	}
	return true, nil
}

// MirroringFailures are the lanes of the Work Item whose last failure still
// shows: mirroring did not work since (UI-Q41).
func (coordinator *Coordinator) MirroringFailures(ctx context.Context, workItem string) ([]repository.MirrorJob, error) {
	lanes, err := coordinator.config.Repositories.Mirroring.Lanes(ctx, workItem)
	return slices.DeleteFunc(lanes, func(lane repository.MirrorJob) bool { return lane.Failure == "" }), err
}

// mirrored reports whether an entry is posted on the Linked Issue, which its
// kind and origin alone decide (UI-Q33): what people do in Omnigrex, what
// agents say, question rounds, and Human Handoff notices are; what came from
// the Code Host, or is on a Change Proposal already, is not, and neither are
// Omnigrex's own reports, which are on the Issue already.
func mirrored(entry repository.Entry) bool {
	if entry.CommentID != 0 || entry.ChangeProposal != 0 {
		return false
	}
	switch entry.Kind {
	case repository.EntryQuestions, repository.EntryHandoff:
		return true
	case repository.EntryOutcome, repository.EntryStageOutput, repository.EntryRefusal:
		return false
	}
	return entry.Author.Kind == repository.PersonOmnigrexUser || entry.Author.Kind == repository.PersonAgent
}

// mirrorConversation posts the first entry after the ones that lane handled
// that is mirrored. It returns the position up to which the conversation is
// handled then, or 0 when it could not be read, and whether it posted an entry.
func (coordinator *Coordinator) mirrorConversation(ctx context.Context, lane repository.MirrorJob) (int64, bool, error) {
	item, conversation, err := coordinator.conversation(ctx, lane.WorkItem)
	if err != nil {
		return 0, false, err
	}
	handled := lane.Handled
	for _, entry := range conversation[min(int(lane.Handled), len(conversation)):] {
		handled = entry.Position
		if !mirrored(entry.Entry) {
			continue
		}
		posted, err := coordinator.mirroredEntry(ctx, item, entry)
		if err == nil {
			err = coordinator.config.Provider.PostEntry(ctx, posted)
		}
		return handled, err == nil, err
	}
	return handled, false, nil
}

// mirroredEntry is entry as the provider posts it, without the deployment's
// secrets.
func (coordinator *Coordinator) mirroredEntry(ctx context.Context, item repository.WorkItem, entry said) (integration.MirroredEntry, error) {
	posted := integration.MirroredEntry{
		Key: fmt.Sprintf("entry-%d", entry.Position), WorkItem: referenceOf(item), Kind: entry.Kind, Author: entry.Author,
		RoleDisplayName: coordinator.roleOf(item, entry.Activation), Text: coordinator.redact(entry.text),
	}
	var err error
	switch entry.Kind {
	case repository.EntryQuestions:
		posted.Round, err = coordinator.redactedRound(ctx, item.ID, entry.Round)
	case repository.EntryHandoff:
		handoff := item.Attempts[entry.Attempt-1].Handoff
		posted.Handoff, err = coordinator.actionContext(ctx, item, repository.Effect{
			ID: handoff.Activation + ":" + listOnHandoff + ":0", Attempt: entry.Attempt, Activation: handoff.Activation,
		})
	}
	return posted, err
}

// roleOf is the display name of the Role that runs activation, or "".
func (coordinator *Coordinator) roleOf(item repository.WorkItem, activation string) string {
	for _, attempt := range item.Attempts {
		for _, candidate := range attempt.Activations {
			if candidate.ID == activation {
				metadata, _ := coordinator.config.Roles.Lookup(attempt.StageRoles[candidate.Stage])
				return metadata.DisplayName
			}
		}
	}
	return ""
}

func (coordinator *Coordinator) redactedRound(ctx context.Context, workItem, id string) (collaboration.Round, error) {
	state, err := coordinator.config.Repositories.Collaboration.Get(ctx, workItem)
	if err != nil {
		return collaboration.Round{}, fmt.Errorf("read the collaboration of Work Item %s: %w", workItem, err)
	}
	index := slices.IndexFunc(state.Rounds, func(round collaboration.Round) bool { return round.ID == id })
	if index < 0 {
		return collaboration.Round{}, fmt.Errorf("the collaboration of Work Item %s holds no question round %s", workItem, id)
	}
	round := state.Rounds[index]
	round.Introduction = coordinator.redact(round.Introduction)
	round.Questions = slices.Clone(round.Questions)
	for index := range round.Questions {
		round.Questions[index].Body = coordinator.redact(round.Questions[index].Body)
	}
	return round, nil
}

// mirrorIssue brings the Linked Issue to the Work Item's title, description,
// and state as they are now, or creates it, and returns the number of the last
// change that this handles, or 0 when the Work Item could not be read.
func (coordinator *Coordinator) mirrorIssue(ctx context.Context, workItem string) (int64, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return 0, fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	handled, provider := item.Mirror.Changes, coordinator.config.Provider
	texts := slices.Clone(item.Texts)
	for index := range texts {
		texts[index].Title, texts[index].Description = coordinator.redact(texts[index].Title), coordinator.redact(texts[index].Description)
	}
	if item.Issue.ID == 0 {
		created, err := provider.CreateIssue(ctx, integration.IssueCreation{WorkItem: referenceOf(item), Texts: texts, Asked: item.Mirror.Asked})
		if err != nil {
			return handled, err
		}
		holds := len(texts)
		if created.Earlier {
			// It is not known which of the revisions the earlier try wrote; if
			// there are more than one, the next write finds out.
			holds = 1
		}
		return handled, coordinator.recordWritten(ctx, workItem, created, holds, true)
	}
	write := integration.IssueWrite{WorkItem: referenceOf(item), Takeover: item.Mirror.Texts == 0, Unseen: editedSince(item)}
	holds := 0
	if item.Mirror.Texts < len(texts) {
		write.Texts, holds = texts[max(item.Mirror.Texts, 1)-1:], len(texts)
	}
	if item.Mirror.Closed != item.Closed {
		write.Closed = &item.Closed
	}
	if write.Texts == nil && write.Closed == nil {
		return handled, nil
	}
	written, err := provider.WriteIssue(ctx, write)
	if err != nil {
		return handled, err
	}
	return handled, coordinator.recordWritten(ctx, workItem, written, holds, write.Closed != nil)
}

// recordWritten records that the Issue holds the revision of number holds,
// unless that is 0, and, if the write was about it, whether it is closed, and
// links the Issue to a Work Item that has none. When people edited the Issue
// meanwhile, their edit is applied instead of the revision. What the Issue
// still lacks after that is requested again.
func (coordinator *Coordinator) recordWritten(ctx context.Context, workItem string, written integration.WrittenIssue, holds int, state bool) error {
	_, err := coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		if item.Issue.ID == 0 {
			item.Issue = written.Issue
			if len(item.Attempts) != 0 {
				requestProjection(item)
			}
		}
		if state && (written.Edited == nil || written.Earlier) {
			item.Mirror.Closed = written.Closed
		}
		if written.Edited != nil {
			item.Mirror.Texts = max(item.Mirror.Texts, 1)
			edited := *written.Edited
			edited.Author, edited.At = unknownPerson, edited.Updated
			coordinator.applyIssueTexts(item, edited)
		} else if holds != 0 && !written.Updated.Before(item.Mirror.Updated) {
			// An edit that Omnigrex heard of since the write is newer than it.
			item.Mirror.Texts, item.Mirror.Updated = holds, written.Updated
		}
		requestIssueWrite(item)
		return nil
	})
	if errors.Is(err, repository.ErrExists) {
		return fmt.Errorf("%w: the created %s belongs to another Work Item by now", integration.ErrPermanent, coordinator.config.Provider.NameSubject(written.Issue))
	}
	return err
}

// errUnchanged ends a change that has nothing to store.
var errUnchanged = errors.New("nothing changed")

// change applies apply to the Work Item id and stores it, whatever else
// changes it at the same time. An apply that returns errUnchanged stores
// nothing and is no error; any other error of its is returned as it is.
func (coordinator *Coordinator) change(ctx context.Context, id string, apply func(*repository.WorkItem) error) (repository.WorkItem, error) {
	for range staleRetries {
		stored, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if err != nil {
			return repository.WorkItem{}, fmt.Errorf("read Work Item %s: %w", id, err)
		}
		next := stored.Clone()
		if err := apply(&next); errors.Is(err, errUnchanged) {
			return stored, nil
		} else if err != nil {
			return repository.WorkItem{}, err
		}
		saved, err := coordinator.saveChange(ctx, next)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return repository.WorkItem{}, fmt.Errorf("store Work Item %s: %w", id, err)
		}
		coordinator.logChange(ctx, stored, saved)
		return saved, nil
	}
	return repository.WorkItem{}, fmt.Errorf("store Work Item %s: %w", id, repository.ErrStale)
}

// requestIssueWrite requests a write of the Linked Issue if it differs from
// the Work Item as far as Omnigrex knows.
func requestIssueWrite(item *repository.WorkItem) {
	if item.Mirrored() && (item.Mirror.Texts < len(item.Texts) || item.Mirror.Closed != item.Closed) {
		item.Mirror.Changes++
	}
}

// editedSince is the time from which on a title and description of the Linked
// Issue that Omnigrex does not know are newer than the latest revision (UI-Q5):
// when the Issue got the ones it holds, or, if later, the time of the revision
// that waits to be written there. GitHub counts in seconds, Omnigrex does not.
func editedSince(item repository.WorkItem) time.Time {
	since, latest := item.Mirror.Updated, item.Texts[len(item.Texts)-1]
	written := latest.Updated
	if written.IsZero() && item.Mirror.Texts < len(item.Texts) {
		written = latest.At.Truncate(time.Second)
	}
	if written.After(since) {
		return written
	}
	return since
}

// applyIssueTexts applies the title and description that the Linked Issue got
// at texts.Updated as a revision by their author, and reports whether it
// changed item. The last write wins (UI-Q5), so an older edit changes nothing.
// What the edit left as it was on the Issue is no part of it, so a title in
// Omnigrex that waits to be written survives an edit of the description, and
// the other way round. Before the first write of a linked Issue, which replaces
// both, edits concern the text of the Issue and not the Work Item.
func (coordinator *Coordinator) applyIssueTexts(item *repository.WorkItem, texts repository.TextRevision) bool {
	mirror := &item.Mirror
	if mirror.Texts == 0 || !texts.Updated.IsZero() && texts.Updated.Before(editedSince(*item)) {
		return false
	}
	held, latest, next := item.Texts[mirror.Texts-1], item.Texts[len(item.Texts)-1], texts
	unedited := func(now, before string) bool {
		now = strings.TrimSpace(now)
		return now == strings.TrimSpace(before) || now == strings.TrimSpace(coordinator.redact(before))
	}
	if unedited(texts.Title, held.Title) {
		next.Title = latest.Title
	}
	if unedited(texts.Description, held.Description) {
		next.Description = latest.Description
	}
	if mirror.Texts < len(item.Texts) && next.Title == latest.Title && next.Description == latest.Description {
		// It undid another edit, whose webhook is older than its own, or it
		// says what waits to be written.
		if texts.Updated.After(mirror.Updated) {
			mirror.Updated = texts.Updated
		}
		if texts.Title == latest.Title && texts.Description == latest.Description {
			mirror.Texts = len(item.Texts)
		}
		return true
	}
	if restates(latest, next) {
		return false
	}
	item.Texts = append(item.Texts, next)
	// An edit in the same second as a write of Omnigrex's came before or after
	// it, so the next write looks at which of the two the Issue holds.
	unclear := texts.Updated.Equal(mirror.Updated) && !held.Updated.Equal(mirror.Updated)
	if next.Title == texts.Title && next.Description == texts.Description && !unclear {
		mirror.Texts, mirror.Updated = len(item.Texts), texts.Updated
	}
	requestIssueWrite(item)
	return true
}
