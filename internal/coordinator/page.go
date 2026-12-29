package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ErrNoWorkItem and ErrNoPlanRevision report a reference that names no Work
// Item, or no plan revision of it.
var (
	ErrNoWorkItem     = errors.New("no such Work Item")
	ErrNoPlanRevision = errors.New("no such plan revision")
)

// WorkItemPage is what a person sees of one Work Item (UI-Q7).
type WorkItemPage struct {
	WorkItem    OverviewItem
	Description string
	// Timeline is the conversation and the state changes in one list by time.
	Timeline []TimelineEntry
	// PlanRevisions are the plan revisions, from P1 on.
	PlanRevisions []PlanRevision
	// StageUsage is what the Turns of each Stage used that reported any.
	StageUsage []StageUsage
	// Mirror is the Linked Issue that the Work Item has or could have, or nil
	// while GitHub collaboration is off, and MirrorFailures are the parts of the
	// mirroring that do not work.
	Mirror         *PageMirror
	MirrorFailures []MirrorFailure
	// SteeringRefusal is why no agent of the Work Item takes an instruction now,
	// or "" while one does.
	SteeringRefusal string
	// AfterMerge is what becomes of a completed Work Item once a person merges its
	// open Change Proposal, which is what it waits for, or "" for any other one.
	AfterMerge AfterMerge
}

// AfterMerge is what Omnigrex does with a Work Item after its Change Proposal was
// merged, as its Definition says.
type AfterMerge string

const (
	AfterMergeCloses    AfterMerge = "closes"
	AfterMergeStaysOpen AfterMerge = "stays_open"
)

// PlanRevision is a plan revision without its text, such as P1, with whether a
// Stage published it.
type PlanRevision struct {
	Reference string
	WrittenAt time.Time
	Published bool
}

// TimelineKind is the kind of an entry of the timeline.
type TimelineKind string

const (
	TimelineMessage       TimelineKind = "message"
	TimelineAnswer        TimelineKind = "answer"
	TimelineAmendment     TimelineKind = "amendment"
	TimelineSteering      TimelineKind = "steering"
	TimelineHumanAction   TimelineKind = "human_action"
	TimelineQuestionRound TimelineKind = "question_round"
	TimelineOutcome       TimelineKind = "outcome"
	TimelineStageOutput   TimelineKind = "stage_output"
	TimelineHumanHandoff  TimelineKind = "human_handoff"
	TimelineRefusal       TimelineKind = "refusal"
	TimelineReview        TimelineKind = "review"

	// The state changes. The entry of a Human Handoff is the end of its Attempt.
	TimelineAttemptStarted   TimelineKind = "attempt_started"
	TimelineAttemptCompleted TimelineKind = "attempt_completed"
	TimelineAttemptCancelled TimelineKind = "attempt_cancelled"
	TimelineStageStarted     TimelineKind = "stage_started"
	TimelineStageEnded       TimelineKind = "stage_ended"
	// TimelineStageDropped is a queued Stage that did not start, since the Change
	// Proposal had a new commit before its turn came (engine.startNext).
	TimelineStageDropped TimelineKind = "stage_dropped"
	// TimelineStageNotStarted is a queued Stage that did not start, since the Attempt
	// ended or went to Human Handoff before its turn came (neverStarted).
	TimelineStageNotStarted TimelineKind = "stage_not_started"
)

// timelineKinds are the kinds of the entries of the conversation.
var timelineKinds = map[repository.EntryKind]TimelineKind{
	repository.EntryMessage: TimelineMessage, repository.EntryAnswer: TimelineAnswer, repository.EntryAmendment: TimelineAmendment,
	repository.EntrySteering: TimelineSteering, repository.EntryHumanAction: TimelineHumanAction, repository.EntryQuestions: TimelineQuestionRound,
	repository.EntryOutcome: TimelineOutcome, repository.EntryStageOutput: TimelineStageOutput, repository.EntryHandoff: TimelineHumanHandoff,
	repository.EntryRefusal: TimelineRefusal, repository.EntryReview: TimelineReview,
}

