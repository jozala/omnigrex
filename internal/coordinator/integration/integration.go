// Package integration holds the neutral contracts between the coordinator
// core and an integration provider, such as the GitHub provider of
// internal/provider/github (plan section 3.14, Q29). The provider delivers
// the occurrences of its integration to the core as triggers (Core), and
// the core asks its provider to run actions, to report the triggers it
// refuses, and to present the Work Items' states, reads a Work Item's
// subject, content, Change Proposal, and branch through it, has it evaluate
// the Stages it evaluates, and has it observe the evidence it verifies; it
// prepares each Turn through it: the collaboration channel, the repository
// the Turn works in, the provider's content of the prompt, and the
// provider's MCP scope and ports of the Turn and of its recovery
// (Provider). No contract carries a type of a provider: a provider's
// references and states are opaque to the core.
//
// The contracts live in this core package, which both the core and a
// provider import, so that a provider never imports the core's root
// package.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/createworkitem"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/getplan"
	"github.com/jozala/omnigrex/internal/coordinator/listworkitems"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Identities is the namespace of the coordinator's name-based identities,
// so that a retried occurrence derives the same ones.
var Identities = uuid.MustParse("4f6d6e69-6772-4578-8000-636f6f726469")

// WorkItemReference is a Work Item as the core and its provider name it to
// each other: its ID and number, its repository, and its Linked Issue. The
// provider's subject of a Work Item is its Linked Issue in its repository.
// A Trigger names its Work Item by a part of it.
type WorkItemReference struct {
	ID         string
	Number     int64
	Repository repository.CodeRepository
	Issue      repository.LinkedIssue
}

// The trigger kinds of the occurrences that are no Definition trigger. Every
// other trigger kind is one a Definition subscribes to, such as
// github_label.
const (
	// TriggerBinding binds the Work Item to the Workflow its Value names
	// (Q9), or restarts the dormant Work Item bound to it (Q12).
	TriggerBinding = "binding"
	// TriggerResume resumes the Work Item from Human Handoff in a new
	// Attempt, or restarts the one whose Attempt the closure of its subject
	// cancelled (Q12).
	TriggerResume = "resume"
	// TriggerLifecycle reports that the Work Item's subject was closed or
	// reopened, as its Value says with that word; the core reads its current
	// state, since the state is level-based (Q12).
	TriggerLifecycle = "lifecycle"
	// TriggerChangeProposal reports what became of the Change Proposal which
	// Associated names, whoever did it, as its Value says: a
	// ChangeProposalState, merged (UI-Q30), closed, or open again (UI-Q22).
	TriggerChangeProposal = "change_proposal"
	// TriggerPresentation reports that someone other than the provider
	// changed what presents the Work Item's states, such as removed an
	// indicator; the core has its states presented again, since the
	// presentation is level-based (plan section 3.11, decision 0069). A
	// provider delivers it only for a change of an indicator that presents
	// one of the Work Item's states now (Core.Presents), and never for its
	// own changes (Q16).
	TriggerPresentation = "presentation"
)

// Trigger is one occurrence that a provider delivers to the core. The
// provider filters out its own events (Q16); the actor policy is the core's.
// A provider asks the core whether a human trigger concerns a Work Item
// (Core.Concerns) before it reads anything more for it, and the core
// resolves the actor's permission only once the trigger matched.
type Trigger struct {
	// Delivery is the identity of the delivery that brought the
	// occurrence, which deduplicates it.
	Delivery string
	// Kind is a Definition trigger kind, such as github_label, or one of
	// TriggerBinding, TriggerResume, TriggerLifecycle, TriggerChangeProposal, and
	// TriggerPresentation; Value is the
	// value a Definition subscribes to, such as the label work:notes, or
	// the Workflow of a binding.
	Kind, Value string
	// Revision is the revision the occurrence is bound to, such as a
	// reviewed commit or a pushed head (Q15), or "".
	Revision string
	// Permission is the actor's permission, which the core resolves only
	// after a subscription matched the trigger, or for a resume or a
	// binding, so that an occurrence that matches nothing reads none.
	Permission Permission
	// WorkItem names the Work Item the occurrence concerns by what the
	// occurrence tells: the Issue it is on, by which the core finds the
	// Work Item linked to it (UI-Q15), the number that a branch carries,
	// each with the repository as it is named now, or only the ID that a
	// Change Proposal claims.
	WorkItem WorkItemReference
	// ChangeProposal is the provider's opaque reference of the Change
	// Proposal the occurrence concerns, if any, such as the one a review is
	// on or the branch a push updated.
	ChangeProposal json.RawMessage
	// Associated holds the members that a Work Item's association with the
	// Change Proposal has, as for a Comment, or is nil for an occurrence that
	// names its Work Item without it, such as a push. For a
	// TriggerChangeProposal they identify it (Provider.SameChangeProposal).
	Associated json.RawMessage
	// OnChangeProposal reports that the occurrence of a kind that happens
	// on the subject or on the Change Proposal (definition.TriggerKind.Target),
	// or a resume, was made on the Change Proposal of ChangeProposal, such
	// as a label added to it (Q16): it fires only a trigger with on:
	// change_proposal, runs an action, or resumes, and only while that Change Proposal is
	// the Work Item's current one, its association or else the one a
	// resume would adopt (Q20, decision 0021).
	OnChangeProposal bool
	// Input is the record of what the occurrence supplies to the inputs of
	// the Stage it activates (Q17), a TriggerInput, or nil for none; for an
	// action the core makes it from Text. The core stores it byte for byte
	// with the activation it requests, keeps it when a resume restarts the
	// activation (Q11), and hands it back to the provider for the Turn's
	// prompt (TurnWork). It carries only what the occurrence itself
	// carries, so it costs no read.
	Input json.RawMessage
	// Actor is the human who caused the occurrence, for the conversation of
	// the Work Item (UI-Q7), or the zero Person for any other cause, Comment
	// the comment that asked for an action, or 0, and Text what the actor gave
	// the action.
	Actor   repository.Person
	Comment int64
	Text    string
}

// MaxActionText bounds, in characters, the text of an action that a Turn's
// prompt inlines as its comment input (Q17); the entry of the action holds the
// whole text.
const MaxActionText = 4000

