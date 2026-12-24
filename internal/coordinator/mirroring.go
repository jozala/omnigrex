package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Mirror handles the next thing that is due in the mirroring of a Work Item to
// the Code Host, and reports whether there was any (UI-Q41): it posts one entry
// of the conversation on the Linked Issue or one Review on the Change Proposal,
// each in their order, or creates the Issue, writes its title, description, and
// state, and nests it. It runs beside the Workflow, whose effects never wait for
// it. A try that fails is retried like an effect, and given up after its retries,
// or at once when no retry can cure it, so nothing after it waits for good; the
// failure then shows on the Work Item (MirroringFailures) and is logged. It is no
// error of the worker; only a repository failure is.
//
// While GitHub collaboration is off, it posts only the Reviews and
// retires everything else that waits, so that nothing of that time is caught up
// later (UI-Q42).
func (coordinator *Coordinator) Mirror(ctx context.Context) (bool, error) {
	mirroring := coordinator.config.Repositories.Mirroring
	if coordinator.config.CollaborationOff {
		if err := mirroring.Retire(ctx); err != nil {
			return false, err
		}
	}
	due, err := mirroring.Due(ctx, coordinator.config.Now(), 1)
	if err != nil || len(due) == 0 {
		return false, err
	}
	claimed := due[0]
	if coordinator.config.CollaborationOff && claimed.Lane != repository.MirrorReviews {
		// It waits since the lanes were retired, and the next call retires it.
		return true, nil
	}
	claimed.Tries++
	claimed.ClaimedUntil = coordinator.config.Now().Add(effectLease)
	if err := mirroring.Save(ctx, due[0], claimed); errors.Is(err, repository.ErrStale) {
		return true, nil
	} else if err != nil {
		return true, err
	}
	// handled is what the try was about, also when the Code Host failed it.
	var handled int64
	written := false
	failure := coordinator.tryClaimed(ctx, "the mirroring", claimed.ClaimedUntil, func(ctx context.Context) (err error) {
		if claimed.Lane == repository.MirrorIssue {
			handled, err = coordinator.mirrorIssue(ctx, claimed.WorkItem)
			written = err == nil
		} else {
			handled, written, err = coordinator.mirrorEntry(ctx, claimed)
		}
		return err
	})
	if unstored := (repositoryFailure{}); failure != nil && handled == 0 || errors.As(failure, &unstored) {
		// That is no try of the Code Host. The lane is due again when the claim
		// ends.
		released := claimed
		released.Tries--
		if err := mirroring.Save(ctx, claimed, released); err != nil && !errors.Is(err, repository.ErrStale) {
			failure = errors.Join(failure, err)
		}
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
		coordinator.config.Logger.ErrorContext(ctx, "the mirroring of a Work Item gave something up; the Workflow goes on",
			"work_item", claimed.WorkItem, "lane", string(claimed.Lane), "number", handled, "tries", claimed.Tries, "error", next.Failure)
	}
	return true, nil
}

// repositoryFailure is a failure to read or to store what is mirrored.
type repositoryFailure struct{ error }

func (failure repositoryFailure) Unwrap() error { return failure.error }

// MirroringFailures are the lanes of the Work Item whose last failure still
// shows: mirroring did not work since (UI-Q41).
func (coordinator *Coordinator) MirroringFailures(ctx context.Context, workItem string) ([]repository.MirrorJob, error) {
	lanes, err := coordinator.config.Repositories.Mirroring.Lanes(ctx, workItem)
	return slices.DeleteFunc(lanes, func(lane repository.MirrorJob) bool { return lane.Failure == "" }), err
}

// laneOf is the lane that posts entry, or "" for one that is not mirrored,
// which its kind and origin alone decide (UI-Q33): what people do in Omnigrex,
// what agents say, question rounds, and Human Handoff notices go on the Linked
// Issue; what came from the Code Host, or is on a Change Proposal already, is
// not mirrored, and neither are Omnigrex's own reports, which are on the Issue
// already. The Review of a person in Omnigrex goes on the Change Proposal that
// it judged, when it judged one (UI-Q26); the Reviewer's is there already.
func laneOf(entry repository.Entry) repository.MirrorLane {
	if entry.ReviewsInOmnigrex() {
		return repository.MirrorReviews
	}
	if entry.CommentID != 0 || entry.ChangeProposal != 0 {
		return ""
	}
	switch entry.Kind {
	case repository.EntryQuestions, repository.EntryHandoff:
		return repository.MirrorConversation
	case repository.EntryOutcome, repository.EntryStageOutput, repository.EntryRefusal:
		return ""
	}
	if entry.Author.Kind == repository.PersonOmnigrexUser || entry.Author.Kind == repository.PersonAgent {
		return repository.MirrorConversation
	}
	return ""
}