// TimelineEntry is an entry of the conversation, which has an Author, or a state
// change, which has the zero one. None of its texts holds a credential of the
// deployment, whoever wrote it. What the entry does not have is zero.
type TimelineEntry struct {
	Kind   TimelineKind
	At     time.Time
	Author repository.Person
	// Text is what the entry says now. A plan revision has none, but its
	// reference, such as P1, in PlanRevision.
	Text string
	// URL links to the entry on the Code Host, where it was Edited or Deleted.
	URL             string
	Edited, Deleted bool
	// Attempt is the Attempt that started or ended, and Stage the Stage that
	// did, or that declared Outcome.
	Attempt        int
	Stage, Outcome string
	// OutcomeKind is resolved only for an outcome, from its owning Attempt's
	// immutable Definition snapshot. Unresolvable historical metadata leaves it empty.
	OutcomeKind  string
	PlanRevision string
	// Cause is why the Attempt ended in Human Handoff, for a person to read.
	Cause string
	// Reference is that of a question round or a human input, and Target that of
	// the round or the input which it answers or amends.
	Reference, Target string
	Questions         []collaboration.Question
	// Open tells that the question round waits for its answer.
	Open bool
	// Answers are answers to single questions, in place of a Text.
	Answers []collaboration.QuestionAnswer
	Review  *repository.Review
	// AmendmentRefusal is why the human input Reference takes no amendment now, or
	// "" while it does. Only the page of the Work Item has it.
	AmendmentRefusal string
}

// definitionReader allows all parts of one page to share successful and failed
// restores without extending the lifetime of a repository observation.
type definitionReader func(context.Context, string) (definition.Definition, error)

func (coordinator *Coordinator) pageDefinitions() definitionReader {
	type result struct {
		definition definition.Definition
		err        error
	}
	cache := map[string]result{}
	return func(ctx context.Context, hash string) (definition.Definition, error) {
		if err := ctx.Err(); err != nil {
			return definition.Definition{}, err
		}
		if cached, found := cache[hash]; found {
			return cached.definition, cached.err
		}
		restored, err := coordinator.restore(ctx, hash)
		cache[hash] = result{restored, err}
		return restored, err
	}
}

// Page returns the page of the Work Item that reference names, or ErrNoWorkItem.
func (coordinator *Coordinator) Page(ctx context.Context, reference string) (WorkItemPage, error) {
	id, err := coordinator.WorkItemID(ctx, reference)
	if err != nil {
		return WorkItemPage{}, err
	}
	item, conversation, err := coordinator.conversation(ctx, id)
	if err != nil {
		return WorkItemPage{}, fmt.Errorf("read the page of %s: %w", reference, err)
	}
	restore := coordinator.pageDefinitions()
	listed := repository.Listed(item)
	used, err := coordinator.usedBy(ctx, []repository.ListedWorkItem{listed})
	if err != nil {
		return WorkItemPage{}, err
	}
	waits, err := coordinator.stageWaitsWith(ctx, []repository.ListedWorkItem{listed}, restore)
	if err != nil {
		return WorkItemPage{}, fmt.Errorf("read the page of %s: %w", reference, err)
	}
	mirror, failures, err := coordinator.mirroringOf(ctx, item)
	if err != nil {
		return WorkItemPage{}, fmt.Errorf("read the mirroring of %s: %w", reference, err)
	}
	outcomeStages, err := coordinator.outcomeStages(ctx, item, conversation, restore)
	if err != nil {
		return WorkItemPage{}, fmt.Errorf("read outcome kinds for %s: %w", reference, err)
	}
	timeline := coordinator.timeline(item, conversation, outcomeStages)
	steering, err := coordinator.tellRefusals(ctx, item, timeline, restore)
	if err != nil {
		// What was said and done is worth reading without them, and a write is
		// still judged by itself.
		coordinator.config.Logger.WarnContext(ctx, "the page of a Work Item does not tell what human input is refused", "work_item", item.ID, "error", err)
	}
	overview := coordinator.overviewItem(repository.StandingOf(item), listed, used[item.Number])
	overview.StageWaits = waits[item.Number]
	afterMerge := AfterMerge("")
	if overview.State == StateCompleted && coordinator.changeProposalOpen(listed) {
		switch restored, err := restore(ctx, item.Attempts[len(item.Attempts)-1].Definition); {
		case err != nil:
			coordinator.config.Logger.WarnContext(ctx, "the page of a Work Item does not tell what the merge does", "work_item", item.ID, "error", err)
		case restored.ClosesOnMerge():
			afterMerge = AfterMergeCloses
		default:
			afterMerge = AfterMergeStaysOpen
		}
	}
	return WorkItemPage{
		Mirror: mirror, MirrorFailures: failures, AfterMerge: afterMerge,
		WorkItem:        overview,
		Description:     coordinator.redact(item.Texts[len(item.Texts)-1].Description),
		Timeline:        timeline,
		PlanRevisions:   writtenPlans(item, conversation),
		StageUsage:      stageUsage(item, used[item.Number]),
		SteeringRefusal: steering,
	}, nil
}