// ActionInput is what the person who ran an action supplied to the inputs of
// the Stage it activates: the comment that asked for the action, or 0, who
// wrote the text, and the text, bounded to MaxActionText characters, with
// Truncated set when it was cut.
type ActionInput struct {
	Comment   int64  `json:"comment"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// TriggerInput is the trigger input (Trigger.Input): Command of an action, and
// Review of a review trigger, the operation of the entry that records the
// Review (repository.Entry.Operation).
type TriggerInput struct {
	Command *ActionInput `json:"command,omitempty"`
	Review  string       `json:"review,omitempty"`
}

// DecodeTriggerInput decodes a trigger input, or the zero TriggerInput for
// none.
func DecodeTriggerInput(raw json.RawMessage) (TriggerInput, error) {
	var input TriggerInput
	if len(raw) == 0 {
		return input, nil
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return TriggerInput{}, fmt.Errorf("decode the trigger input: %w", err)
	}
	return input, nil
}

// Comment is a comment that was written, edited, or deleted (UI-Q6), as the
// entry that ingests it: on the subject of WorkItem, or on the Change
// Proposal of ChangeProposal, whose WorkItem has the ID that the Change
// Proposal claims, if any.
type Comment struct {
	WorkItem       WorkItemReference
	ChangeProposal json.RawMessage
	// Associated holds the members that a Work Item's association with the
	// Change Proposal has (repository.WorkItems.WithChangeProposal).
	Associated json.RawMessage
	Entry      repository.Entry
	// Origin is the ID of the Work Item that Omnigrex posted the comment
	// for, or "" for a comment that Omnigrex did not post for one. Whatever
	// posts such a comment records what it says, so it is never ingested.
	Origin string
}

// Published is what an action published in Omnigrex's own words, for the
// conversation of the Work Item.
type Published struct {
	// Message is what a comment says, without the texts of other records
	// that it includes, or "" without a comment. ChangeProposal is the number
	// of the Change Proposal it is on, or 0 for the subject.
	Message        string
	ChangeProposal int64
}

// Permission resolves an actor's permission level in today's
// repository-role vocabulary, from "none" and "read" to "admin", when the
// core asks for it.
type Permission interface {
	Resolve(ctx context.Context) (string, error)
}

// permissionLevels are the permission levels in the core's order, the
// lowest first.
var permissionLevels = []string{"none", "read", "triage", "write", "maintain", "admin"}

// PermissionAtLeast reports whether the permission level is at least
// minimum in the core's order, none, read, triage, write, maintain, admin,
// by which the core applies its actor policy (Q16). An unknown level or
// minimum permits nothing.
func PermissionAtLeast(level, minimum string) bool {
	levelIndex, minimumIndex := slices.Index(permissionLevels, level), slices.Index(permissionLevels, minimum)
	return levelIndex >= 0 && minimumIndex >= 0 && levelIndex >= minimumIndex
}

// ErrInvalidTrigger reports a trigger that the core can never apply, such
// as one without the Work Item it concerns; its delivery fails for good.
var ErrInvalidTrigger = errors.New("invalid trigger")

// ErrPermanent marks a failure of a provider request that no retry can
// cure, such as a subject that no longer exists or that the provider may no
// longer act on. Act reports such a failure as ErrPermanent.
var ErrPermanent = errors.New("the provider failure is permanent")

// ErrNotInstalled marks a failure of a provider request for which the Code Host said
// that Omnigrex is not installed on the repository.
var ErrNotInstalled = errors.New("Omnigrex is not installed there")

// Unreachable reports whether err is that the Code Host cannot be reached now,
// such as during an outage or within a rate limit, so that the same request may
// succeed later. A provider marks such a failure with a method Transient that
// returns true. A rejected credential, a missing permission, and an answer that
// makes no sense last until somebody acts, and are none.
func Unreachable(err error) bool {
	var transient interface{ Transient() bool }
	return errors.As(err, &transient) && transient.Transient()
}

// Unlinkable is the error that an Issue cannot be linked to a Work Item, as the
// reason for a person to read, without a full stop.
type Unlinkable string

func (reason Unlinkable) Error() string { return string(reason) }

// ActionConsume is the kind of the consumption request (ActionRequest): the
// core asks its provider to consume the trigger of the request's delivery,
// which the core accepted, so that the occurrence fires again when it
// recurs (Q4); the provider, which delivered the trigger, knows what
// consuming it takes, such as the removal of the label whose addition it
// was. The core requests it only for a resume, a binding, or a trigger of a
// kind whose occurrences need consumption
// (definition.TriggerConsumption).
const ActionConsume = "consume"

// ActionUnbind is the kind of the request (ActionRequest) that removes the
// binding of the Workflow named by its Value from the subject: a dormant
// Work Item that a binding of another Workflow bound again ended the
// earlier binding (Q9, Q12), so the provider removes what bound it, such as
// the earlier Workflow's binding label. Removing a binding that is already
// gone is no failure.
const ActionUnbind = "unbind"

// ActionKeepOpen is the kind of the request (ActionRequest) for a Work Item that
// its Workflow keeps open after a merge: the provider takes what it wrote into
// the request's ChangeProposal to close the subject by its merge out again,
// which an earlier Attempt opened it with (UI-Q30, Q50). Nothing that someone
// else wrote changes. A Change Proposal without it is no failure and costs no
// write.
const ActionKeepOpen = repository.EffectKindKeepOpen

// ActionSafetyReport is the kind of the request (ActionRequest) that
// publishes the safety report of an irreversible platform Job of one of the
// Work Item's Turns (decision 0074): the Job exhausted its attempts and
// keeps retrying, and the report makes that visible on the subject without
// changing the Work Item. Its Value is the Job's kind
// (turnexecution.ExhaustedJobKind), and its Key names the Job, so the
// report is published once per Job.
const ActionSafetyReport = "safety_report"

// ActionRequest is one action that the core asks its provider to run,
// idempotently under Key, the core's deterministic key, which every retry
// of the same action keeps (Q14).
type ActionRequest struct {
	Key      string
	WorkItem WorkItemReference
	// Kind is a provider action kind, such as github_label_add, or
	// ActionConsume, and Value its value.
	Kind, Value string
	// ChangeProposal is the provider's reference of the Change Proposal
	// that an action with on: change_proposal acts on, which the core
	// resolved when it queued the action (plan section 3.8), or nil for an
	// action on the subject.
	ChangeProposal json.RawMessage
	// Delivery is the delivery of the trigger that the core answers with
	// the action while it applies the trigger, or "" for any other action,
	// such as an effect: a provider may reuse what it resolved for that
	// delivery, such as a credential.
	Delivery string
	// IncludeAgentOutput and IncludeHandoffCause are the options of a
	// Definition action of a kind with the context form, such as
	// github_comment: what of Context it appends to its value (Q14).
	// Unredacted is redact: false: the action takes the written agent text
	// of Context instead of the redacted one (LL3), so the zero value takes
	// the redacted text.
	IncludeAgentOutput, IncludeHandoffCause, Unredacted bool
	// Options are the kind's own members of a Definition action's context
	// form (definition.ContextForm.Members), as the action's canonical JSON
	// object, or "" for none (decision 0096).
	Options string
	// Context is the action context of a Definition action, which every
	// such action receives whatever its kind; each kind decides what of it
	// it uses (plan section 3.8). It is empty for a consumption.
	Context ActionContext
}

// ActionContext is the neutral context of a Definition action (plan section
// 3.8, Q14): what the core knows of the activation the action belongs to.
// The core computes the redacted texts, since only it holds the
// deployment's secrets (LL3); the provider chooses the redacted or the
// written text by the request's Unredacted, and renders, bounds, and
// neutralizes what it publishes.
type ActionContext struct {
	// Event is the event or trigger that activated the activation the
	// action belongs to, such as workflow.started.
	Event string
	// Outcome and OutcomeKind are the declared outcome whose actions run,
	// or "" outside an outcome's actions; OutcomeKind is "" for an outcome
	// that the coordinator decided, such as one of a github_checks Stage.
	Outcome, OutcomeKind string
	// AgentOutput is the agent's summary that the action may append: the
	// summary of the agent-declared outcome whose actions run, or in
	// on_handoff the summary of the blocked declaration that caused the
	// Human Handoff, else "". RedactedAgentOutput is the same text without
	// the deployment's credentials.
	AgentOutput, RedactedAgentOutput string
	// Output is the Stage output of the same declaration, "" for none
	// (M6-Q5), and RedactedOutput the output without the deployment's
	// credentials. An action that appends agent text appends the output
	// when the declaration has one, and the summary otherwise (M6-Q20).
	Output, RedactedOutput string
	// HandoffCause and HandoffDetail are the built-in cause and the detail
	// of the Human Handoff that on_handoff runs for, else empty;
	// RedactedHandoffDetail is the detail without the deployment's
	// credentials.
	HandoffCause                         repository.HandoffCause
	HandoffDetail, RedactedHandoffDetail string
}

// Presentation is the current states of a Work Item, which its provider
// presents level-based (plan section 3.11, decision 0069): every
// presentation shows the states as they are when the core reads them, so
// the latest one covers every earlier change.
type Presentation struct {
	WorkItem WorkItemReference
	// Attempts are the Work Item's Attempts in order, the latest last.
	Attempts []PresentedAttempt
}

// PresentedAttempt is one Attempt of a Presentation.
type PresentedAttempt struct {
	// Definition is the Attempt's restored Definition snapshot, whose
	// indicators present the Attempt's states (Q8, Q31); Restored is false
	// for an earlier Attempt whose snapshot could not be restored, which
	// never blocks the presentation of the latest one.
	Definition definition.Definition
	Restored   bool
	// Active are the Stages active in the Attempt, in activation order,
	// and Waiting reports that an active activation of the ACTIVE Attempt
	// waits for a human answer (decision 0069).
	Active  []string
	Waiting bool
	// Idle reports that the Attempt is ACTIVE, no activation of it is
	// active or queued, and no ending outcome is completing it (M6-Q17,
	// decision 0095).
	Idle bool
	// Completed and HumanHandoff report the Attempt's ending state.
	Completed, HumanHandoff bool
}

// Shown returns the indicators of the Attempt's own Definition snapshot
// that present its states now, level-based (plan section 3.11, Q19, Q31,
// decision 0069): the status of every active Stage, once each, since
// several Stages may share one; the waiting_for_input indicator while an
// active activation waits for a human answer; the idle indicator while the
// ACTIVE Attempt is idle (decision 0095); and the completed or
// human_handoff indicator once the Attempt is COMPLETED or in Human
// Handoff. A state without a declared indicator shows nothing (Q32), and an
// Attempt whose snapshot was not restored shows none.
func (attempt PresentedAttempt) Shown() []definition.Indicator {
	if !attempt.Restored {
		return nil
	}
	var shown []definition.Indicator
	add := func(indicator definition.Indicator, declared bool) {
		if declared && !slices.Contains(shown, indicator) {
			shown = append(shown, indicator)
		}
	}
	for _, active := range attempt.Active {
		if stage, found := attempt.Definition.Stage(active); found {
			add(stage.Status())
		}
	}
	if attempt.Waiting {
		add(attempt.Definition.StateIndicator(definition.StateWaitingForInput))
	}
	if attempt.Idle {
		add(attempt.Definition.StateIndicator(definition.StateIdle))
	}
	switch {
	case attempt.Completed:
		add(attempt.Definition.StateIndicator(definition.StateCompleted))
	case attempt.HumanHandoff:
		add(attempt.Definition.StateIndicator(definition.StateHumanHandoff))
	}
	return shown
}

// RefusalCause is why the core refused a trigger, in the terms its provider
// renders the report in (Refusal).
type RefusalCause string

const (
	// RefusedWithReason is a refusal for the core's own Reason, such as
	// Definitions that do not load at the default branch.
	RefusedWithReason RefusalCause = ""
	// RefusedSubjectClosed is a trigger of a Work Item whose subject is
	// closed: a closed subject starts no work (Q12).
	RefusedSubjectClosed RefusalCause = "subject_closed"
	// RefusedActive is a start of a Workflow while Attempt of the Workflow
	// Active is active: one Workflow runs on a Work Item at a time (UI-Q28).
	RefusedActive RefusalCause = "active"
	// RefusedFinishing is a new Attempt that would start beside the Turn
	// that the end of Attempt is still stopping (V5 r1 D5): its Human
	// Handoff, or, with Closure, the closure of the subject.
	RefusedFinishing RefusalCause = "finishing"
	// RefusedMerged is a new Attempt on merged work: the Change Proposal
	// of number ChangeProposal was merged, or the Work Item's one, for 0.
	RefusedMerged RefusalCause = "merged"
	// RefusedAbandoned is an occurrence on the Change Proposal of number
	// ChangeProposal, which was closed without being merged.
	RefusedAbandoned RefusalCause = "abandoned"
)

// Refusal is a trigger that the core accepted but that starts nothing,
// which the core reports on the Work Item's subject through its provider:
// a binding that does not bind (Binding), whose trigger the core consumes
// with its own request, or a new Attempt that cannot start. The provider
// renders the report in its own words and posts it once under Key, the
// core's deterministic key (Provider.Refuse).
type Refusal struct {
	Key      string
	WorkItem WorkItemReference
	// Delivery is the delivery of the refused trigger, as for an
	// ActionRequest.
	Delivery string
	// Workflow is the Workflow of the binding, or of the Work Item.
	Workflow string
	// Trigger is the refused trigger's kind: TriggerBinding,
	// TriggerResume, or a Definition trigger kind.
	Trigger string
	Binding bool
	Cause   RefusalCause
	// Reason is the core's reason for RefusedWithReason.
	Reason string
	// Active is the Workflow whose Attempt is active, for RefusedActive.
	Active string
	// Attempt is the active Attempt, for RefusedActive and, when there is one,
	// for RefusedMerged, and for RefusedFinishing the one whose stopped Turn is
	// still finishing, with Closure when a closure ended it.
	Attempt int
	Closure bool
	// ChangeProposal is the number of the Change Proposal, for
	// RefusedMerged and RefusedAbandoned.
	ChangeProposal int64
}

// Reads are a provider's reads of one Work Item's subject (Provider.Reads),
// with what it resolved for them, such as a credential. The core opens them
// once for each trigger it applies and each effect it runs, and reads
// through them while it does.
type Reads interface {
	// Content is the content of the Work Item's repository, from which
	// the core loads its Definitions and Agent Profiles (Q7, Q19).
	definition.Content
	// Open reports whether the Work Item's subject is open now (Q12). A
	// subject that no longer exists as the one referenced, deleted,
	// transferred, or replaced, is ErrPermanent.
	Open(ctx context.Context) (bool, error)
	// Texts reads whether the subject is open now, as Open does, and, when
	// it is, its title and description as the first revision of the Work
	// Item's, by whoever opened the subject and when (UI-Q5, Q18).
	Texts(ctx context.Context) (open bool, texts repository.TextRevision, err error)
	// Comments reads the comments of the subject, oldest first (UI-Q16).
	Comments(ctx context.Context) ([]Comment, error)
	// ChangeProposal reads the Change Proposal of the provider's
	// reference now, such as the Work Item's association (Q20).
	ChangeProposal(ctx context.Context, reference json.RawMessage) (ChangeProposal, error)
	// Branch reads the Change Proposals of the Work Item's branch (Q20).
	Branch(ctx context.Context) (Branch, error)
	// BranchHead reads the head of the Work Item's branch, or "" when the
	// branch does not exist (V5 r2 E5).
	BranchHead(ctx context.Context) (string, error)
}

// ChangeProposalState is what became of a Change Proposal.
type ChangeProposalState string

const (
	ChangeProposalOpen   ChangeProposalState = "open"
	ChangeProposalClosed ChangeProposalState = "closed"
	ChangeProposalMerged ChangeProposalState = "merged"
	// ChangeProposalReplaced is a reference whose Change Proposal no
	// longer has its identity, such as a number that names another one.
	ChangeProposalReplaced ChangeProposalState = "replaced"
)

// ChangeProposal is a Change Proposal as the provider read it now: what
// became of it, its number, which names it in the core's reports and keys,
// its head, and its head and base branches. A replaced one has only its
// state and number.
type ChangeProposal struct {
	State                  ChangeProposalState
	Number                 int64
	Head                   string
	HeadBranch, BaseBranch string
}

// Branch is what the Work Item's branch holds of the Change Proposals that
// the Work Item's work opened from it (Q20): the reference of the one open
// Change Proposal a Work Item without an association adopts, if there is
// exactly one, and its head, and the numbers of those that were merged and
// of those closed without being merged, in ascending order.
type Branch struct {
	Adoptable json.RawMessage
	Head      string
	Merged    []int64
	Closed    []int64
}

// EvaluationRequest is one evaluation of an activation of a Stage that its
// provider evaluates (definition.Stage.Evaluated), such as a read of the
// checks of a Change Proposal head: the Work Item, its associated Change
// Proposal, the Attempt's Definition snapshot and the activation's Stage,
// the evaluation as the activation recorded it, and the core's clock.
type EvaluationRequest struct {
	WorkItem       WorkItemReference
	ChangeProposal json.RawMessage
	Definition     definition.Definition
	Stage          string
	// Head is the Change Proposal head the evaluation is on, Started when
	// the evaluation of that head started, Deadline the activation's
	// absolute deadline, and State the provider's opaque state of it.
	Head              string
	Started, Deadline time.Time
	State             json.RawMessage
	// Approved is the Change Proposal head that the Work Item's latest
	// review_approved declaration verified, in any of its Attempts, or ""
	// when it has none or a later review declaration of another kind, such
	// as review_changes_requested, superseded it: the head a github_merge
	// Stage merges (M7-Q26). It is "" for a Stage that does not use it
	// (definition.Stage.UsesApprovedHead).
	Approved string
	// Publication is the Omnigrex-held plan that a Stage which publishes one
	// writes (definition.Stage.Publishes, M7-Q43), as the core reads it for
	// this poll, or nil when the Work Item holds no such plan or the Stage
	// publishes none.
	Publication *Publication
	// StaysOpen tells that a closed Linked Issue ends nothing
	// (Evaluation.SubjectClosed): the Work Item was reopened in Omnigrex and
	// the Issue was not yet, or the Issue was closed while GitHub
	// collaboration was off.
	StaysOpen bool
	// Unread, if set, is what the core could not read for this poll: the
	// provider reads nothing, and the activation waits for its next poll,
	// or times out at its deadline, which the provider reports naming it.
	Unread Unread
	Now    func() time.Time
}

// Publication is the plan that a Stage which publishes one writes (M7-Q43,
// Q54): the plan revision's number in its Work Item, counted from 1 (P1,
// P2, and so on, M6-Q6), its text as the core holds it, without the
// deployment's credentials (LL3), and the Source Work Item of the Work Item
// the Stage runs for, or the zero value when no Dispatcher started it.
//
// Pushed are the heads that the Work Item's activations of the Stage
// recorded, in any Attempt: the heads the Stage pushed. States are the
// evaluation states that those activations recorded
// (Evaluation.State), opaque to the core, in which the provider finds the
// commits an activation recorded before a branch pointed at them. The Stage
// builds on and merges only the heads these record (M7-Q54).
type Publication struct {
	Revision int
	Text     string
	Source   WorkItemReference
	Pushed   []string
	States   []json.RawMessage
}

// Unread is what the core could not read for a poll of an evaluated Stage
// (EvaluationRequest.Unread), which its provider names in its own words;
// the zero value is a poll that read everything it needed.
type Unread int

const (
	// UnreadChecks is a poll whose claim ended before the provider read
	// the checks.
	UnreadChecks Unread = iota + 1
	// UnreadDefinitionSnapshot is a poll that could not read the
	// Attempt's Definition snapshot.
	UnreadDefinitionSnapshot
	// UnreadPublication is a poll that could not read the plan its Stage
	// publishes (EvaluationRequest.Publication).
	UnreadPublication
)

// Evaluation is the provider's evaluation of an activation, which is not
// yet decided, decides one of the Stage's outcomes, or hands the Attempt
// off (Q12).
//
// Head, Started, and State are the evaluation the activation records, which
// restarts on a moved head; HeadRead reports that Head is the head the
// provider read now, against which an outcome that dequeues checks a queued
// request's revision (Q15). Verdict is what decided the evaluation, such as
// passed, failed, or timed_out, and "" while it waits, polled again at
// NextPoll. Outcome is the Stage's outcome of the verdict, with its bounded
// Summary (definition.MaxSummaryLength); a verdict whose outcome the Stage
// does not define, or a read that can never succeed or that found the
// Change Proposal changed, hands the Attempt off instead (Handoff). Failing
// counts the failing checks of a decided evaluation, for the core's log.
// Failure is a read that failed this time, which leaves the evaluation as
// it was, waiting until its deadline, for the core to log.
type Evaluation struct {
	Head     string
	Started  time.Time
	State    json.RawMessage
	HeadRead bool
	Verdict  string
	Outcome  string
	Summary  string
	NextPoll time.Time
	Handoff  *Handoff
	Failing  int
	Failure  error
	// Warning, beside a decided outcome, is what the decision left undone,
	// such as a head branch GitHub refused to delete, for the core to log.
	Warning string
	// WaitingDiagnostic is a bounded, sanitized explanation of a retryable
	// evidence blocker, emitted only when it changes. It is not an API failure
	// or a post-decision warning.
	WaitingDiagnostic string
	// SubjectClosed reports that the provider read the Work Item's subject
	// closed, so the core ends the Work Item as the subject's closure does
	// (Q12), after the decided outcome, if any: an outcome that may close
	// the subject completes the Attempt, and otherwise the Attempt is
	// cancelled. Only a Stage that may close its subject
	// (definition.Stage.Closes) reports it, since the closure of the
	// subject defers to its active activation's next poll (M7-Q25).
	SubjectClosed bool
	// Merged reports that the Change Proposal was merged while the Stage
	// waited, but not as the Stage merges it, such as at a head that nobody
	// approved, and that the Definition closes the Work Item after a merge: the
	// core closes it without an outcome, which cancels the Attempt (UI-Q30).
	Merged bool
	// Published, beside a decided outcome of a Stage that publishes a plan
	// (definition.Stage.Publishes), is the number of the plan revision that
	// the provider wrote, which may be an earlier revision of the request's
	// Publication when it wrote that one in an earlier poll of the
	// activation; 0 otherwise. The revision of a Stage that publishes the
	// Work Item's own plan becomes its current plan (M7-Q68).
	Published int
	// Message is the text of the comment that the evaluation or an earlier
	// one posted once under MessageKey, or "" for none.
	Message, MessageKey string
}

// Handoff is an evaluation that hands the Attempt off, with its cause and
// detail.
type Handoff struct {
	Cause  repository.HandoffCause
	Detail string
}

// InstalledRepositories are the repositories that Omnigrex is installed on. Those
// of the owners in Unread are as they were in the last list.
type InstalledRepositories struct {
	Repositories []repository.CodeRepository
	Unread       []UnreadRepositories
}

// UnreadRepositories is that the repositories of Owner could not be listed because
// of Err.
type UnreadRepositories struct {
	Owner string
	Err   error
}

// Provider is the integration provider of the core's Work Items.
type Provider interface {
	// DefinitionProvider is the provider as the Definition loader
	// validates Definitions for it (Q29, Q33).
	DefinitionProvider() definition.Provider
	// Act runs one action request idempotently under its key (Q14). A
	// failure that no retry can cure is ErrPermanent. It returns what the
	// action published, also when an earlier try published it.
	Act(ctx context.Context, request ActionRequest) (Published, error)
	// FitOutput checks, when a Turn declares an outcome with a Stage
	// output, that the action requests that would run for the declaration,
	// each with the output in its context, publish the output whole
	// (M6-Q24): it returns a definition.OutputTooLargeError for the first
	// action that, rendered with its own text, would exceed the provider's
	// limit, and nil when every one fits. The core then refuses the
	// declaration, so the agent shortens the output in the same Turn; the
	// provider never cuts an output. The requests' keys are not the keys
	// of the actions that later run, so the provider allows for the
	// longest key it accepts, and a rendering that depends on what the
	// provider reads only when it publishes is sized at its largest.
	FitOutput(requests []ActionRequest) error
	// Refuse reports a refused trigger on the Work Item's subject, once
	// under its key, and returns the text of the report.
	Refuse(ctx context.Context, refusal Refusal) (string, error)
	// Present presents a Work Item's current states.
	Present(ctx context.Context, presentation Presentation) error
	// InstalledRepositories lists every repository that Omnigrex is installed
	// on now (UI-Q4). last is the list before, of which it keeps what belongs
	// to a part that it cannot read.
	InstalledRepositories(ctx context.Context, last []repository.CodeRepository) (InstalledRepositories, error)
	// Reads opens the reads of a Work Item's subject, while the core
	// applies the trigger of delivery, or for any other work if delivery
	// is "": a provider may reuse what it resolved for that delivery.
	Reads(ctx context.Context, delivery string, workItem WorkItemReference) (Reads, error)
	// Claims reports whether the Change Proposal of a trigger that names
	// its Work Item only through that Change Proposal, such as a review,
	// may be the Work Item's, from the Work Item's subject and its
	// association, if any, alone.
	Claims(workItem WorkItemReference, association, changeProposal json.RawMessage) bool
	// Associated reports whether a trigger's Change Proposal is the Work
	// Item's associated one, association, such as a review of it or a push
	// to its head branch (V5 r1 D12).
	Associated(workItem WorkItemReference, association, changeProposal json.RawMessage) bool
	// Evaluate evaluates an activation of a Stage the provider evaluates
	// (plan section 3.14): it decides an outcome or not yet.
	Evaluate(ctx context.Context, request EvaluationRequest) Evaluation
	// SameChangeProposal reports whether two of the provider's Change
	// Proposal references name the same Change Proposal, whatever else
	// they record, such as a recorded association and the Change Proposal
	// a declaration observed (Q20).
	SameChangeProposal(recorded, observed json.RawMessage) bool
	// DescribeLoss reports in the provider's words why a Turn request
	// cannot work on its Change Proposal, for the Human Handoff that
	// follows or the failure of the request.
	DescribeLoss(loss ChangeProposalLoss) (string, error)
	// CollaborationChannel names the collaboration channel of a Work
	// Item's subject, on which the core opens the Work Item's
	// collaboration before its first Turn (decision 0055), and once a person
	// comments or gives input before that.
	CollaborationChannel(ctx context.Context, workItem WorkItemReference) (repository.CollaborationChannel, error)
	// Repository resolves the repository that a Turn of the Work Item
	// works in: its clone URL, the credential that clones it, which it
	// passes to redact as soon as it holds it, its default branch at its
	// current revision, and the Work Item's branch, the Turn's initial
	// branch.
	Repository(ctx context.Context, workItem WorkItemReference, redact func(string)) (turnexecution.Repository, error)
	// RepositoryCredential resolves the credential of the repository that
	// a Turn of the Work Item works in again.
	RepositoryCredential(ctx context.Context, workItem WorkItemReference) (string, error)
	// TurnContent renders the provider's content of a Turn's prompt from
	// what the Turn works on (plan section 3.14, input sources), when the
	// prompt is rendered.
	TurnContent(work TurnWork) (TurnContent, error)
	// SuppliedInputs returns the provider's input sources that a trigger
	// input, the provider's record of what a trigger supplied to a Stage's
	// inputs (Trigger.Input), supplies, such as the text of a command; none
	// for a nil trigger input. The core checks with it, when it submits a
	// Turn, that the Turn has every required input that the provider
	// renders from the trigger input (Q17).
	SuppliedInputs(triggerInput json.RawMessage) ([]string, error)
	// Capabilities builds the capability context and ports of a Turn's
	// MCP registration: the provider's scope of the Turn, and its ports
	// around the core's.
	Capabilities(turn TurnCapabilities) (mcp.CapabilityContext, mcp.TurnPorts, error)
	// Recovery builds the mutation recovery of a recovered Turn around
	// the core's recovery ports: the recovery scope's capability context,
	// the provider's ports, and the recovery grant of the Turn's Role. It
	// refuses a reservation of one of the provider's own tools that the
	// recovered scope does not admit.
	Recovery(turn TurnRecovery) (mcp.MutationRecovery, error)
	// CheckStart returns why the provider refuses a Started Work Item
	// before anything is created (M7-Q22): a label that Omnigrex owns or
	// that is an indicator of the started Workflow's Definition, or a body
	// that an Issue could not show whole, sized at its largest, also for a
	// Work Item that gets none for now; "" when it has nothing against it.
	CheckStart(start WorkItemStart) string
	// ReportOpenStarted comments on the subject of a Source Work Item that
	// was closed, once under the report's key, with its Started Work Items
	// that stay open (M7-Q72), and returns the text of the comment. A
	// failure that no retry cures, such as a subject that refuses comments,
	// is ErrPermanent.
	ReportOpenStarted(ctx context.Context, report OpenStartedReport) (string, error)
	// PostEntry posts an entry of a conversation on the Linked Issue, or on
	// its Change Proposal, once under its key (UI-Q17, Q26, Q33). A failure
	// that no retry cures, such as an Issue that refuses comments, is
	// ErrPermanent, as for every method of mirroring.
	PostEntry(ctx context.Context, entry MirroredEntry) error
	// WriteIssue brings what write names of the Linked Issue to the state of
	// the Work Item and leaves the rest of the Issue as it is.
	WriteIssue(ctx context.Context, write IssueWrite) (WrittenIssue, error)
	// CreateIssue creates the Linked Issue of a Work Item that has none, once,
	// with its title and description and, if it can, a link to the Work Item
	// (UI-Q16). It first looks for one that an earlier try created.
	CreateIssue(ctx context.Context, creation IssueCreation) (WrittenIssue, error)
	// NestIssue shows the Linked Issue of workItem as a sub-issue of parent, in
	// the same repository (M7-Q64). One that is nested there already is no
	// failure.
	NestIssue(ctx context.Context, workItem WorkItemReference, parent repository.LinkedIssue) error
	// ReadIssue reads the open Issue of number in the repository with its
	// comments, to link it to a Work Item (UI-Q16). One that cannot be linked,
	// such as a closed one or a Change Proposal, is Unlinkable.
	ReadIssue(ctx context.Context, repository repository.CodeRepository, number int64) (ExistingIssue, error)
	// Quotable is text as a description quotes it, which is safe by itself:
	// wherever a provider publishes the description, it mentions nobody and
	// changes nothing of what follows it.
	Quotable(text string) string
	// ShowsOutput reports whether an Issue shows anything of output.
	ShowsOutput(output string) bool
	// IsTitle and IsDescription report whether the title or the description
	// that an Issue shows, without what the provider added to it, is text as the
	// provider writes it. They alone decide whether a text there is Omnigrex's
	// own or an edit by somebody else, in an event as after a write.
	IsTitle(text IssueText, shown string) bool
	IsDescription(text IssueText, shown string) bool
	// ShowsTitle reports whether an Issue can have title, of which the
	// provider leaves out what it cannot write.
	ShowsTitle(title string) bool
	// NameSubject names the Linked Issue of a Work Item, such as Issue #12.
	NameSubject(issue repository.LinkedIssue) string
	// SubjectKind is what the provider calls a Linked Issue, such as Issue, for
	// people to read.
	SubjectKind() string
	// SubjectURL is the link to the Linked Issue of a Work Item in the
	// repository, without a read.
	SubjectURL(repository repository.CodeRepository, issue repository.LinkedIssue) string
	// MirroringAdvice tells a person what they can do when lane gave something
	// up, for a Work Item that has a Linked Issue if linked (UI-Q41).
	MirroringAdvice(lane repository.MirrorLane, linked bool) string
	// NameChangeProposal names the Change Proposal of a stored reference, such
	// as Pull Request #7, and gives the link to it, both without a read, or two
	// empty texts for a reference that has no link.
	NameChangeProposal(reference json.RawMessage) (name, url string)
	// ExplainCause explains a Human Handoff cause to a person, without its
	// code (Q14).
	ExplainCause(cause repository.HandoffCause) string
}

// MirroredEntry is an entry of the conversation that the provider posts on
// the Linked Issue of WorkItem in its own words (Provider.PostEntry), or on the
// Change Proposal of the number ChangeProposal, unless that is 0.
type MirroredEntry struct {
	// Key is the core's deterministic key, under which the entry is posted
	// once.
	Key      string
	WorkItem WorkItemReference
	Kind     repository.EntryKind
	// Author wrote the entry; RoleDisplayName is the display name of the Role
	// of an agent, or "". Only the Name of a person may be published (UI-Q43).
	Author          repository.Person
	RoleDisplayName string
	// Text is what the entry says, without the deployment's secrets. Round is
	// the question round of a QUESTIONS entry, Answers what an ANSWER entry
	// says to single questions of its Round, if it does, Handoff the context of
	// the Human Handoff of a HANDOFF entry, and Review what a REVIEW entry
	// judged, all without them too.
	Text           string
	Round          collaboration.Round
	Answers        []collaboration.QuestionAnswer
	Handoff        ActionContext
	Review         repository.Review
	ChangeProposal int64
}

// IssueWrite is what the Linked Issue of WorkItem has to take over
// (Provider.WriteIssue). Titles and Descriptions are the ones that the Issue
// may hold, as far as the core knows, and the last of each is the one that it
// has to hold. Any other that it shows was given to it by somebody else, and is
// told and not overwritten (ShownText). With Takeover, the Issue has its own
// texts from before it was linked: the title is replaced, and the body stays
// quoted after the description (UI-Q16), unless an earlier try did that. Closed
// is whether to close or to open the Issue, or nil for neither.
type IssueWrite struct {
	WorkItem             WorkItemReference
	Titles, Descriptions []IssueText
	Takeover             bool
	Closed               *bool
}

// IssueText is a title or a description of a Work Item: Text as somebody wrote
// it, and Public without the deployment's secrets, the only form that may be
// written to an Issue. Agent is whether an agent or a Workflow wrote it and not a
// person, so that an Issue mentions only its participants for it (decision 0093).
type IssueText struct {
	Text, Public string
	Agent        bool
}

// Is reports whether an Issue that shows shown shows text, in either form,
// since a person may have written a secret there. written is how the Code Host
// holds a text.
func (text IssueText) Is(shown string, written func(string) string) bool {
	shown = written(shown)
	return shown == written(text.Text) || shown == written(text.Public)
}

// IssueCreation is the Issue to create for WorkItem with the last of Titles
// and of Descriptions (Provider.CreateIssue), which was first asked for at
// Asked. An earlier try may have created it with others of them. Parent is the
// Issue of the Source Work Item that WorkItem was created from, or zero for one
// that a person created: the Issue names it after the description, as the one
// that a Dispatcher started it from, with the Work Items that it depends on, if
// Started, and has Labels.
type IssueCreation struct {
	WorkItem             WorkItemReference
	Titles, Descriptions []IssueText
	Asked                time.Time
	Parent               repository.LinkedIssue
	Labels               []string
	Started              bool
	DependsOn            []WorkItemReference
}

// WrittenIssue is an Issue after the provider wrote it, or found it written:
// its title and description, and whether it is closed.
type WrittenIssue struct {
	Issue              repository.LinkedIssue
	Title, Description ShownText
	Closed             bool
}

// ShownText is the title or the description that an Issue shows: Known is the
// number, from 1, of the one among those of the write or creation, the last
// one if several are the same, or 0 for Text, which somebody else gave it. The
// Issue shows it since Updated at the latest, on the Code Host's clock.
type ShownText struct {
	Known   int
	Text    string
	Updated time.Time
}

// IssueTexts are the title and the description that the Code Host tells of a
// Linked Issue, or nil for one that it tells nothing of. Author gave them to
// it, and Updated is when it last changed, on the Code Host's clock.
type IssueTexts struct {
	Title, Description *string
	Author             repository.Person
	Updated            time.Time
}

// ExistingIssue is an Issue that a Work Item can be linked to, with its
// comments, oldest first.
type ExistingIssue struct {
	Issue    repository.LinkedIssue
	Comments []Comment
}

// WorkItemStart is what the provider checks of a Started Work Item that a
// Dispatcher's Turn starts through create_work_item (M7-Q22): the started
// Workflow's Definition, the title and the body without the Turn's secrets, and
// the labels of its Issue.
type WorkItemStart struct {
	Definition  definition.Definition
	Title, Body string
	Labels      []string
}

// OpenStartedReport is the report on the closed subject of a Source Work
// Item (Provider.ReportOpenStarted): the core's deterministic key, the
// Source Work Item, and its Started Work Items that stay open, oldest
// first.
type OpenStartedReport struct {
	Key    string
	Source WorkItemReference
	Open   []OpenStarted
}

// OpenStarted is a Started Work Item that stays open: its number, the key that
// names it in its Source Work Item, and its current Workflow.
type OpenStarted struct {
	Number        int64
	Key, Workflow string
}

// ChangeProposalLoss is why a Turn request cannot work on its Change
// Proposal (Provider.DescribeLoss): the Work Item's associated Change
// Proposal of number Number was merged, closed, or replaced (State), or,
// when Adopted, the Change Proposal that the Turn request Request adopted
// at Head is no longer the one open Change Proposal of the Work Item's
// branch (Branch.Adoptable).
type ChangeProposalLoss struct {
	WorkItem WorkItemReference
	State    ChangeProposalState
	Number   int64
	Adopted  bool
	Request  string
	Head     string
}

// TurnWork is what a Turn works on, by its provider's opaque references:
// the Work Item, the Change Proposal at the head the Turn works on, if any,
// and otherwise the head of the Work Item's existing branch, if the Turn
// works on it (V5 r2 E5), with the numbers of the Change Proposals from it
// that were closed without being merged (Branch.Closed).
//
// ClosesIssue tells that the merge of the Work Item's Change Proposal closes
// its Linked Issue, if it has one, as the Workflow does by default (UI-Q30).
//
// Sources are the input sources of the Turn's Stage, whose entries the
// provider renders (TurnContent.Inputs), and TriggerInput is the
// provider's record of what the activation's trigger supplied to them
// (Trigger.Input), or nil.
type TurnWork struct {
	WorkItem       WorkItemReference
	ChangeProposal json.RawMessage
	Head           string
	BranchHead     string
	Closed         []int64
	ClosesIssue    bool
	Sources        []string
	TriggerInput   json.RawMessage
}

// TurnContent is the provider's content of one Turn's prompt (plan section
// 3.14, input sources), in its own words; the core renders the rest of the
// prompt around it: the Stage, the Work Item with its conversation, the
// event and literal inputs and the inputs' prefixes, the Human Handoff
// record, the delivered human input, and the outcomes. Every human or agent
// text the provider inlines is bounded, attributed to its author, and quoted
// as reported text, so none of it becomes a line of the prompt or is read as
// a command (Q16, Q18); a text cut at its bound says so on a line that names
// the MCP tool that reads the rest (Q17).
type TurnContent struct {
	// Inputs are the list entries of the input sources the provider
	// renders, by input name, such as change_proposal, each in
	// lines that end in a newline. A source whose activation's trigger did
	// not supply it, such as an optional command text of a Stage that a
	// label activated, has no entry.
	Inputs map[string]string
	// ChangeProposal names the Change Proposal the Turn works on at its
	// head, or is "" for none.
	ChangeProposal string
	// Branch describes the Work Item's existing branch that a Turn without
	// a Change Proposal works on, in lines that each end in a newline, or
	// is "" for none.
	Branch string
}

// TurnCapabilities is what a Turn's MCP registration is built from
// (Provider.Capabilities): what the Turn works on, and HeadBranch, the head
// branch of its Change Proposal as its launch read it; the repository's
// default branch at Revision as the launch resolved it; the Turn's Role,
// with its display name, and Agent Profile; when the Turn was created; the
// core's ports of the Turn; and the execution platform's capability view of
// the Turn's ledger (Platform), which backs what the provider reads of the
// Turn's own publications.
type TurnCapabilities struct {
	Work            TurnWork
	HeadBranch      string
	DefaultBranch   string
	Revision        string
	Role            role.ID
	RoleDisplayName string
	Profile         string
	CreatedAt       time.Time
	Ports           TurnPorts
	Platform        mcp.TurnPorts
}

// TurnPorts are the core's registration-bound ports of one Turn, which the
// provider's ports of the Turn serve beside its own (Provider.Capabilities):
// the execution's authority, the Stage declaration and its review and
// clarification evidence, the Work Items it starts and the plans it reads,
// the clarification records of the Work Item's
// collaboration, and the admission of the Turn's mutations and native
// reviews.
type TurnPorts interface {
	mcp.TurnPorts
	completestage.Ports
	completestage.ReviewPorts
	completestage.ClarificationPorts
	createworkitem.Ports
	createworkitem.RecordPorts
	getplan.Ports
	workitem.Ports
	ConversationPorts
	listworkitems.Ports
	clarification.RequestPorts
	clarification.TurnAdmissionPorts
	clarification.ResolutionPorts
	clarification.AssessmentPorts
	clarification.RecordPorts
	// AdmitReview fences a native review of the Turn by the core's rule
	// (decision 0076), and refuses one that RecordReview could not record,
	// before it is posted. operation is the one that the agent gave; the
	// record has the ID of the mutation's reservation instead.
	AdmitReview(ctx context.Context, operation, text string, review repository.Review, changeProposal int64) error
}

// ConversationPorts record what the Turn's agent said, once its comment or its
// native review was posted, in the Work Item's conversation.
type ConversationPorts interface {
	// RecordMessage records the message that the comment of operation
	// carries, once: on the Change Proposal of the number changeProposal, or
	// on the Work Item's subject for 0.
	RecordMessage(ctx context.Context, operation, text string, changeProposal int64) error
	// RecordReview records the Review of the Change Proposal of the number
	// changeProposal that the agent submitted by operation, with the text and
	// the inline comments as the agent wrote them, once (UI-Q25).
	RecordReview(ctx context.Context, operation, text string, review repository.Review, changeProposal int64) error
}

// TurnRecovery is what the mutation recovery of a recovered Turn is built
// from (Provider.Recovery): the Work Item, whether the merge of its Change
// Proposal closes its Linked Issue (TurnWork.ClosesIssue), the Change Proposal
// the Turn worked on at its pinned head, if any, the Turn's Role under the current
// Role Policy, the recovered execution's scope without a capability
// context, the core's recovery ports, the platform's persisted publication
// evidence of the reservation, if it has any, and the reservation being
// reconciled.
type TurnRecovery struct {
	WorkItem       WorkItemReference
	ClosesIssue    bool
	ChangeProposal json.RawMessage
	Head           string
	Role           role.ID
	Policies       role.PolicyCatalog
	Scope          mcp.ToolScope
	Ports          RecoveryPorts
	Publication    mcp.PublishedMutation
	Reservation    mcp.MutationReservation
}

// RecoveryPorts are the core's ports of a recovered Turn, which read what
// the Turn recorded and never record: the recovered authority, the Stage
// declaration it recorded, the Work Items it started, and the Work Item's
// collaboration ledger.
type RecoveryPorts interface {
	mcp.TurnPorts
	ConversationPorts
	completestage.Ports
	createworkitem.RecordPorts
	clarification.RecoveryPorts
}

// Core is the coordinator core as a provider delivers its triggers to it.
type Core interface {
	// Receive applies one trigger. An error the core can never get past
	// wraps ErrInvalidTrigger; any other error is retried with the
	// delivery.
	Receive(ctx context.Context, trigger Trigger) error
	// FindRepositories has the core list the installed repositories again
	// (Provider.InstalledRepositories). A provider calls it when they changed.
	FindRepositories(ctx context.Context) error
	// Ingest records a comment in the conversation of its Work Item and
	// returns the entry as stored, or false for a comment that concerns no
	// Work Item or that Omnigrex posted for it (Comment.Origin). The Work
	// Item's collaboration is open then, so a command in the comment finds it.
	Ingest(ctx context.Context, comment Comment) (repository.Entry, bool, error)
	// IngestReview records a Review that was given on the Code Host (UI-Q25),
	// or the edited text of one that is recorded, like a comment. read adds
	// what the event does not tell to the entry: the text as it is now, and,
	// unless the entry is Edited, what the Review judged. The core calls it
	// only for a Review that it records.
	IngestReview(ctx context.Context, review Comment, read func(ctx context.Context, entry *repository.Entry) error) error
	// Record records an entry in the conversation of a Work Item
	// (repository.Conversation), now when it has no time.
	Record(ctx context.Context, workItem string, entry repository.Entry) error
	// EditTexts records an edit of the title, the description, or both of a
	// Work Item's subject (UI-Q5), if the subject has a Work Item. The texts
	// that the edit left alone are nil.
	EditTexts(ctx context.Context, workItem WorkItemReference, texts IssueTexts) error
	// Concerns is the cheap Work Item gate: whether a human trigger
	// concerns one of the core's Work Items, which the core decides from
	// its own records alone. A provider reads nothing more for a trigger
	// that concerns none, and never delivers it. Whether the trigger
	// matches, the core evaluates once, in Receive.
	Concerns(ctx context.Context, trigger Trigger) (bool, error)
	// Presents is the cheap gate of a presentation trigger: the indicators
	// that present the states of the Work Item the trigger concerns now,
	// those its latest Attempt shows (PresentedAttempt.Shown), which the
	// core computes from its own records alone; none for a trigger that
	// concerns no Work Item. A provider reads nothing more for a change
	// that touches none of them, and never delivers it.
	Presents(ctx context.Context, trigger Trigger) ([]definition.Indicator, error)
	// Subscribes reports whether the Work Item's Workflow subscribes a
	// human trigger of kind with value on the Definition that an occurrence
	// would be matched on now, such as an action a provider's
	// collaboration intake must tell apart from an invalid one.
	Subscribes(ctx context.Context, workItem, kind, value string) (bool, error)
	// Subscriptions returns every trigger of kind of the Work Item's
	// Workflow on its latest Attempt's Definition snapshot, each with the
	// Stage it activates, such as the actions a provider's
	// collaboration intake lists in its feedback for an invalid command
	// (M7-Q61). A Work Item that does not exist subscribes none.
	Subscriptions(ctx context.Context, workItem, kind string) ([]Subscription, error)
}

// Subscription is one trigger of a Work Item's Workflow and the name of the
// Stage it activates.
type Subscription struct {
	Stage   string
	Trigger definition.Trigger
}
