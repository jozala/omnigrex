package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The built-in Human Actions of every Work Item (UI-Q10), as AvailableAction
// names them. ActionAnswer, ActionAmend, and ActionSteer are the commands of
// GiveInput.
const (
	ActionStart   = "start"
	ActionResume  = "resume"
	ActionClose   = "close"
	ActionReopen  = "reopen"
	ActionComment = "comment"
	ActionAnswer  = "answer"
	ActionAmend   = "amend"
	ActionSteer   = "steer"
)

// MaxSubmissionKey bounds the key of a Submission, in bytes: a store indexes
// it, and the keys that the core makes are shorter.
const MaxSubmissionKey = 200

// Submission is what a person submits with a Human Action in Omnigrex
// (UI-Q12, Q18, decision 0108). The core records By as who acted and checks no
// role of theirs, which is the caller's decision. Key makes a repeated
// submission act once: for an action that moves the Workflow it is the
// AvailableAction.Key that the person saw, and a message has one of its own.
// Text is the input of a declared action, the note of a resume (UI-Q40), or
// the message, or "" for none. Answers are the answers to single questions of
// the round that an ActionAnswer answers, in place of Text; the questions that
// they leave out stay open.
type Submission struct {
	By      repository.Person
	Key     string
	Text    string
	Answers []collaboration.QuestionAnswer
}

// ActionResult is what became of a Human Action: whether it was accepted, or
// the Reason why not, for the person to read. By is who acted: for a repeated
// key the person whose submission was accepted first, and Repeated tells that this
// one did nothing. A refused action changes nothing, and its key may be submitted
// again. DeliveredLater tells of accepted human input that the agent which it
// addresses does not run now, so it reads the input when it next runs. WaitsFor is
// the Stage that ran or waited for input when an action or a Review was accepted,
// whose Stage is queued behind it, or "" when nothing was queued. DroppedOnNewCommit is
// whether that Stage does not start when the Change Proposal has a new commit by then.
type ActionResult struct {
	Accepted           bool
	Reason             string
	By                 repository.Person
	Repeated           Repeated
	DeliveredLater     bool
	WaitsFor           string
	DroppedOnNewCommit bool
}

// Repeated is whose submission with the same key acted before, or "" when none did.
// Two people may have one name, so only the core can tell them apart.
type Repeated string

const (
	RepeatedByYou          Repeated = "by_you"
	RepeatedBySomebodyElse Repeated = "by_somebody_else"
)

// unlessOwn is result for a submission that may have been stored without an answer:
// what its key did by the same person is then what it did itself.
func (result ActionResult) unlessOwn(stored bool) ActionResult {
	if stored && result.Repeated == RepeatedByYou {
		result.Repeated = ""
	}
	return result
}

// repeatOf is the result of a submission of by whose key acted before, for first.
func repeatOf(first, by repository.Person) ActionResult {
	result := ActionResult{Accepted: true, By: first, Repeated: RepeatedBySomebodyElse}
	if first.Kind == by.Kind && first.ExternalID == by.ExternalID {
		result.Repeated = RepeatedByYou
	}
	return result
}

// AvailableAction is one Human Action of a Work Item (UI-Q12): a Declared one,
// of an omnigrex_action trigger with its Description and Input, or a built-in
// one, of which ActionStart exists once for each Workflow. A Declared one without a
// Name, or an ActionStart without a Workflow, stands for all of them while nobody
// can tell which there are, and has the Reason. Reason is why it is
// not Admissible now, as acting would be refused, and Merged whether that is the merge of
// the Change Proposal, which many actions share. Stage is the one at which an
// Admissible ActionResume starts a new Attempt. Warning is what else a person should
// know before an Admissible one that stops work or starts another Stage, and Note before
// one that has to wait (beforehand). Key is the idempotency key
// that everyone who sees the Work Item as it is now has for an action that moves
// the Workflow, and "" for a message.
type AvailableAction struct {
	Name               string
	Declared           bool
	Description, Input string
	Workflow           string
	Admissible         bool
	Reason             string
	Merged             bool
	Stage              string
	Warning, Note      string
	Key                string
}

// RunAction runs the action name, which the Work Item's Workflow declares, as
// the person of submission asks (UI-Q11).
func (coordinator *Coordinator) RunAction(ctx context.Context, workItem, name string, submission Submission) (ActionResult, error) {
	return coordinator.move(ctx, workItem, "action:"+name, submission, humanEvent{kind: definition.TriggerAction, value: name})
}