// tellRefusals sets the AmendmentRefusal of each human input in timeline, that of
// item, and returns why item takes no steering, by the rules of GiveInput and
// without the Code Host.
func (coordinator *Coordinator) tellRefusals(ctx context.Context, item repository.WorkItem, timeline []TimelineEntry, restore definitionReader) (string, error) {
	var restored definition.Definition
	var state collaboration.State
	if attempt, active := item.ActiveAttempt(); active {
		var err error
		if restored, err = restore(ctx, attempt.Definition); err != nil {
			return "", err
		}
		if state, err = coordinator.config.Repositories.Collaboration.Get(ctx, item.ID); err != nil {
			return "", fmt.Errorf("read the collaboration of Work Item %s: %w", item.ID, err)
		}
	}
	refusal := inputRefusals(item, restored, state, coordinator.config.Now())
	// Nobody sent anything yet that was not queued.
	tell := func(command, target string) string {
		return coordinator.redact(strings.TrimPrefix(refusal(command, target), "Not queued: "))
	}
	for index := range timeline {
		if entry := &timeline[index]; entry.Kind == TimelineAnswer || entry.Kind == TimelineAmendment || entry.Kind == TimelineSteering {
			entry.AmendmentRefusal = tell(ActionAmend, entry.Reference)
		}
	}
	return tell(ActionSteer, ""), nil
}

// writtenPlans are the plan revisions of item, from P1 on, with the times of
// their entries in its conversation.
func writtenPlans(item repository.WorkItem, conversation []said) []PlanRevision {
	var plans []PlanRevision
	published := publishedRevisions(item)
	for _, entry := range conversation {
		if revision := entry.declared.PlanRevision; revision != 0 && entry.Kind == repository.EntryStageOutput {
			plans = append(plans, PlanRevision{Reference: planName(revision), WrittenAt: entry.At, Published: published[revision]})
		}
	}
	return plans
}

// PlanText returns the whole text of the plan revision, such as P1, of the Work
// Item that reference names, without the credentials of the deployment, or
// ErrNoWorkItem or ErrNoPlanRevision.
func (coordinator *Coordinator) PlanText(ctx context.Context, reference, revision string) (string, error) {
	id, err := coordinator.WorkItemID(ctx, reference)
	if err != nil {
		return "", err
	}
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", reference, err)
	}
	for _, activation := range planRevisions(item) {
		if planName(activation.PlanRevision) == revision {
			return coordinator.planOf(reference, activation, nil).Text, nil
		}
	}
	return "", ErrNoPlanRevision
}