// mirrorEntry posts the first entry after the ones that lane handled that is
// lane's to post. It returns the position up to which the conversation is
// handled then, and whether it posted an entry.
func (coordinator *Coordinator) mirrorEntry(ctx context.Context, lane repository.MirrorJob) (int64, bool, error) {
	item, conversation, err := coordinator.conversation(ctx, lane.WorkItem)
	if err != nil {
		return 0, false, repositoryFailure{err}
	}
	handled := lane.Handled
	for _, entry := range conversation[min(int(lane.Handled), len(conversation)):] {
		handled = entry.Position
		if laneOf(entry.Entry) != lane.Lane {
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
		Key: entryKey(entry.Entry), WorkItem: coordinator.referenceOf(item), Kind: entry.Kind, Author: entry.Author,
		RoleDisplayName: coordinator.roleOf(item, entry.Activation), Text: coordinator.redact(entry.text), ChangeProposal: entry.ChangeProposal,
	}
	var err error
	switch entry.Kind {
	case repository.EntryReview:
		posted.Review = coordinator.redactedReview(*entry.Review)
	case repository.EntryQuestions, repository.EntryAnswer:
		posted.Round, posted.Answers, err = coordinator.redactedRound(ctx, item.ID, entry.Entry)
	case repository.EntryHandoff:
		handoff := item.Attempts[entry.Attempt-1].Handoff
		posted.Handoff, err = coordinator.actionContext(ctx, item, repository.Effect{
			ID: handoff.Activation + ":" + listOnHandoff + ":0", Attempt: entry.Attempt, Activation: handoff.Activation,
		})
	}
	return posted, err
}

// entryKey is the key under which entry is posted once. It is made of what
// identifies the entry itself, its kind and operation, and not of its position,
// which a database that was restored from a backup gives to another entry.
func entryKey(entry repository.Entry) string {
	identity := sha256.Sum256(fmt.Appendf(nil, "%s\n%s", entry.Kind, entry.Operation))
	return "entry-" + hex.EncodeToString(identity[:16])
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

// redactedRound is the question round that entry asks or, with its answers,
// answers by single questions, without the deployment's secrets. It is empty
// for an answer with one text.
func (coordinator *Coordinator) redactedRound(ctx context.Context, workItem string, entry repository.Entry) (collaboration.Round, []collaboration.QuestionAnswer, error) {
	state, err := coordinator.config.Repositories.Collaboration.Get(ctx, workItem)
	if err != nil {
		return collaboration.Round{}, nil, repositoryFailure{fmt.Errorf("read the collaboration of Work Item %s: %w", workItem, err)}
	}
	id := entry.Round
	var answers []collaboration.QuestionAnswer
	if entry.Kind == repository.EntryAnswer {
		index := slices.IndexFunc(state.Inputs, func(input collaboration.Input) bool { return input.ID == entry.Input })
		if index < 0 || len(state.Inputs[index].Answers) == 0 {
			return collaboration.Round{}, nil, nil
		}
		id, answers = state.Inputs[index].RoundID, state.Inputs[index].Answers
	}
	index := slices.IndexFunc(state.Rounds, func(round collaboration.Round) bool { return round.ID == id })
	if index < 0 {
		return collaboration.Round{}, nil, fmt.Errorf("the collaboration of Work Item %s holds no question round %s", workItem, id)
	}
	round := state.Rounds[index]
	round.Introduction = coordinator.redact(round.Introduction)
	for index := range round.Questions {
		question := &round.Questions[index]
		question.Body = coordinator.redact(question.Body)
		for option := range question.Options {
			question.Options[option].Label = coordinator.redact(question.Options[option].Label)
		}
	}
	for index := range answers {
		answers[index].Text = coordinator.redact(answers[index].Text)
	}
	return round, answers, nil
}

// mirrorIssue brings the Linked Issue to the Work Item's title, description,
// and state as they are now, or creates it, and returns the number of the last
// change that this handles. An Issue that has to become a sub-issue is nested
// after that, so that a Code Host that refuses it holds back nothing else.
func (coordinator *Coordinator) mirrorIssue(ctx context.Context, workItem string) (int64, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return 0, repositoryFailure{fmt.Errorf("read Work Item %s: %w", workItem, err)}
	}
	handled, provider := item.Mirror.Changes, coordinator.config.Provider
	titles, descriptions := coordinator.mirroredTexts(item, titleText), coordinator.mirroredTexts(item, descriptionText)
	if item.Issue.ID == 0 {
		creation := integration.IssueCreation{WorkItem: coordinator.referenceOf(item), Titles: titles, Descriptions: descriptions, Asked: item.Mirror.Asked, Parent: item.Mirror.Parent, Labels: item.IssueLabels}
		if creation.Started, creation.DependsOn, err = coordinator.startedFrom(ctx, item); err != nil {
			return 0, repositoryFailure{err}
		}
		created, err := provider.CreateIssue(ctx, creation)
		if err != nil {
			return handled, err
		}
		return handled, coordinator.recordWritten(ctx, item, created, true)
	}
	write := integration.IssueWrite{WorkItem: coordinator.referenceOf(item), Titles: titles, Descriptions: descriptions, Takeover: item.Mirror.Description.Revision == 0}
	if item.Mirror.StateWaits {
		write.Closed = &item.Closed
	}
	written, err := provider.WriteIssue(ctx, write)
	if err != nil {
		return handled, err
	}
	if err := coordinator.recordWritten(ctx, item, written, write.Closed != nil); err != nil || !item.Mirror.NestWaits {
		return handled, err
	}
	if err := provider.NestIssue(ctx, coordinator.referenceOf(item), item.Mirror.Parent); err != nil {
		return handled, err
	}
	if _, err := coordinator.change(ctx, item.ID, func(item *repository.WorkItem) error {
		item.Mirror.NestWaits = false
		return nil
	}); err != nil {
		return handled, repositoryFailure{err}
	}
	return handled, nil
}

// startedFrom reports whether a Dispatcher started item, and the Work Items
// that it depends on then (M7-Q40).
func (coordinator *Coordinator) startedFrom(ctx context.Context, item repository.WorkItem) (bool, []integration.WorkItemReference, error) {
	repositories := coordinator.config.Repositories
	link, err := repositories.StartedWorkItems.Source(ctx, item.ID)
	if errors.Is(err, repository.ErrNotFound) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	var dependsOn []integration.WorkItemReference
	for _, key := range link.DependsOn {
		dependency, err := repositories.StartedWorkItems.Get(ctx, link.Source, key)
		if err != nil {
			return false, nil, err
		}
		stored, err := repositories.WorkItems.Get(ctx, dependency.WorkItem)
		if err != nil {
			return false, nil, err
		}
		dependsOn = append(dependsOn, coordinator.referenceOf(stored))
	}
	return true, dependsOn, nil
}

// unknownPerson is who edited a subject when only the edit is known.
var unknownPerson = repository.Person{Kind: repository.PersonGitHubUser, Name: "unknown"}

// issueTextOf is text as the Work Item has it and as an Issue gets it.
func (coordinator *Coordinator) issueTextOf(text string) integration.IssueText {
	return integration.IssueText{Text: text, Public: coordinator.redact(text)}
}

// mirroredTexts are the titles or the descriptions that the Linked Issue may
// hold, from the one that it is known to hold to the current one. The author of
// a text is that of the revision that wrote it, and not of a later one that
// kept it.
func (coordinator *Coordinator) mirroredTexts(item repository.WorkItem, field issueText) []integration.IssueText {
	var texts []integration.IssueText
	for number := max(field.held(&item).Revision, 1); number <= len(item.Texts); number++ {
		texts = append(texts, coordinator.mirroredText(item, field, number))
	}
	return texts
}

// mirroredText is the title or the description of the revision number.
func (coordinator *Coordinator) mirroredText(item repository.WorkItem, field issueText, number int) integration.IssueText {
	wrote := item.Texts[field.wrote(item.Texts[:number])-1]
	text := coordinator.issueTextOf(*field.of(&wrote))
	text.Agent = wrote.Author.Kind == repository.PersonAgent || wrote.Author.Kind == repository.PersonOmnigrex
	return text
}

// errNothingWritten is a write after which the Issue still lacks what it
// lacked before, and shows nothing that Omnigrex did not know.
var errNothingWritten = errors.New("the Code Host accepted the write of the Issue, but the Issue does not show it")

// recordWritten records what the Issue shows after the write or creation of
// the Work Item as mirrored read it, and, if that was about it, whether it is
// closed, and links the Issue to a Work Item that has none. What somebody else
// gave the Issue is applied (applyIssueTexts). When Omnigrex heard of the Issue
// since it read the Work Item, the response may be older than that, so it does
// not decide whether the state still waits, and the next write looks again.
// What the Issue still lacks is requested again, unless this write brought
// nothing forward (errNothingWritten).
func (coordinator *Coordinator) recordWritten(ctx context.Context, mirrored repository.WorkItem, written integration.WrittenIssue, state bool) error {
	_, err := coordinator.change(ctx, mirrored.ID, func(item *repository.WorkItem) error {
		if item.Issue.ID == 0 {
			item.Issue = written.Issue
			if len(item.Attempts) != 0 {
				requestProjection(item)
			}
			if item.Mirror.NestWaits {
				item.Mirror.Changes++
			}
		}
		heard := mirrored.Issue.ID != 0 && item.Mirror.Changes != mirrored.Mirror.Changes
		if state && !heard {
			item.Mirror.StateWaits, item.Mirror.LeftApart = item.Closed != written.Closed, false
		}
		forward := heard || item.Mirror.StateWaits != mirrored.Mirror.StateWaits || len(item.Texts) != len(mirrored.Texts)
		for _, field := range issueTexts {
			shown, held, before := field.shown(&written), field.held(item), *field.held(&mirrored)
			switch {
			case *held != before:
				item.Mirror.Changes++
				forward = true
			case shown.Known == 0:
				held.Revision = max(held.Revision, 1)
				told := integration.IssueTexts{Author: unknownPerson, Updated: shown.Updated}
				*field.told(&told) = &shown.Text
				coordinator.applyIssueTexts(item, told, true)
			default:
				*held = repository.MirroredText{Revision: max(before.Revision, 1) - 1 + shown.Known, At: shown.Updated}
			}
			forward = forward || field.waits(mirrored) && held.Revision != before.Revision
		}
		if coordinator.requestIssueWrite(item) && !forward {
			return errNothingWritten
		}
		return nil
	})
	if errors.Is(err, repository.ErrExists) {
		return fmt.Errorf("%w: the created %s belongs to another Work Item by now", integration.ErrPermanent, coordinator.config.Provider.NameSubject(written.Issue))
	}
	if err != nil && !errors.Is(err, errNothingWritten) {
		return repositoryFailure{err}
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
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, next)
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
// the Work Item as far as Omnigrex knows, and reports whether it does. While
// GitHub collaboration is off, it requests none.
func (coordinator *Coordinator) requestIssueWrite(item *repository.WorkItem) bool {
	if coordinator.config.CollaborationOff || !item.Mirrored() || !titleText.waits(*item) && !descriptionText.waits(*item) && !item.Mirror.StateWaits {
		return false
	}
	item.Mirror.Changes++
	return true
}

// issueText is the title or the description, which are mirrored apart from each
// other (UI-Q5): where a revision has it, what the Linked Issue holds of it,
// where the provider tells it, and how the provider recognizes it.
type issueText struct {
	of    func(*repository.TextRevision) *string
	held  func(*repository.WorkItem) *repository.MirroredText
	shown func(*integration.WrittenIssue) *integration.ShownText
	told  func(*integration.IssueTexts) **string
	is    func(integration.Provider, integration.IssueText, string) bool
}

var (
	titleText = issueText{
		of:    func(revision *repository.TextRevision) *string { return &revision.Title },
		held:  func(item *repository.WorkItem) *repository.MirroredText { return &item.Mirror.Title },
		shown: func(written *integration.WrittenIssue) *integration.ShownText { return &written.Title },
		told:  func(texts *integration.IssueTexts) **string { return &texts.Title },
		is:    integration.Provider.IsTitle,
	}
	descriptionText = issueText{
		of:    func(revision *repository.TextRevision) *string { return &revision.Description },
		held:  func(item *repository.WorkItem) *repository.MirroredText { return &item.Mirror.Description },
		shown: func(written *integration.WrittenIssue) *integration.ShownText { return &written.Description },
		told:  func(texts *integration.IssueTexts) **string { return &texts.Description },
		is:    integration.Provider.IsDescription,
	}
	issueTexts = []issueText{titleText, descriptionText}
)

// wrote is the number of the revision that wrote the current text: the first
// one since which it is the same.
func (field issueText) wrote(texts []repository.TextRevision) int {
	number := len(texts)
	for number > 1 && *field.of(&texts[number-2]) == *field.of(&texts[number-1]) {
		number--
	}
	return number
}

// waits reports whether the current text waits to be written to the Linked
// Issue, as far as Omnigrex knows.
func (field issueText) waits(item repository.WorkItem) bool {
	return field.held(&item).Revision < field.wrote(item.Texts)
}

// applyIssueTexts takes over the title and the description that the Linked
// Issue has at texts.Updated, and reports whether it changed item. texts are
// what somebody changed there or, for read, what the Issue shows now. Each of
// the two is on its own (UI-Q5):
//
//   - It was edited there when it differs, as the provider tells, from the one
//     that the Issue is known to hold and from what Omnigrex may have written
//     there since, and it waits in Omnigrex when the Issue lacks the current one.
//   - Edited there alone, it becomes the current one, and waiting alone, it
//     stays, whatever the times say. When both are true, the last write wins, by
//     the times that are known.
//   - One from before the time at which the Issue is known to hold something
//     else was replaced there, so it lost too.
//   - One that lost stays as a revision before the current one, whoever wrote
//     that, unless a revision has it already.
//   - One that says the same as the current one is no revision, except the one
//     that names who wrote it, when that is unknown so far. It only tells what
//     the Issue holds, and since when.
//
// An event of the second in which the Issue is known to hold something else may
// be from before or after it. It counts as the later one, so when it is not,
// the next write puts the older text on the Issue (decision 0107). Before the
// first write of a linked Issue, which replaces both, edits concern the texts of
// the Issue and not the Work Item.
func (coordinator *Coordinator) applyIssueTexts(item *repository.WorkItem, texts integration.IssueTexts, read bool) bool {
	if texts.Updated.IsZero() {
		texts.Updated = coordinator.config.Now()
	}
	before := item.Clone()
	edit := repository.TextRevision{Author: texts.Author, At: texts.Updated, Updated: texts.Updated}
	latest := func() repository.TextRevision { return item.Texts[len(item.Texts)-1] }
	var won, holds []issueText
	for _, field := range issueTexts {
		told, held := *field.told(&texts), field.held(item)
		if told == nil || held.Revision == 0 {
			continue
		}
		says := func(revision int) bool {
			return field.is(coordinator.config.Provider, coordinator.mirroredText(*item, field, revision), *told)
		}
		wrote, late := field.wrote(item.Texts), texts.Updated.Before(held.At)
		// own is the revision before the current one that says it and that the
		// Issue may still show: the one that it is known to hold, or a later one
		// that was written in Omnigrex, when the response to its write was lost.
		own := held.Revision
		for own < wrote && (!says(own) || own != held.Revision && !item.Texts[field.wrote(item.Texts[:own])-1].Updated.IsZero()) {
			own++
		}
		current, waits := item.Texts[wrote-1], held.Revision < wrote
		clear := texts.Updated.After(held.At) || read && !late
		switch {
		case says(wrote):
			if clear {
				*held = repository.MirroredText{Revision: wrote, At: texts.Updated}
			}
			if texts.Author != unknownPerson && !slices.ContainsFunc(item.Texts[wrote-1:], func(revision repository.TextRevision) bool { return revision.Author != unknownPerson }) {
				won = append(won, field)
			}
		case own < wrote:
			if clear {
				*held = repository.MirroredText{Revision: own, At: texts.Updated}
			}
		case !late && (!waits || !texts.Updated.Before(writtenAt(current))):
			won = append(won, field)
			if clear {
				holds = append(holds, field)
			}
		case clear || !saidBefore(says, wrote):
			item.Texts = append(item.Texts, field.with(latest(), edit, *told), field.with(latest(), current, *field.of(&current)))
			if clear {
				*held = repository.MirroredText{Revision: len(item.Texts) - 1, At: texts.Updated}
			}
		}
	}
	if len(won) != 0 {
		next := latest()
		for _, field := range won {
			next = field.with(next, edit, **field.told(&texts))
		}
		item.Texts = append(item.Texts, next)
	}
	for _, field := range holds {
		*field.held(item) = repository.MirroredText{Revision: len(item.Texts), At: texts.Updated}
	}
	return len(item.Texts) != len(before.Texts) || item.Mirror != before.Mirror
}

// saidBefore reports whether says one of the revisions before the revision wrote.
func saidBefore(says func(revision int) bool, wrote int) bool {
	for revision := 1; revision < wrote; revision++ {
		if says(revision) {
			return true
		}
	}
	return false
}

// with is revision with text as its title or description, which by wrote.
func (field issueText) with(revision, by repository.TextRevision, text string) repository.TextRevision {
	revision.Author, revision.At, revision.Updated, revision.Operation = by.Author, by.At, by.Updated, by.Operation
	*field.of(&revision) = text
	return revision
}

// writtenAt is when revision was written, in the seconds that the Code Host
// counts in.
func writtenAt(revision repository.TextRevision) time.Time {
	if revision.Updated.IsZero() {
		return revision.At.Truncate(time.Second)
	}
	return revision.Updated
}