// ResumeWork resumes the Work Item, as the resume trigger does (Q12). The
// submission's text is the note that the agent gets in its next Turn (UI-Q40).
func (coordinator *Coordinator) ResumeWork(ctx context.Context, workItem string, submission Submission) (ActionResult, error) {
	return coordinator.move(ctx, workItem, ActionResume, submission, humanEvent{kind: triggerResume})
}

// StartWorkflow starts workflow on the Work Item, as its binding label on the
// Linked Issue does (UI-Q28, Q29).
func (coordinator *Coordinator) StartWorkflow(ctx context.Context, workItem, workflow string, submission Submission) (ActionResult, error) {
	return coordinator.move(ctx, workItem, startOf(workflow), submission, humanEvent{kind: triggerBinding, value: workflow})
}

func startOf(workflow string) string { return ActionStart + ":" + workflow }

// checked is the submission of the action with texts that every store can
// hold, and the operation that its entry has. A submission without a key or a
// person that every store can hold is ErrInvalid, a failure of its caller, and
// so is a person with a line break or another control character, which would
// write a line of its own into a prompt, and one with Answers for another
// action than an answer.
func (submission Submission) checked(action string) (Submission, string, error) {
	person := submission.By
	storable := func(text string) bool {
		return text != "" && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
	}
	oneLine := func(text string) bool {
		return storable(text) && !strings.ContainsFunc(text, func(char rune) bool { return unicode.In(char, unicode.Cc, unicode.Zl, unicode.Zp) })
	}
	if !storable(submission.Key) || len(submission.Key) > MaxSubmissionKey || person.Kind != repository.PersonOmnigrexUser || !oneLine(person.Name) || !oneLine(person.ExternalID) {
		return Submission{}, "", fmt.Errorf("a Human Action needs an idempotency key of at most %d bytes and the Omnigrex user who acts, in valid text, the person without control characters: %w", MaxSubmissionKey, repository.ErrInvalid)
	}
	if len(submission.Answers) != 0 && action != ActionAnswer {
		return Submission{}, "", fmt.Errorf("%s takes no answers to questions: %w", action, repository.ErrInvalid)
	}
	submission.Text = storableText(submission.Text)
	submission.Answers = slices.Clone(submission.Answers)
	for index := range submission.Answers {
		submission.Answers[index].Text = storableText(submission.Answers[index].Text)
	}
	return submission, action + ":" + submission.Key, nil
}

// storableText is text as every store can hold it, or "" for a blank one.
func storableText(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// acted is the result of a submission of by when one was accepted whose entry of
// kind has operation: a repeated key returns it whatever the new submission says.
func (coordinator *Coordinator) acted(ctx context.Context, workItem string, kind repository.EntryKind, operation string, by repository.Person) (ActionResult, bool, error) {
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, workItem)
	if err != nil {
		return ActionResult{}, false, err
	}
	index := slices.IndexFunc(entries, func(entry repository.Entry) bool { return entry.Kind == kind && entry.Operation == operation })
	if index < 0 {
		return ActionResult{}, false, nil
	}
	return repeatOf(entries[index].Author, by), true, nil
}