// WorkItemID is the ID of the Work Item that reference names, or ErrNoWorkItem.
func (coordinator *Coordinator) WorkItemID(ctx context.Context, reference string) (string, error) {
	number, valid := repository.WorkItemNumber(reference)
	if !valid {
		return "", ErrNoWorkItem
	}
	id, err := coordinator.config.Repositories.WorkItems.Numbered(ctx, number)
	if errors.Is(err, repository.ErrNotFound) {
		return "", ErrNoWorkItem
	}
	if err != nil {
		return "", fmt.Errorf("find %s: %w", reference, err)
	}
	return id, nil
}

// planName is the reference of a plan revision.
func planName(revision int) string { return fmt.Sprintf("P%d", revision) }

// neverStarted reports whether activation was queued in attempt when the Attempt ended
// or went to Human Handoff, so that it never started. It leaves out the Attempt that was
// cancelled, since the entry of the closing or the merge tells that all work ended, a
// request that a newer one of its Stage replaced, and an Attempt from the time when no
// starts were recorded.
func neverStarted(attempt repository.Attempt, activation repository.Activation) bool {
	return activation.State == repository.ActivationEnded && activation.Started.IsZero() && activation.Dropped == "" &&
		attempt.State != repository.AttemptCancelled && !attempt.Started.IsZero()
}

// outcomeStages resolves only the activations with declarations in the readable
// conversation, including declarations retained in waits. A failed historical
// snapshot affects only its own enrichment, and is read at most once here.
func (coordinator *Coordinator) outcomeStages(ctx context.Context, item repository.WorkItem, conversation []said, restore definitionReader) (map[string]definition.Stage, error) {
	declared := map[string]bool{}
	for _, spoken := range conversation {
		if spoken.Kind == repository.EntryOutcome {
			declared[spoken.Activation] = true
		}
	}
	stages := map[string]definition.Stage{}
	snapshots := map[string]definition.Definition{}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !declared[activation.ID] || attempt.Definition == "" {
				continue
			}
			restored, read := snapshots[attempt.Definition]
			if !read {
				var err error
				restored, err = restore(ctx, attempt.Definition)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return nil, err
				}
				if err != nil {
					// Stored snapshot content and restore error prose are not safe to log.
					coordinator.config.Logger.WarnContext(ctx, "the page of a Work Item cannot resolve historical outcome kinds", "work_item", item.ID, "attempt", attempt.Number)
				}
				snapshots[attempt.Definition] = restored
			}
			if stage, found := restored.Stage(activation.Stage); found {
				stages[activation.ID] = stage
			}
		}
	}
	return stages, ctx.Err()
}

// timeline merges the conversation of item with the starts and ends of its
// Attempts and Stages, by time.
//
// Omnigrex records the end of a Stage, the start of the next one, and the end of
// the Attempt at one moment, and what a Stage says may share it. So the entries
// are first put in the order in which one leads to the other, which those of the
// same time keep: what no Stage said, and then each Attempt with its Stages and
// what each of them said in between. A start or an end whose time was not
// recorded has no entry. A Stage that never started has one only when somebody may
// still wait for it.
func (coordinator *Coordinator) timeline(item repository.WorkItem, conversation []said, outcomeStages map[string]definition.Stage) []TimelineEntry {
	stages := map[string]string{}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			stages[activation.ID] = activation.Stage
		}
	}
	var timeline []TimelineEntry
	saidBy, handoffs := map[string][]TimelineEntry{}, map[int]TimelineEntry{}
	for _, spoken := range conversation {
		var handedOff repository.Attempt
		if spoken.Kind == repository.EntryHandoff {
			handedOff = item.Attempts[spoken.Attempt-1]
		}
		entry := coordinator.timelineEntry(spoken, stages[spoken.Activation], handedOff)
		if spoken.Kind == repository.EntryOutcome {
			if outcome, found := stageOutcome(outcomeStages[spoken.Activation], entry.Outcome); found {
				entry.OutcomeKind = outcome.Kind
			}
		}
		switch {
		case spoken.Kind == repository.EntryHandoff:
			handoffs[spoken.Attempt] = entry
		case stages[spoken.Activation] != "":
			saidBy[spoken.Activation] = append(saidBy[spoken.Activation], entry)
		default:
			timeline = append(timeline, entry)
		}
	}
	changed := func(entry TimelineEntry) {
		if !entry.At.IsZero() {
			timeline = append(timeline, entry)
		}
	}
	for _, attempt := range item.Attempts {
		changed(TimelineEntry{Kind: TimelineAttemptStarted, At: attempt.Started, Attempt: attempt.Number})
		for _, activation := range attempt.Activations {
			changed(TimelineEntry{Kind: TimelineStageStarted, At: activation.Started, Stage: activation.Stage})
			timeline = append(timeline, saidBy[activation.ID]...)
			if !activation.Started.IsZero() {
				changed(TimelineEntry{Kind: TimelineStageEnded, At: activation.Ended, Stage: activation.Stage})
			}
			switch {
			case activation.Dropped == repository.DropStaleRevision:
				changed(TimelineEntry{Kind: TimelineStageDropped, At: activation.Ended, Stage: activation.Stage})
			case neverStarted(attempt, activation):
				changed(TimelineEntry{Kind: TimelineStageNotStarted, At: activation.Ended, Stage: activation.Stage})
			}
		}
		ended := TimelineAttemptCompleted
		if attempt.State == repository.AttemptCancelled {
			ended = TimelineAttemptCancelled
		}
		changed(TimelineEntry{Kind: ended, At: attempt.Ended, Attempt: attempt.Number})
		changed(handoffs[attempt.Number])
	}
	for index := range timeline {
		// The state changes are recorded to the microsecond.
		timeline[index].At = timeline[index].At.Truncate(time.Microsecond)
	}
	slices.SortStableFunc(timeline, func(left, right TimelineEntry) int { return left.At.Compare(right.At) })
	return timeline
}

// timelineEntry is spoken, which stage said if any did, as the timeline shows
// it, with the Attempt whose Human Handoff it tells, if it does. All that people and agents wrote loses the deployment's secrets here.
func (coordinator *Coordinator) timelineEntry(spoken said, stage string, handedOff repository.Attempt) TimelineEntry {
	entry := TimelineEntry{
		Kind: timelineKinds[spoken.Kind], At: spoken.At, Author: spoken.Author, Text: spoken.text, URL: spoken.URL,
		Edited: spoken.Edited, Deleted: spoken.Deleted, Review: spoken.Review,
	}
	switch spoken.Kind {
	case repository.EntryHumanAction:
		if spoken.text == mergedAction {
			// Nothing else in the timeline tells why the Work Item is closed.
			entry.Text = "Merged the Change Proposal, which closes the Work Item."
		}
	case repository.EntryAnswer, repository.EntryAmendment, repository.EntrySteering:
		entry.Reference, entry.Target = spoken.input.Reference, spoken.target
		if len(spoken.input.Answers) != 0 {
			entry.Text, entry.Answers = "", spoken.input.Answers
		}
	case repository.EntryQuestions:
		entry.Text, entry.Reference, entry.Questions = spoken.round.Introduction, spoken.round.Reference, spoken.round.Questions
		entry.Open = spoken.open
	case repository.EntryOutcome, repository.EntryStageOutput:
		entry.Stage, entry.Outcome = stage, spoken.declared.Outcome
		if spoken.Kind == repository.EntryStageOutput && spoken.declared.PlanRevision != 0 {
			entry.Text, entry.PlanRevision = "", planName(spoken.declared.PlanRevision)
		}
	case repository.EntryHandoff:
		entry.Attempt, entry.Cause, entry.Text = spoken.Attempt, handedOff.Handoff.Cause.Explained(), coordinator.redactedHandoffDetail(handedOff)
	}
	entry.Text = coordinator.redact(entry.Text)
	entry.Questions, entry.Answers = coordinator.redactedQuestions(entry.Questions, entry.Answers)
	if entry.Review != nil {
		review := coordinator.redactedReview(*entry.Review)
		entry.Review = &review
	}
	return entry
}