// move applies event, an action that moves the Workflow, as admit decides it.
// The entry of the action is stored in the save of its change, so it tells for
// good that the key was used and by whom. The effects of an accepted action
// stay due when running them fails here, so the effect worker runs them. An action
// that needs the Code Host is refused in a repository that Omnigrex is not installed
// on any more.
func (coordinator *Coordinator) move(ctx context.Context, workItem, action string, submission Submission, event humanEvent) (ActionResult, error) {
	submission, operation, err := submission.checked(action)
	if err != nil {
		return ActionResult{}, err
	}
	event.delivery, event.actor, event.text = operation, submission.By, submission.Text
	// stored is whether an earlier round of the loop may have stored the action.
	stored := false
	for range staleRetries {
		// The Work Item is read before its conversation: an action with the
		// same key that is stored in between makes the save stale.
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return ActionResult{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		if first, repeated, err := coordinator.acted(ctx, workItem, repository.EntryHumanAction, operation, submission.By); err != nil || repeated {
			return first.unlessOwn(stored), err
		}
		if len(item.Attempts) == 0 && event.kind != triggerBinding {
			return ActionResult{Reason: notStarted}, nil
		}
		admitted, err := coordinator.admit(ctx, coordinator.readsForPerson(ctx, coordinator.referenceOf(item)), event, item, nil)
		if err != nil {
			return resultOf(ActionResult{}, err)
		}
		if !admitted.admits() {
			// Looked up again: an equal submission may have been accepted since,
			// and what it did be the reason of this refusal.
			if first, repeated, err := coordinator.acted(ctx, workItem, repository.EntryHumanAction, operation, submission.By); err != nil || repeated {
				return first.unlessOwn(stored), err
			}
			return ActionResult{Reason: admitted.reason}, nil
		}
		err = coordinator.commit(ctx, event, item, admitted)
		if errors.Is(err, repository.ErrStale) || errors.Is(err, repository.ErrOutcomeUnknown) {
			stored = stored || errors.Is(err, repository.ErrOutcomeUnknown)
			continue
		}
		if err != nil {
			return ActionResult{}, err
		}
		if err := coordinator.drain(ctx, workItem); err != nil {
			coordinator.config.Logger.WarnContext(ctx, "the effects of a Human Action did not all run; the effect worker runs them again", "work_item", workItem, "error", err)
		}
		result := ActionResult{Accepted: true, By: submission.By}
		result.WaitsFor, result.DroppedOnNewCommit = waiting(admitted.next, operation)
		return result, nil
	}
	return ActionResult{}, fmt.Errorf("apply the Human Action %s to Work Item %s: %w", action, workItem, repository.ErrStale)
}

// notStarted is why a Work Item that nobody started, which runs no Workflow,
// admits no action that moves one.
const notStarted = "nobody started the Work Item yet, so it has no work that this could move."

// Comment adds a message of the submission's person to the Work Item's
// conversation, whatever its state (UI-Q10).
func (coordinator *Coordinator) Comment(ctx context.Context, workItem string, submission Submission) (ActionResult, error) {
	submission, operation, err := submission.checked(ActionComment)
	if err != nil {
		return ActionResult{}, err
	}
	if first, repeated, err := coordinator.acted(ctx, workItem, repository.EntryMessage, operation, submission.By); err != nil || repeated {
		return first, err
	}
	if submission.Text == "" {
		return ActionResult{Reason: "a comment needs a text."}, nil
	}
	at := coordinator.submittedAt()
	entry, err := coordinator.config.Repositories.Conversation.Record(ctx, workItem, repository.Entry{
		Kind: repository.EntryMessage, Author: submission.By, At: at, Text: submission.Text, Operation: operation,
	})
	if err != nil {
		return ActionResult{}, fmt.Errorf("record a comment on Work Item %s: %w", workItem, err)
	}
	return submission.became(entry.Author, entry.At, at), nil
}

// submittedAt is the time of a submission now, as every store keeps it.
func (coordinator *Coordinator) submittedAt() time.Time {
	return coordinator.config.Now().UTC().Truncate(time.Microsecond)
}

// became is the result of the submission, made at the time at, for what is stored
// under its key, of the person by and the time stored. Another submission with the
// key may have been stored since this one looked for it, and then this one is its
// repetition.
func (submission Submission) became(by repository.Person, stored, at time.Time) ActionResult {
	if by.Kind == submission.By.Kind && by.ExternalID == submission.By.ExternalID && stored.Equal(at) {
		return ActionResult{Accepted: true, By: by}
	}
	return repeatOf(by, submission.By)
}

// GiveInput gives human input to an agent of the Work Item (UI-Q10, decision
// 0062): command is ActionAnswer to the question round target, such as R1,
// ActionAmend of the accepted input target, such as A1, or ActionSteer without
// a target. An answer has the submission's Text for the whole round or its
// Answers to single questions, and is refused with both, with neither, and
// when an answer does not fit the round. The accepted input is stored under
// the submission's key before its entry, so a repeated submission records an
// entry that a crash left out.
func (coordinator *Coordinator) GiveInput(ctx context.Context, workItem, command, target string, submission Submission) (ActionResult, error) {
	submission, operation, err := submission.checked(command)
	if err != nil {
		return ActionResult{}, err
	}
	kind := repository.InputEntryKind(command)
	if kind == "" {
		return ActionResult{}, fmt.Errorf("%s gives no human input: %w", command, repository.ErrInvalid)
	}
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return ActionResult{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	source := collaboration.Source{Channel: collaboration.ChannelOmnigrex, ID: operation}
	input, later, repeated, err := coordinator.acceptedInput(ctx, workItem, source)
	if err != nil {
		return ActionResult{}, err
	}
	at := coordinator.submittedAt()
	if !repeated {
		refusal, err := coordinator.admitInput(ctx, item, collaboration.HumanInput{
			WorkItemID: workItem, Command: collaboration.Command{Kind: command, Target: target, Body: submission.Text, Answers: submission.Answers},
			Actor: collaboration.Actor{ID: submission.By.ExternalID, Name: submission.By.Name}, Source: source, At: at, Repeatable: true,
		})
		if err != nil {
			return ActionResult{}, err
		}
		// Read again also after a refusal: an equal submission may have been
		// accepted since, and its Turn have ended the Attempt.
		var accepted bool
		if input, later, accepted, err = coordinator.acceptedInput(ctx, workItem, source); err != nil {
			return ActionResult{}, err
		}
		if !accepted && refusal == "" {
			return ActionResult{}, fmt.Errorf("read the accepted human input of Work Item %s", workItem)
		}
		if !accepted {
			return ActionResult{Reason: refusal}, nil
		}
	}
	by := repository.Person{Kind: repository.PersonOmnigrexUser, Name: input.Actor.Name, ExternalID: input.Actor.ID}
	if err := coordinator.Record(ctx, workItem, repository.Entry{Kind: kind, Author: by, At: input.AcceptedAt, Operation: operation, Input: input.ID}); err != nil {
		return ActionResult{}, err
	}
	result := submission.became(by, input.AcceptedAt, at)
	if repeated {
		result = repeatOf(by, submission.By)
	}
	result.DeliveredLater = later
	return result, nil
}

// admitInput admits input to item, and returns why it was refused, or "".
func (coordinator *Coordinator) admitInput(ctx context.Context, item repository.WorkItem, input collaboration.HumanInput) (string, error) {
	if _, active := item.ActiveAttempt(); !active {
		return inactiveInput(item), nil
	}
	// A person may steer the first Turn before its submission opens the
	// collaboration.
	if err := coordinator.openCollaboration(ctx, item); err != nil {
		return "", err
	}
	receipt, err := coordinator.config.Repositories.Collaboration.AdmitHumanInput(ctx, input)
	if err != nil {
		return "", fmt.Errorf("give human input to Work Item %s: %w", item.ID, err)
	}
	if receipt.ResponseID == "" {
		return inputRefusal(receipt), nil
	}
	return "", nil
}

// retiredInput is why a Work Item takes no human input that belongs to an ended
// Attempt (repository.Collaboration.AdmitHumanInput).
const retiredInput = "the work that this belongs to has ended, so no agent would read it."

// mergedInput is why no agent reads what people say once the Change Proposal was merged.
const mergedInput = "the Change Proposal of the Work Item was merged, so no agent would read this. Further work needs a new Work Item."

// inactiveInput is why item, which has no active Attempt, takes no human input.
func inactiveInput(item repository.WorkItem) string {
	if merged(item) {
		return mergedInput
	}
	return "no work is active on the Work Item, so no agent would read this. Write a comment instead, which the agent reads when work starts again."
}

// inputRefusal is why the input of receipt was refused.
func inputRefusal(receipt collaboration.Receipt) string {
	if receipt.Feedback == "" {
		return retiredInput
	}
	return receipt.Feedback
}

// acceptedInput is the human input that the Work Item accepted from source, if it
// did, and later whether its agent has yet to run to read it
// (ActionResult.DeliveredLater).
func (coordinator *Coordinator) acceptedInput(ctx context.Context, workItem string, source collaboration.Source) (input collaboration.Input, later, found bool, err error) {
	state, err := coordinator.config.Repositories.Collaboration.Get(ctx, workItem)
	if err != nil {
		return collaboration.Input{}, false, false, fmt.Errorf("read the collaboration of Work Item %s: %w", workItem, err)
	}
	index := slices.IndexFunc(state.Inputs, func(input collaboration.Input) bool { return input.Source == source })
	if index < 0 {
		return collaboration.Input{}, false, false, nil
	}
	input = state.Inputs[index]
	later = input.Undelivered() && slices.ContainsFunc(state.Receipts, func(receipt collaboration.Receipt) bool { return receipt.Source == source && receipt.Later })
	return input, later, true, nil
}

// openCollaboration opens the Work Item's collaboration on the channel that
// its provider names for its subject.
func (coordinator *Coordinator) openCollaboration(ctx context.Context, item repository.WorkItem) error {
	channel, err := coordinator.config.Provider.CollaborationChannel(ctx, coordinator.referenceOf(item))
	if err == nil {
		err = coordinator.config.Repositories.Collaboration.Open(ctx, item.ID, channel)
	}
	if err != nil {
		return fmt.Errorf("open the collaboration of Work Item %s: %w", item.ID, err)
	}
	return nil
}

// Available is what people can do with a Work Item as it is now. ReviewCommit is the
// commit that a Review given now judges, the head of the Change Proposal, or "" when
// there is none to judge; while the Code Host cannot be read, ReviewUnknown is why
// nobody can tell (UI-Q41).
// ReviewStarts tells what each verdict on ReviewCommit starts, if there is one, and
// ReviewUnread why no agent reads a Review any more, or "" while one may.
type Available struct {
	Actions                     []AvailableAction
	ReviewCommit, ReviewUnknown string
	ReviewUnread                string
	ReviewStarts                []ReviewStart
}

// AvailableActions returns what people can do with the Work Item. Everything shares
// its reads, so each thing is read once, and while the Code Host does not answer, only
// one of them waits for it.
func (coordinator *Coordinator) AvailableActions(ctx context.Context, workItem string) (Available, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return Available{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	reads := readingOnce(coordinator.readsForPerson(ctx, coordinator.referenceOf(item)))
	reference, proposal, unjudged := judged(ctx, reads, &item)
	governed := sync.OnceValues(func() (governing, error) { return coordinator.governing(ctx, reads, item) })
	actions, err := coordinator.availableActions(ctx, reads, item, governed)
	if err != nil {
		return Available{}, err
	}
	available := Available{Actions: actions}
	if unjudged != nil {
		unknown, failed := coordinator.missing(ctx, item, unjudged, "so nobody can tell which commit a Review judges")
		if !failed || ctx.Err() != nil {
			return Available{}, unjudged
		}
		available.ReviewUnknown = unknown
	}
	err = coordinator.reviewing(ctx, reads, item, governed, reference, proposal.Head, &available)
	return available, err
}

// availableActions returns the Human Actions of the Work Item as it is now, by
// the rules that admit them (admit, collaboration.State.Accept): the declared
// ones of the Definition that they are matched on, in Stage name order, and
// then the built-in ones, with the starts that the Work Item offers. An action
// that requires a text is admissible when only the text is missing. While the Code
// Host cannot be read, an action that needs it is not admissible and says so, and
// every other one is as always (UI-Q41). Nothing is left out in silence, also when
// the Definitions of the default branch are invalid: one action without a name
// tells why the others of its kind are missing.
func (coordinator *Coordinator) availableActions(ctx context.Context, reads integration.Reads, item repository.WorkItem, governed func() (governing, error)) ([]AvailableAction, error) {
	var actions []AvailableAction
	add := func(action AvailableAction, name string, event humanEvent, on *governing) error {
		action, err := coordinator.offered(ctx, reads, item, action, name, event, on)
		actions = append(actions, action)
		return err
	}
	// Read after the Work Item: a key made from later entries is one that nobody
	// used yet.
	changes, err := coordinator.stateChanges(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	starts, err := coordinator.starts(ctx, reads, item)
	unknown, failed := coordinator.missing(ctx, item, err, "so nobody can tell which Workflows could start")
	switch {
	case failed && ctx.Err() != nil:
		// The person gave the request up, so the Code Host did not fail.
		return nil, err
	case failed:
		actions = append(actions, AvailableAction{Name: ActionStart, Reason: unknown})
	case err != nil:
		return nil, err
	case starts.Unreadable != "":
		actions = append(actions, AvailableAction{Name: ActionStart, Reason: starts.Unreadable})
	default:
		actions = append(actions, starts.Starts...)
	}
	if len(item.Attempts) == 0 {
		actions = append(actions, AvailableAction{Name: ActionResume, Reason: notStarted, Key: actionKey(item, ActionResume)})
		actions = append(actions, stateActions(item, changes)...)
		actions = append(actions, AvailableAction{Name: ActionComment, Admissible: true})
		return append(actions, availableInputs(item, definition.Definition{}, collaboration.State{}, coordinator.config.Now())...), nil
	}
	on, err := governed()
	// Without it, a resume of a closed Work Item is still refused for being closed.
	resumed := &on
	if missing, failed := unread(err, "so the actions of the Workflow are missing here"); failed {
		actions = append(actions, AvailableAction{Declared: true, Reason: missing})
		resumed = nil
	} else if err != nil {
		return nil, err
	}
	for _, name := range on.definition.StageNames() {
		stage, _ := on.definition.Stage(name)
		for _, trigger := range stage.Triggers() {
			if trigger.Kind != definition.TriggerAction {
				continue
			}
			action := AvailableAction{Name: trigger.Value, Declared: true, Description: trigger.Description, Input: trigger.Input}
			if err := add(action, action.Name, humanEvent{kind: trigger.Kind, value: trigger.Value}, &on); err != nil {
				return nil, err
			}
		}
	}
	if err := add(AvailableAction{Name: ActionResume}, ActionResume, humanEvent{kind: triggerResume}, resumed); err != nil {
		return nil, err
	}
	state, err := coordinator.config.Repositories.Collaboration.Get(ctx, item.ID)
	if err != nil {
		return nil, fmt.Errorf("read the collaboration of Work Item %s: %w", item.ID, err)
	}
	actions = append(actions, stateActions(item, changes)...)
	actions = append(actions, AvailableAction{Name: ActionComment, Admissible: true})
	return append(actions, availableInputs(item, on.definition, state, coordinator.config.Now())...), nil
}

// offered is action, the one that event asks for, with its key by name and whether the
// rules on admit it on item now, or why not.
func (coordinator *Coordinator) offered(ctx context.Context, reads integration.Reads, item repository.WorkItem, action AvailableAction, name string, event humanEvent, on *governing) (AvailableAction, error) {
	action.Key = actionKey(item, name)
	event.delivery, event.asked = action.Key, true
	admitted, err := coordinator.admit(ctx, reads, event, item, on)
	reason, failed := unread(err, "which this action needs")
	switch {
	case failed:
		action.Reason = reason
	case err != nil:
		return action, err
	case admitted.admits():
		action.Admissible = true
		if event.kind == triggerResume {
			action.Stage = admitted.stage
		}
		action.Warning, action.Note = beforehand(admitted, event.delivery)
	default:
		action.Reason = admitted.reason
		action.Merged = action.Reason == refusalReason(integration.Refusal{Cause: integration.RefusedMerged}) ||
			admitted.refusal != nil && admitted.refusal.Cause == integration.RefusedMerged
	}
	return action, nil
}

// beforehand is what a person should know before the human trigger of occurrence, which
// admitted admits, when it does not just start its Stage. warning tells that the Stage
// used up its budget, and what happens in its place. note tells that what starts waits
// for another Stage, and how the request is lost meanwhile: the running Stage ends the
// Attempt or hands it off, also by what else happens to it, or the Change Proposal gets
// a new commit, when the request is for one. The timeline tells of each. After the merge a
// Stage that asked a question never ends, so nothing behind it starts.
func beforehand(admitted admission, occurrence string) (warning, note string) {
	if admitted.outcome == refused {
		warning = spentBudget(admitted, occurrence)
	}
	stage, dropped := waiting(admitted.next, occurrence)
	if stage == "" {
		return warning, ""
	}
	commit := ""
	if dropped {
		commit = " or the Change Proposal has a new commit by then"
	}
	requested, _ := requestOf(admitted.next, occurrence)
	if merged(admitted.next) && slices.ContainsFunc(admitted.next.Waits, repository.Wait.Open) {
		return warning, fmt.Sprintf("the Stage `%s` would wait for the Stage `%s`, which waits for an answer, and after the merge no answer continues it.", requested.Stage, stage)
	}
	return warning, fmt.Sprintf("the Stage `%s` starts once the Stage `%s` has ended, unless the work ends or stops first%s.", requested.Stage, stage, commit)
}

// spentBudget tells what the human trigger of occurrence does, for a person to read,
// when its Stage used up its budget (engine.refuse).
func spentBudget(admitted admission, occurrence string) string {
	attempt := admitted.next.Attempts[len(admitted.next.Attempts)-1]
	does := fmt.Sprintf("the Stage `%s` used up its runs in this Attempt, so this ", admitted.stage)
	if attempt.State == repository.AttemptHumanHandoff {
		for _, activation := range attempt.Activations {
			if activation.ID == attempt.Handoff.Interrupted {
				does += fmt.Sprintf("stops the Stage `%s`, which has not ended, and ", activation.Stage)
			}
		}
		return does + "moves the work to Human Handoff."
	}
	handling, _ := requestOf(admitted.next, occurrence)
	return does + fmt.Sprintf("starts the Stage `%s` in its place.", handling.Stage)
}

// actionKey is the idempotency key of an action that moves the Workflow of
// item as it is now (UI-Q12): every accepted one adds an activation or an
// Attempt, or ends the Attempt, and so changes the key.
func actionKey(item repository.WorkItem, name string) string {
	if len(item.Attempts) == 0 {
		return name
	}
	latest := item.Attempts[len(item.Attempts)-1]
	return fmt.Sprintf("%s:%s:%s", name, latest.State, latest.Activations[len(latest.Activations)-1].ID)
}

// stateChanges counts how often people closed and reopened the Work Item in
// Omnigrex.
func (coordinator *Coordinator) stateChanges(ctx context.Context, workItem string) (int, error) {
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, workItem)
	if err != nil {
		return 0, fmt.Errorf("read the conversation of Work Item %s: %w", workItem, err)
	}
	changes := 0
	for _, entry := range entries {
		if entry.Kind == repository.EntryHumanAction && (strings.HasPrefix(entry.Operation, ActionClose+":") || strings.HasPrefix(entry.Operation, ActionReopen+":")) {
			changes++
		}
	}
	return changes, nil
}

// stateActions are the actions that close and reopen item, whose state people
// changed changes times: each change gives both a new key, so that the item can be
// closed and reopened again and again, whether anybody started it or not.
func stateActions(item repository.WorkItem, changes int) []AvailableAction {
	var actions []AvailableAction
	for _, action := range []AvailableAction{{Name: ActionClose, Reason: closeRefusal(item)}, {Name: ActionReopen, Reason: reopenRefusal(item)}} {
		action.Admissible, action.Key = action.Reason == "", fmt.Sprintf("%s:%d", action.Name, changes)
		actions = append(actions, action)
	}
	return actions
}

// availableInputs are the actions that give human input to an agent of item,
// whose ACTIVE Attempt runs restored: an answer is admissible while some
// question round takes one, and an amendment while some input does.
func availableInputs(item repository.WorkItem, restored definition.Definition, state collaboration.State, now time.Time) []AvailableAction {
	var rounds, inputs []string
	for _, round := range state.Rounds {
		rounds = append(rounds, round.Reference)
	}
	for _, input := range state.Inputs {
		inputs = append(inputs, input.Reference)
	}
	refusal := inputRefusals(item, restored, state, now)
	try := func(command, none string, targets []string) AvailableAction {
		action := AvailableAction{Name: command, Reason: none}
		if _, active := item.ActiveAttempt(); !active {
			action.Reason = inactiveInput(item)
			return action
		}
		for _, target := range targets {
			if action.Reason = refusal(command, target); action.Reason == "" {
				action.Admissible = true
				return action
			}
		}
		return action
	}
	return []AvailableAction{
		try(ActionAnswer, "no agent asked a question.", rounds),
		try(ActionAmend, "no human input was accepted that could be amended.", inputs),
		try(ActionSteer, "", []string{""}),
	}
}

// inputRefusals tells why item, whose ACTIVE Attempt runs restored, refuses the
// human input command to target now, or "" when only the text is missing.
func inputRefusals(item repository.WorkItem, restored definition.Definition, state collaboration.State, now time.Time) func(command, target string) string {
	if _, active := item.ActiveAttempt(); !active {
		return func(string, string) string { return inactiveInput(item) }
	}
	route := item.HumanInputRoute(restored)
	return func(command, target string) string {
		tried := state
		receipt := tried.Accept("A-"+command, collaboration.Command{Kind: command, Target: target, Body: command}, collaboration.Admission{
			Active: true, ParticipantID: route.Running, Refusal: route.Refusal, Ended: route.Ended, RoundsRetired: route.RoundsRetired, Gone: route.Gone, Routed: true,
			Actor: collaboration.Actor{ID: command}, Source: collaboration.Source{Channel: collaboration.ChannelOmnigrex, ID: command}, At: now,
		})
		if receipt.ResponseID != "" {
			return ""
		}
		return inputRefusal(receipt)
	}
}
