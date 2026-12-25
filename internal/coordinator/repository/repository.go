// Package repository holds the persistence ports of the configurable
// coordinator (phase-two plan sections 3.2 and 8, Q23): content-addressed
// Definition snapshots, the Work Item aggregate with its binding, Attempts,
// activations, Participants, Change Proposal association, emitted events,
// waits for human answers, and ordered effect queue, and the Work Item's
// collaboration with its humans (collaboration.go). Every binding enforces the
// aggregate's invariants itself through Validate, so the memory and
// PostgreSQL bindings agree on them; the conformance suite in repositorytest
// pins both.
package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var (
	// ErrNotFound reports an unknown snapshot or Work Item.
	ErrNotFound = errors.New("not found")
	// ErrExists reports a Work Item that already exists.
	ErrExists = errors.New("already exists")
	// ErrStale reports a Save from a revision that is no longer stored.
	ErrStale = errors.New("stale revision")
	// ErrInvalid reports a value or a change that breaks an invariant.
	ErrInvalid = errors.New("invalid")
	// ErrOutcomeUnknown reports a write whose commit outcome is unknown: it
	// may or may not have been stored. A durable binding wraps it when, for
	// example, the connection is lost during COMMIT; the caller must read the
	// stored state again before it treats the write as failed.
	ErrOutcomeUnknown = errors.New("write outcome unknown")
)

// Repositories are the coordinator's persistence ports. They share one
// store: an Attempt may only name a Definition snapshot that Snapshots holds,
// WorkItems finds the waits that an answer in Collaboration ended and appends
// to Conversation what a change of a Work Item records there, and
// StartedWorkItems reads the links of the Work Items that a Dispatcher started
// to their Source Work Items (M7-Q22).
type Repositories struct {
	Snapshots        DefinitionSnapshots
	WorkItems        WorkItems
	Collaboration    Collaboration
	StartedWorkItems StartedWorkItems
	Conversation     Conversation
	Mirroring        Mirroring
	Users            Users
	Installed        InstalledRepositories
	ModelCalls       ModelCalls
	// Changes tells of the writes to the Work Items through these ports.
	Changes *Changes
}

// DefinitionSnapshot is the content-addressed Definition snapshot of an
// Attempt (Q8): Hash is the lowercase hex SHA-256 of Canonical, a compact
// JSON object.
type DefinitionSnapshot struct {
	Hash      string
	Canonical []byte
}

// DefinitionSnapshots stores Definition snapshots by content.
type DefinitionSnapshots interface {
	// Put stores snapshot under its hash; storing the same content again
	// changes nothing. A hash that is not the content's, or content that is
	// no JSON object, is ErrInvalid. Stored content is immutable.
	Put(ctx context.Context, snapshot DefinitionSnapshot) error
	// Get returns the exact stored bytes, or ErrNotFound.
	Get(ctx context.Context, hash string) (DefinitionSnapshot, error)
}

// ValidateSnapshot checks that snapshot's hash addresses its content and
// that the content is a JSON object.
func ValidateSnapshot(snapshot DefinitionSnapshot) error {
	digest := sha256.Sum256(snapshot.Canonical)
	if snapshot.Hash != hex.EncodeToString(digest[:]) {
		return invalid("the snapshot hash is not the SHA-256 of its content")
	}
	if !jsonObject(snapshot.Canonical) {
		return invalid("the snapshot content is not a JSON object")
	}
	return nil
}

// WorkItem is the coordinator's aggregate of one Work Item and its Workflow:
// the Workflow it is bound to (Q9), its Attempts with their Definition
// snapshots (Q8) and activations (Q15), and its Participants (Q22). ID is its
// identity, which is random unless a Workflow created it (Creation); Number is the n of its reference W-<n> (WorkItemName),
// from one sequence of the installation, which the repository assigns when
// it creates the Work Item (UI-Q2). Repository is the one repository it
// belongs to (UI-Q3), and Issue its Linked Issue there, which belongs to no
// other Work Item (UI-Q15, Q27). Texts are the revisions of its title and
// description, the oldest first (UI-Q5). None of these ever changes, but
// the repository's name, which the latest creation in it sets. Revision is
// assigned by the repository.
//
// ChangeProposal is the integration's reference to the Work Item's one
// active Change Proposal (Q20), a JSON object the repository stores without
// interpreting; nil before the Work Item has one. Only its
// members head_ref, base_ref, and base_repository_id, the refs the
// Change Proposal was published with (decision D2), are checked: once
// recorded, they never change and are never dropped while the association
// keeps its pull_request_id; another Change Proposal records its own. Events are
// the events its Stages emitted, in emission order (plan section 3.4),
// Waits the waits of its activations for human answers, in the order they
// began (decision 0055), Effects its ordered effect queue (Q14), and
// Projection the job that projects its state on the integration (Q19).
//
// LastChecks is what the checks of a Change Proposal of the Work Item last came
// to (UI-Q23), and ChangeProposalEnd tells whether one was merged or closed
// (UI-Q22).
//
// Workflow is the Workflow that its latest Attempt runs, or "" before anybody
// started one (UI-Q29).
//
// Closed records that the Work Item's Issue is closed, which ended the Work
// Item (Q12): no Attempt of it is ACTIVE, and nothing starts one. Dormant
// records that the Issue was reopened after it was closed: the Work Item
// stays ended, with no ACTIVE Attempt, until a binding or a human trigger
// starts its next Attempt (plan section 3.10). A Work Item is never both; one that is
// neither is open.
type WorkItem struct {
	ID         string
	Number     int64
	Repository CodeRepository
	Issue      LinkedIssue
	Texts      []TextRevision
	Mirror     Mirror
	// IssueLabels are the labels that the Issue created for the Work Item gets
	// (UI-Q51), or nil. They never change.
	IssueLabels       []string
	Workflow          string
	Revision          int64
	Closed            bool
	Dormant           bool
	Attempts          []Attempt
	Participants      []Participant
	ChangeProposal    json.RawMessage
	LastChecks        LastChecks
	ChangeProposalEnd ChangeProposalEnd
	Events            []Event
	Waits             []Wait
	Effects           []Effect
	Projection        Projection
	// Entries are the entries that the next Create or Save appends to the
	// Work Item's conversation in the same write, beside the ones its change
	// gives (EntriesOf). A stored Work Item never carries any.
	Entries []Entry
	// DeclaredAt is the coordinator's time of the declarations that the next
	// Save records, which their entries get (EntriesOf) and which is required
	// for them. A stored Work Item never carries any.
	DeclaredAt time.Time
}

// LastChecks is what an evaluation of the checks of a Change Proposal came to:
// Outcome is one of ChecksOutcomes, also when the Stage defines no outcome for
// it, and ChangeProposal the reference of that Change Proposal, which a later
// one may have replaced since. The zero value is that none has ended.
type LastChecks struct {
	Outcome        string
	ChangeProposal json.RawMessage
}

// ChangeProposalEnd tells that a Change Proposal of the Work Item was merged or
// closed on the Code Host: State is one of ChangeProposalEnds, and ChangeProposal
// the reference of that Change Proposal, which a later one may have replaced
// since. The zero value is that no end is known, or that it was reopened.
type ChangeProposalEnd struct {
	State          string
	ChangeProposal json.RawMessage
}

// ChangeProposalEnds are the ends of a Change Proposal.
var ChangeProposalEnds = []string{ChangeProposalMerged, "closed"}

// ChangeProposalMerged is the end after which nothing works on the Work Item again.
const ChangeProposalMerged = "merged"

// AttemptState is the lifecycle state of an Attempt.
type AttemptState string

const (
	AttemptActive    AttemptState = "ACTIVE"
	AttemptCompleted AttemptState = "COMPLETED"
	// AttemptHumanHandoff is an Attempt that stopped for a human (Q12): no
	// Stage activates in it any more, and it is final like COMPLETED. V5
	// resumes the interrupted activation in a new Attempt.
	AttemptHumanHandoff AttemptState = "HUMAN_HANDOFF"
	// AttemptCancelled is an Attempt that the closure of its Issue ended
	// while it was ACTIVE (Q12): no Stage activates in it any more, it
	// records no Handoff, and it is final like COMPLETED.
	AttemptCancelled AttemptState = "CANCELLED"
)

// Attempt is one run of the Workflow on the Work Item, pinned to the
// Definition snapshot it started with.
type Attempt struct {
	Number       int
	Definition   string // the snapshot hash
	SourceCommit string
	State        AttemptState
	Activations  []Activation
	// Started is when the Attempt started, stored to the microsecond, or zero
	// when it was not recorded. It never changes.
	Started time.Time
	// Ended is when the Attempt was completed or cancelled, stored to the
	// microsecond, or zero for any other Attempt and when it was not recorded.
	// It never changes once the Attempt is final. Handoff.At tells the end of
	// one in Human Handoff.
	Ended time.Time
	// Handoff is why the Attempt moved to Human Handoff: set exactly when
	// State is HUMAN_HANDOFF, and never changed once recorded.
	Handoff *Handoff
	// StageRoles binds each agent Stage of the Attempt's Definition to the
	// Role of its Agent Profile at SourceCommit, recorded when the Attempt
	// starts from the Profiles the start reads anyway, so that a Human
	// Handoff of the Attempt is counted by Role without reading them again
	// (plan section 3.15, LL4). A Stage that runs no Turn has no Role. It
	// never changes.
	StageRoles map[string]role.ID
}

// final reports whether the Attempt reached a final state.
func (attempt Attempt) final() bool { return attempt.State != AttemptActive }

// HandoffCause classifies why an Attempt moved to Human Handoff. The causes
// of an activation that ended without an agent-declared outcome are kept
// apart, so that a deployment-owned infrastructure retry limit can precede
// the handoff of TURN_FAILED alone (V7).
type HandoffCause string

const (
	// HandoffLimitExhausted is a Stage whose activation budget per Attempt
	// was used up (Q11).
	HandoffLimitExhausted HandoffCause = "LIMIT_EXHAUSTED"
	// HandoffEffectFailed is an effect that failed for good (Q14).
	HandoffEffectFailed HandoffCause = "EFFECT_FAILED"
	// HandoffNoOutcome is a Turn that completed without an accepted
	// declaration.
	HandoffNoOutcome HandoffCause = "NO_OUTCOME"
	// HandoffStepBudgetExhausted is a Turn that its step budget stopped
	// before it declared; it is never retried.
	HandoffStepBudgetExhausted HandoffCause = "STEP_BUDGET_EXHAUSTED"
	// HandoffPromptFailed is a Turn whose prompt ended in failure, such as a
	// refused or aborted prompt or an output limit.
	HandoffPromptFailed HandoffCause = "PROMPT_FAILED"
	// HandoffTurnFailed is a Turn that failed in the runtime, such as a
	// crash, a deadline, a failed launch, or a Turn that fenced recovery
	// stopped.
	HandoffTurnFailed HandoffCause = "TURN_FAILED"
	// HandoffMutationsUnreconciled is a Turn whose recovery could not
	// reconcile its mutations.
	HandoffMutationsUnreconciled HandoffCause = "MUTATIONS_UNRECONCILED"
	// HandoffBlocked is an agent that declared an outcome of kind blocked
	// (Q5): it cannot go on without a human, and its activation records the
	// outcome and its summary as the reason.
	HandoffBlocked HandoffCause = "BLOCKED"
	// HandoffChecksTimedOut hands off a github_checks activation whose
	// deadline passed when its Stage defines no timed_out outcome (Q10, Q12).
	HandoffChecksTimedOut HandoffCause = "CHECKS_TIMED_OUT"
	// HandoffChangeProposalChanged hands off a github_checks or github_merge
	// activation whose Change Proposal is no longer the one it started
	// evaluating: it was replaced, closed, merged, or moved to another base
	// repository, or its head or base branch changed (Q10, decision D1); or
	// a github_merge activation whose Change Proposal's head moved since the
	// Reviewer approved it, or that was merged at another head (M7-Q26).
	HandoffChangeProposalChanged HandoffCause = "CHANGE_PROPOSAL_CHANGED"
	// HandoffChecksUnreadable hands off a github_checks activation whose
	// checks the coordinator can never read: its Stage is missing from the
	// Attempt's Definition snapshot, or the Work Item's Change
	// Proposal reference does not decode (Q10). An evaluated activation of
	// any kind, github_merge included, whose Stage is missing from the
	// snapshot hands off with it.
	HandoffChecksUnreadable HandoffCause = "CHECKS_UNREADABLE"
	// HandoffMergeRefused hands off a github_merge activation that cannot
	// merge the Change Proposal (M7-Q25, Q26): the Work Item has no
	// review_approved declaration whose head it would merge, or a later
	// review declaration of another kind superseded it, GitHub refused the
	// merge or denied the Developer App permission, the comparison of the
	// base branch with the approved head, or the branch policy of a base
	// that head is behind, can never be read, or the merge can never be
	// tried, because the Work Item's Change Proposal reference
	// does not decode. A Stage missing from the Attempt's Definition
	// snapshot hands off with CHECKS_UNREADABLE, as for github_checks.
	HandoffMergeRefused HandoffCause = "MERGE_REFUSED"
	// HandoffMergeTimedOut hands off a github_merge activation whose
	// deadline passed before it could merge or decide a conflict (M7-Q26).
	HandoffMergeTimedOut HandoffCause = "MERGE_TIMED_OUT"
	// HandoffPublishRefused hands off a repository_publish activation that
	// cannot publish its plan into a Side Pull Request (M7-Q43, Q54): the
	// Work Item holds no plan to publish, a placeholder of its path or
	// message has no value, its path or message is invalid, GitHub refused
	// the branch, the commit, the Pull Request, the comment that links it on
	// the Issue, or the merge, the required checks failed, the Side Pull
	// Request conflicts, or it was closed, or changed by someone else,
	// before the Stage published the plan through it.
	HandoffPublishRefused HandoffCause = "PUBLISH_REFUSED"
	// HandoffPublishTimedOut hands off a repository_publish activation whose
	// deadline passed before it could publish its plan, or, with merge,
	// before the required checks and the mergeability let it merge (M7-Q54).
	HandoffPublishTimedOut HandoffCause = "PUBLISH_TIMED_OUT"
)

// handoffCauses are the causes, each as a person reads it.
var handoffCauses = map[HandoffCause]string{
	HandoffLimitExhausted:        "A Stage ran as often as its limit allows.",
	HandoffEffectFailed:          "An action of the Workflow failed for good.",
	HandoffNoOutcome:             "The agent ended its work without declaring an outcome.",
	HandoffStepBudgetExhausted:   "The agent used up its steps before it declared an outcome.",
	HandoffPromptFailed:          "The prompt of the agent failed or reached a limit.",
	HandoffTurnFailed:            "The run of the agent failed.",
	HandoffMutationsUnreconciled: "Omnigrex cannot tell which changes of the agent took effect.",
	HandoffBlocked:               "The agent is blocked and needs a person.",
	HandoffChecksTimedOut:        "The checks did not finish in time.",
	HandoffChangeProposalChanged: "The Change Proposal was changed, closed, or merged meanwhile.",
	HandoffChecksUnreadable:      "Omnigrex cannot read the checks.",
	HandoffMergeRefused:          "The Change Proposal cannot be merged.",
	HandoffMergeTimedOut:         "The Change Proposal could not be merged in time.",
	HandoffPublishRefused:        "The plan cannot be published.",
	HandoffPublishTimedOut:       "The plan could not be published in time.",
}

// Explained is the cause as a person reads it.
func (cause HandoffCause) Explained() string { return handoffCauses[cause] }

// MaxHandoffDetail bounds a Handoff's Detail, in characters.
const MaxHandoffDetail = 4000

// Handoff is the record of a Human Handoff. Activation names the activation
// of the Attempt whose ending, emitted event, or effect caused it; Event,
// for LIMIT_EXHAUSTED only, the event whose activation the budget refused;
// and Effect, for EFFECT_FAILED only, the FAILED effect. Detail is a
// bounded, human-readable explanation.
//
// Stage, for LIMIT_EXHAUSTED only, is the Stage whose activation the budget
// refused, which a resume restarts (V5); a resume of any other cause
// restarts the Stage of the named activation.
//
// Interrupted is the activation the handoff interrupted: the one ACTIVE, or
// else the first PENDING, when the Attempt handed off, or the activation
// whose Turn ended without an outcome or declared blocked (V7 r3 P3); ""
// when none was (V5 r1 D4).
// Occurrence is the trigger occurrence whose request the budget refused,
// for a LIMIT_EXHAUSTED handoff that a human trigger caused, so that the
// occurrence is known to be processed (V5 r1 D3).
//
// TriggerInput, for that handoff when no activation was active, is the
// provider's record of what the refused trigger supplied to the Stage's
// inputs (Q17), such as a command's text: the refused request is the one
// that a resume of the refused Stage restarts, with its own inputs (Q11).
// It is "" otherwise. It holds the provider's bytes as they are, in a
// string, so a Handoff record stays comparable and immutable.
type Handoff struct {
	Cause                     HandoffCause
	Activation, Event, Effect string
	Detail                    string
	Stage                     string
	Interrupted               string
	Occurrence                string
	TriggerInput              string
	// At is when the Attempt moved to Human Handoff, or zero when it was not
	// recorded.
	At time.Time
}

// sameHandoff reports whether two Handoff records are equal.
func sameHandoff(left, right Handoff) bool {
	at := left.At.Equal(right.At)
	left.At, right.At = time.Time{}, time.Time{}
	return at && left == right
}

// ActivationState is the lifecycle state of an activation.
type ActivationState string

const (
	// ActivationPending is an activation that waits for the Work Item's
	// active activation to end before it starts.
	ActivationPending ActivationState = "PENDING"
	ActivationActive  ActivationState = "ACTIVE"
	ActivationEnded   ActivationState = "ENDED"
)

// Activation is one activation of a Stage by a trigger. An agent Stage's
// activation runs Turns of its Participant, one at a time: TurnRequestID is
// its current Turn request, at first its own ID. A Turn request that failed
// for an infrastructure cause may be retried in the same activation, by the
// request RetryRequest names (Q11); a retry continues the wait or the
// continuation of the request it retries. A Turn that declares an
// outcome which waits for a human answer ends without ending the activation
// (decision 0055): its declaration moves to a Wait, and the answer that ends
// the wait continues the activation with its next Turn request. An
// activation is PENDING, ACTIVE, and ENDED in that order; it may end
// without having been active when its Attempt completes first.
//
// Outcome is the outcome the Turn declared, recorded with its declaration:
// OutcomeHead, the Change Proposal head the outcome's evidence verified, if
// its kind names one; OutcomeSummary, the declared bounded summary as
// written; RedactedOutcomeSummary, its copy without the deployment's
// credentials, which the core computed when it accepted the declaration and
// which is all it logs or passes on by default (LL3), recorded only when it
// differs from the summary (Redacted); OutcomeOutput, the declared Stage
// output as written, "" for none (M6-Q5), with RedactedOutcomeOutput, its
// redacted copy, recorded as the summary's is; PlanRevision, the number of
// the plan revision that a declaration of a revisioned kind such as
// plan_published is in its Work Item, counted from 1 (P1, P2, and so on),
// with InvestigatedCommit, the default-branch commit its Turn investigated
// (M6-Q6), both zero for any other declaration; and OutcomeOperation, the
// complete_stage operation that declared it. The declaration details are
// empty without an Outcome, the summary and the operation are required with
// one, and a recorded declaration never changes but by moving, unchanged,
// to the Wait it began. The activation ends after
// a Turn that does not wait, with the declaration or without one.
//
// Capabilities is the tool grant of the activation's Turn requests, frozen
// from the Role Policy before its first Turn request is first submitted, so
// that every submission of every Turn request of the activation, its
// continuations included, requests the same grant; nil until then, and
// never changed once recorded.
//
// Settling records that the activation's Turn ended without a declared
// outcome and that its result is being settled, which ends the activation
// (D8): from then on no human input is queued for it, because its agent will
// not read it. It is recorded on an ACTIVE activation without a
// declaration and never cleared.
//
// Revision is the revision reference the activation's trigger carried, such
// as the Change Proposal head a review was submitted on, a push updated, or
// an emitting outcome verified, or "" when it carried none. It is recorded
// when the activation is requested and never changes; at dequeue, an
// activation whose revision is no longer the Change Proposal's head is
// dropped (Q15). Occurrence is the identity of the human trigger occurrence
// that requested the activation, such as its webhook delivery, or "" for an
// emitted event; it is unique in the Work Item, so an occurrence delivered
// again requests nothing more, and it never changes.
//
// Head is the Change Proposal head the activation's current Turn request
// works on, frozen with the request's first submission (HeadRequest) from
// the Work Item's associated Change Proposal: the activation's Revision for
// its first request when the request carries one, and otherwise the Change
// Proposal's head then. Without an association it is the head of the Pull
// Request that the request adopted, and "" when it adopted none (V5 r3 N3,
// r4 K2). It changes only with HeadRequest, to the activation's current
// request (V5 r1 D6).
//
// Stopping marks an activation that a Human Handoff, or the closure of its
// Issue, ended while its Turn
// was unfinished: the Turn is being stopped, and the mark is cleared once
// its result is consumed (V5 r1 D5). Only an ENDED activation stops.
//
// Dropped records why a queued activation ended without having been
// active, or "" when it was not dropped: an older queued request of its
// Stage superseded it, or its revision was stale at dequeue (Q15). Only an
// ENDED activation that was never active, with no Turn grant, no
// declaration, and not settling, is dropped, and Dropped never changes once
// recorded.
type Activation struct {
	ID, Stage, Trigger string
	State              ActivationState
	Participant        string
	TurnRequestID      string
	Outcome            string
	OutcomeHead        string
	OutcomeSummary     string
	// RedactedOutcomeSummary is OutcomeSummary without the deployment's
	// credentials (LL3), or "" when the summary holds none.
	RedactedOutcomeSummary string
	OutcomeOutput          string
	// RedactedOutcomeOutput is OutcomeOutput without the deployment's
	// credentials (LL3), or "" when the output holds none.
	RedactedOutcomeOutput string
	PlanRevision          int
	InvestigatedCommit    string
	// PublishedRevision is the number of the Work Item's own plan revision
	// that the decided outcome of a Stage publishing it, a repository_publish
	// Stage with document: plan, published (M7-Q68); 0 for any other
	// activation. It is recorded with the outcome and never changes.
	PublishedRevision int
	OutcomeOperation  string
	Capabilities      []string
	// Checks is the evaluation state of a github_checks activation, nil for
	// an activation of an agent Stage. Such an activation runs no Turn: it
	// has no Participant, no Turn request, and no Turn grant (Q15, Q22).
	Checks      *ChecksEvaluation
	Settling    bool
	Revision    string
	Head        string
	HeadRequest string
	Stopping    bool
	Occurrence  string
	Dropped     DropReason
	// Started is when the activation became active, stored to the microsecond,
	// or zero for one that never was and when it was not recorded. It never
	// changes once the activation was active.
	Started time.Time
	// Ended is when the activation ended, stored to the microsecond, or
	// zero while it has not ended or when its end was not recorded. It
	// never changes once the activation ended.
	Ended time.Time
	// TriggerInput is the provider's opaque record of what the human
	// trigger occurrence that requested the activation supplies to its
	// Stage's inputs (integration.Trigger.Input), such as the text after a
	// command's line, or nil for none (Q17). It is recorded with the
	// request, stored byte for byte, and never changes; the core never
	// interprets it.
	TriggerInput json.RawMessage
	// OnChangeProposal records that the human trigger occurrence that
	// requested the activation was made on the Work Item's Change Proposal
	// instead of its subject (Q16), such as a label added to it, so its
	// consumption acts there. It is recorded with the request and never
	// changes.
	OnChangeProposal bool
}

// ChecksEvaluation is the state of a github_checks activation (Q10): the
// Change Proposal head it evaluates, or the head its provider read; when
// the evaluation of that head started, which anchors the registration grace
// and restarts when the head, or what the provider evaluates of it, moves;
// the activation's absolute deadline, kept when the head moves; when the
// next read of the checks is due; and until when a poll in progress holds
// its claim. Started is never after Deadline, and the evaluation of an
// ended activation never changes.
//
// State is the provider's opaque evaluation state, such as the GitHub
// provider's verified base and test merge commits and frozen required
// checks: nil before the provider recorded one, and stored byte for byte.
// The provider's rules for it are the provider's; the core never interprets
// it.
//
// ProviderHead marks an evaluation of a head that its provider reads once
// the activation has started, instead of the Change Proposal head that its
// trigger carried, such as a github_checks Stage's on the default branch
// (M7-Q66), a repository_publish Stage's, which records the head it pushed
// (M7-Q43), or a github_merge Stage's that a trigger without a Change
// Proposal head started (M7-Q25): its Head is "" until the provider read
// it, and never changes once read.
type ChecksEvaluation struct {
	Head                                      string
	Started, Deadline, NextPoll, ClaimedUntil time.Time
	State                                     json.RawMessage
	ProviderHead                              bool
}

// PollDue reports whether the checks of an evaluation are due for a read at
// now: its next poll is due and no poll holds its claim.
func (checks ChecksEvaluation) PollDue(now time.Time) bool {
	return !checks.NextPoll.After(now) && !checks.ClaimedUntil.After(now)
}

// DropReason is why a queued activation ended without having been active.
type DropReason string

const (
	// DropSuperseded drops a queued activation for which a newer request
	// of the same Stage was queued (Q15).
	DropSuperseded DropReason = "SUPERSEDED"
	// DropStaleRevision drops a queued activation whose revision was no
	// longer the Change Proposal's head when it was dequeued (Q15).
	DropStaleRevision DropReason = "STALE_REVISION"
)

// Wait is one wait of an activation for a human answer (decision 0055): the
// Turn request whose declaration began it, the Agent Turn that executed that
// request, and the declaration, as the activation recorded it, with the
// redacted copy of its summary, "" when it held no credential (LL3), and its
// Stage output with its redacted copy, "" for none (M6-Q5).
// Continuation is the activation's next Turn request, which an accepted answer started
// with Answers, the human inputs delivered to it; "" while the activation
// still waits. Closed records that the wait ended without a continuation,
// because its activation ended when its Attempt moved to Human Handoff
// (Q12). A Wait is append-only: it changes only once, when its continuation
// starts or it is closed.
type Wait struct {
	Activation                  string
	TurnRequestID, AgentTurn    string
	Outcome, Summary, Operation string
	RedactedSummary             string
	Output, RedactedOutput      string
	Continuation                string
	Answers                     []Answer
	Closed                      bool
	// Began is when the wait began, stored to the microsecond, or zero when
	// it was not recorded. It never changes.
	Began time.Time
}

// Answer is one accepted human input that ended a wait: its short reference
// (decision 0062, such as A1) and the integration's identity of its source,
// such as the Issue comment's ID.
type Answer struct{ Reference, Source string }

// Open reports whether the activation still waits for the answer.
func (wait Wait) Open() bool { return wait.Continuation == "" && !wait.Closed }

// Waiting returns the open wait of an activation, if it waits.
func (item WorkItem) Waiting(activation string) (Wait, bool) {
	index := slices.IndexFunc(item.Waits, func(wait Wait) bool { return wait.Activation == activation && wait.Open() })
	if index < 0 {
		return Wait{}, false
	}
	return item.Waits[index], true
}

// latestWait returns the latest wait of an activation, if it ever waited.
func (item WorkItem) latestWait(activation string) (Wait, bool) {
	for index := len(item.Waits) - 1; index >= 0; index-- {
		if item.Waits[index].Activation == activation {
			return item.Waits[index], true
		}
	}
	return Wait{}, false
}

// Participant is a Participant of the Work Item's Workflow for an Agent
// Profile, with its Agent Session (Q22). A Profile has one current
// Participant: one that is neither Retired nor Superseded. Retired records
// that the platform collected the Participant's retained state while the
// Work Item was in Human Handoff or COMPLETED, so its Agent Session can
// never run again; a resume gives the Profile a new Participant with a
// fresh Agent Session (V5). Superseded records that the Participant no
// longer runs its Profile although the platform may still hold its state:
// the Work Item was bound to another Workflow, or the Profile's runtime
// binding changed (decision 0082). RuntimeBinding is the digest of the
// runtime binding that the Participant's first Turn submission bound it to
// (runtime, model, and repository environment), "" before then. Retiring,
// superseding, and recording the runtime binding once are the only changes
// a Participant ever has.
type Participant struct {
	ID, Profile, SessionID string
	RuntimeBinding         string
	Retired, Superseded    bool
}

// Current reports whether the Participant runs its Agent Profile: it is
// neither retired nor superseded.
func (participant Participant) Current() bool { return !participant.Retired && !participant.Superseded }

// Refusal is why an emitted event activated no Stage although a Stage
// subscribes to it.
type Refusal string

const (
	// RefusalBudgetExhausted refuses an activation of a Stage that used up
	// its activation budget in the Attempt (Q11); the Attempt moves to
	// Human Handoff unless the Stage's on_limit_exhausted routes it (M7-Q39).
	RefusalBudgetExhausted Refusal = "BUDGET_EXHAUSTED"
	// RefusalAttemptCompleted refuses the activation by an event that the
	// outcome which completed its Attempt emitted.
	RefusalAttemptCompleted Refusal = "ATTEMPT_COMPLETED"
	// RefusalAttemptInactive refuses the activation by an event that a
	// Started Work Item sent to its Source Work Item while the source's
	// latest Attempt was not active: in Human Handoff, completed, completing,
	// or cancelled (M7-Q24, Q36). The event is recorded and starts nothing.
	RefusalAttemptInactive Refusal = "ATTEMPT_INACTIVE"
)

// Event is one event emitted by an omnigrex_event action (plan section
// 3.4), committed with the change that emitted it. ID is its deduplication
// identity, derived from the action that emitted it; SourceActivation and
// SourceStage are its provenance; Revision is the Change Proposal head that
// the emitting outcome verified, if any; and Payload, a JSON object, is its
// payload. Activation is the activation it created, or "" when no Stage
// subscribes to it or its activation was refused, for the recorded Refusal.
// Occurrence is the human trigger occurrence whose budget refusal the event
// routed to its handling Stage (M7-Q39), such as its webhook delivery, or
// "" for any other event; it is unique in the Work Item among events and
// activations, so an occurrence delivered again requests nothing more.
//
// ToSource marks an event that the Work Item sends to its Source Work Item
// (M7-Q24): an omnigrex_event action with to: source, or the built-in
// work_item.closed (M7-Q78). It activates nothing in its own Work Item; an
// effect of its own delivers it (exactly once, by its ID). Sender is the
// Started Work Item that sent the event to this Work Item, its Source Work
// Item, or "" for an event of this Work Item: such an event names no source
// activation of this Work Item, and its SourceStage is the sender's Stage,
// or "" when the sender has none, such as a Started Work Item that was never
// bound. The payload of a received event names the sender.
type Event struct {
	ID               string
	Attempt          int
	Name             string
	SourceActivation string
	SourceStage      string
	Revision         string
	Payload          json.RawMessage
	Activation       string
	Refusal          Refusal
	Occurrence       string
	ToSource         bool
	Sender           string
}

// EffectState is the state of one effect.
type EffectState string

const (
	// EffectPending is an effect that has not taken effect yet.
	EffectPending EffectState = "PENDING"
	// EffectDone is an effect that took effect.
	EffectDone EffectState = "DONE"
	// EffectFailed is an effect whose bounded retries were exhausted, or
	// whose failure is permanent. While its Attempt is active, no later
	// effect runs until the Attempt moves to Human Handoff for it; once its
	// Attempt is final, the escalation already happened, so it blocks
	// nothing and keeps its record (Q14).
	EffectFailed EffectState = "FAILED"
	// EffectSkipped is an effect that never ran because its Attempt moved
	// to Human Handoff after an earlier effect FAILED: the handoff ends the
	// effects queued after the FAILED one SKIPPED, so that the handoff's
	// own effects, queued after them, run (Q12, Q14). So is a Turn
	// submission that submitted nothing, because its activation ended first.
	EffectSkipped EffectState = "SKIPPED"
)

// Effect is one durable effect job of the Work Item's ordered queue (Q14):
// an action of an outcome or hook, or a step of the coordinator such as a
// Turn submission. ID is its deterministic idempotency key. Kind and Value
// say what it does; Attempt and Activation, which part of the Workflow it
// belongs to. Effects run strictly in queue order, so an effect never takes
// effect before every earlier one ended, and never while an earlier effect
// FAILED in an active Attempt (Blocking); only the SKIPPED ones never take
// effect (EffectSkipped). Tries counts the claims of the effect; a claim holds
// until ClaimedUntil, and a retry is due at NotBefore. LastError is the cause of
// the latest failed try, and FinishedAt the time the effect ended DONE or
// FAILED; a SKIPPED effect has none. IgnoreFailure marks the effect of an action
// with ignore_failure: once FAILED it blocks nothing and hands nothing off,
// and its record stays (Q14). IncludeAgentOutput, IncludeHandoffCause, and
// Unredacted are the options of the action (definition.Action), which the
// effect passes to its provider with the action context, and Options the
// members of the action's kind (definition.Action.Options).
//
// A stop of a Turn (EffectKindStopTurn) is the one exception to the queue
// order: stops run in a lane of their own, ahead of the queue, so a Human
// Handoff's stop never waits behind an effect that is backing off (V5 r2
// E1), and the queue never waits behind a stop.
type Effect struct {
	ID            string
	Attempt       int
	Activation    string
	Kind          string
	Value         string
	IgnoreFailure bool
	State         EffectState
	Tries         int
	NotBefore     time.Time
	ClaimedUntil  time.Time
	LastError     string
	FinishedAt    time.Time
	// The options of the action, never changed once queued.
	IncludeAgentOutput, IncludeHandoffCause, Unredacted bool
	Options                                             string
	// OnChangeProposal marks an action on the Work Item's current Change
	// Proposal instead of its subject (plan section 3.8), and
	// ChangeProposal is the provider's opaque reference of that Change
	// Proposal, so every try acts on the same one. An action queued while the
	// Work Item had none has no reference until the action comes next, which
	// resolves it once. If there is none then either, or the Work Item has no
	// Linked Issue, the action is SKIPPED, never run, retried, or escalated.
	// Neither changes otherwise.
	OnChangeProposal bool
	ChangeProposal   json.RawMessage
}

// Projection is the Work Item's projection job (Q19). It projects the state
// of the Work Item's latest Attempt on the integration level-based, apart
// from the ordered effect queue, so a FAILED effect never keeps a Human
// Handoff from being shown (as label-only jobs bypass Stage effects,
// decision 0069). Every change of the projected state counts in Requested;
// Projected is the Requested that the latest successful projection began
// at, so the job is wanted while Requested is greater. Tries counts the
// claims since the latest request; a claim holds until ClaimedUntil, and a
// retry is due at NotBefore. Failed records that the latest request's
// bounded retries were exhausted, and LastError is the cause of its latest
// failed try; the next request clears both.
type Projection struct {
	Requested, Projected int64
	Tries                int
	NotBefore            time.Time
	ClaimedUntil         time.Time
	LastError            string
	Failed               bool
}

// Wanted reports whether a change of the projected state is not projected
// yet and its retries are not exhausted.
func (projection Projection) Wanted() bool {
	return projection.Requested > projection.Projected && !projection.Failed
}

// Due reports whether the projection job is wanted, its retry is due at
// now, and no claim holds it.
func (projection Projection) Due(now time.Time) bool {
	return projection.Wanted() && !projection.NotBefore.After(now) && !projection.ClaimedUntil.After(now)
}

// WorkItems stores Work Item aggregates under optimistic revisions.
type WorkItems interface {
	// Create stores a new Work Item at revision 1 under the next number of
	// the installation, linked to its Issue, and returns it. A Work Item
	// with the same ID, or one with the same Linked Issue, is ErrExists,
	// returned unchanged, so a second binding never replaces the first (Q9)
	// and an Issue belongs to one Work Item (UI-Q27).
	Create(ctx context.Context, item WorkItem) (WorkItem, error)
	// CreateFrom stores the Work Item of creation, its link, and the entry of
	// its source, all in one write or nothing (UI-Q31), and returns it with
	// true. A source that holds a link of the same key already, or a Work Item
	// of the same ID, is a repeated creation, also when both came at once: it
	// stores nothing and returns the first Work Item with false. A new link
	// over the creation's limit is ErrStartLimit, an unknown source ErrNotFound,
	// and one that the creation's Admit refuses its error.
	CreateFrom(ctx context.Context, creation Creation) (item WorkItem, created bool, err error)
	// Get returns the Work Item, or ErrNotFound.
	Get(ctx context.Context, id string) (WorkItem, error)
	// Linked returns the ID of the Work Item that the Issue of the identity
	// issue (LinkedIssue.ID) belongs to, or ErrNotFound.
	Linked(ctx context.Context, issue int64) (string, error)
	// Numbered returns the ID of the Work Item of number, or ErrNotFound.
	Numbered(ctx context.Context, number int64) (string, error)
	// WithChangeProposal returns the ID of the Work Item of the repository
	// of the identity repository whose ChangeProposal has every member of
	// the JSON object members, or ErrNotFound.
	WithChangeProposal(ctx context.Context, repository int64, members json.RawMessage) (string, error)
	// List returns the Work Items that filter leaves, the newest first.
	List(ctx context.Context, filter ListFilter) ([]ListedWorkItem, error)
	// Needs returns the needs of each of workItems, by their IDs, each with
	// those of one Work Item in the order of its conversation.
	Needs(ctx context.Context, workItems []string) (map[string][]Need, error)
	// Save stores item when its Revision is the stored revision and returns
	// it at the next revision; a stale revision is ErrStale and a change
	// that breaks an invariant of the aggregate is ErrInvalid. Linking an
	// Issue that belongs to another Work Item is ErrExists.
	Save(ctx context.Context, item WorkItem) (WorkItem, error)
	// SaveFenced is Save while fence, a live Turn execution's authority,
	// still holds, so an execution that lost its authority records nothing.
	// A binding re-checks the authority of fence.Authority() inside the
	// write's own transaction, against the execution platform's durable
	// authority state; as execution.AuthorityFence requires, a Validate
	// call before the write never stands in for that check. An authority
	// that no longer holds stores nothing, and its error, which wraps
	// execution.ErrAuthorityLost, is returned. A commit whose outcome is
	// unknown is ErrOutcomeUnknown, as for every write.
	SaveFenced(ctx context.Context, item WorkItem, fence execution.AuthorityFence) (WorkItem, error)
	// DueEffects returns, oldest first by DueAt and at most limit, the IDs
	// of the Work Items whose next effect or projection job is due at now
	// (DueAt). A next effect that FAILED, and so blocks the queue, is never
	// due. Work Items due at the same time come in the order in which the
	// binding first recorded their next due effect, the earlier of its two
	// lanes (NextDueEffect), and those without a due effect after them, so
	// the Work Items that one Dispatcher Turn started are admitted in the
	// order it started them (M7-Q20); ID order breaks a remaining tie.
	DueEffects(ctx context.Context, now time.Time, limit int) ([]string, error)
	// Answered returns, in ID order and at most limit, the IDs of the Work
	// Items one of whose activations is Resumable while Collaboration holds
	// pending human input for the activation's Participant, which ends
	// the wait.
	Answered(ctx context.Context, limit int) ([]string, error)
}

// EffectKindStopTurn is the kind of the effect that stops the unfinished
// Turn of an activation that a Human Handoff ended (V5 r1 D5). Stops run in
// their own lane, ahead of the queue (Effect).
const EffectKindStopTurn = "stop_turn"

// EffectKindSubmitTurn is the kind of the effect that submits the Turn
// request of an activation.
const EffectKindSubmitTurn = "submit_turn"

// EffectKindCompleteAttempt is the kind of the effect that completes the
// Attempt of an outcome that ends it, after the outcome's actions.
const EffectKindCompleteAttempt = "complete_attempt"

// EffectKindKeepOpen is the kind of the effect that keeps the subject of a Work
// Item open after the merge of the Change Proposal that its Attempt continues
// (integration.ActionKeepOpen). No evaluated Stage of the Attempt, which may
// merge it, is polled before that effect ended (ChecksDue).
const EffectKindKeepOpen = "keep_open"

// NextEffect returns the index of the first effect of the queue that has
// not ended, if any: the first PENDING effect, or a FAILED one that blocks
// the queue (Blocking). DONE and SKIPPED effects have ended, and so has a
// FAILED effect of a final Attempt. Stops are not part of the queue
// (NextStop).
func (item WorkItem) NextEffect() (int, bool) {
	index := slices.IndexFunc(item.Effects, func(effect Effect) bool {
		return effect.Kind != EffectKindStopTurn && (effect.State == EffectPending || item.Blocking(effect))
	})
	return index, index >= 0
}

// SubmissionInFlight reports whether a submission of the Turn of stop's
// activation is PENDING under a claim that holds at now, so the platform may
// still accept it (V5 r3 F1).
func (item WorkItem) SubmissionInFlight(stop Effect, now time.Time) bool {
	return slices.ContainsFunc(item.Effects, func(effect Effect) bool {
		return effect.Kind == EffectKindSubmitTurn && effect.Attempt == stop.Attempt && effect.Activation == stop.Activation &&
			effect.State == EffectPending && effect.ClaimedUntil.After(now)
	})
}

// NextStop returns the index of the first PENDING stop of the stop lane,
// if any.
func (item WorkItem) NextStop() (int, bool) {
	index := slices.IndexFunc(item.Effects, func(effect Effect) bool {
		return effect.Kind == EffectKindStopTurn && effect.State == EffectPending
	})
	return index, index >= 0
}

// NextDueEffect returns the index of the effect to run at now, if one is
// due: the next stop when it is due, and otherwise the queue's next effect
// when it is due. An effect is due when it is PENDING, its retry is due, and
// no claim holds it. A stop is also not due while a submission of its
// activation's Turn holds an unexpired claim, since the platform may accept
// that submission after the stop found nothing to cancel; it is due again
// once the claim ends, and before a submission that only backs off, whose
// retry checks that the activation is still ACTIVE (V5 r3 F1).
func (item WorkItem) NextDueEffect(now time.Time) (int, bool) {
	due := func(index int, found bool) bool {
		if !found {
			return false
		}
		effect := item.Effects[index]
		return effect.State == EffectPending && !effect.NotBefore.After(now) && !effect.ClaimedUntil.After(now)
	}
	if index, found := item.NextStop(); due(index, found) && !item.SubmissionInFlight(item.Effects[index], now) {
		return index, true
	}
	if index, found := item.NextEffect(); due(index, found) {
		return index, true
	}
	return -1, false
}

// EffectDue reports whether an effect of the Work Item is due at now
// (NextDueEffect).
func (item WorkItem) EffectDue(now time.Time) bool {
	_, found := item.NextDueEffect(now)
	return found
}

// ActiveAttempt returns the Work Item's active Attempt, the latest, if any.
func (item WorkItem) ActiveAttempt() (*Attempt, bool) {
	if len(item.Attempts) == 0 || item.Attempts[len(item.Attempts)-1].State != AttemptActive {
		return nil, false
	}
	return &item.Attempts[len(item.Attempts)-1], true
}

// HumanInputRoute is how the Work Item's ACTIVE Attempt admits human input
// into its collaboration (plan section 3.10, decisions 0055, 0062, and
// 0076, D3, D6, D8). A Work Item without an ACTIVE Attempt admits none, and
// ignores it silently, without a receipt, as a command by an actor without
// authority is (Q12).
//
// Running is the Participant of the Attempt's ACTIVE activation, "" between
// activations. Input for it, a steer, an answer to its round, or an
// amendment of its input, is queued only while that activation can still
// read it: it runs an agent, not the CI checks of a github_checks Stage,
// and it waits for human input, or its Stage, read from the Attempt's
// Definition, defines an outcome that waits for human input, it recorded no
// outcome but a waiting one, and its Turn did not end unsettled
// (Activation.Settling). Otherwise Refusal tells the human why nothing was
// queued, and a steer between activations is refused the same way, so no
// input dead-ends a Stage that cannot read it in a Human Handoff or is
// promised to a Turn that will not deliver it. Input for any other
// Participant is queued until that agent next runs on the Work Item
// (collaboration.Admission.Routed).
//
// RoundsRetired reports that the ACTIVE Attempt still has to retire the
// clarification rounds of the Work Item's earlier Attempts (an effect of
// kind EffectRetireRounds that has not taken effect): every round that
// exists then belongs to an earlier Attempt, because the Attempt's first
// Turn, which alone could ask a round of its own, is submitted only after
// the retirement in the ordered effect queue. An answer to any round is
// then refused as if the round were retired already
// (collaboration.Admission.RoundsRetired).
//
// Gone are the Participants that are not current, so they never run again
// (collaboration.Admission.Gone).
type HumanInputRoute struct {
	Running       string
	Refusal       string
	RoundsRetired bool
	Gone          []string
}

// EffectRetireRounds is the kind of the effect that retires the
// clarification rounds of a Work Item's earlier Attempts before the first
// Turn of its next Attempt (collaboration.State.Retire); human input
// admission reads whether it is still pending (HumanInputRoute).
const EffectRetireRounds = "retire_rounds"

// The refusals of human input that no running agent will read.
const (
	refusalBetweenActivations = "Not queued: no Stage is running on this Work Item right now, so no agent would read this. Please send it again once the next Stage starts."
	refusalCannotPause        = "Not queued: the current Stage cannot pause for human input, so its agent would finish without reading this. Please send it again once a Stage that can wait for input runs."
	refusalDeclared           = "Not queued: the current Stage already declared its outcome, so its agent will not read this. Please send it again once the next Stage starts."
	refusalSettling           = "Not queued: the current Stage's agent already ended its Turn and the Stage is finishing, so its agent will not read this. Please send it again once work resumes."
	refusalMerged             = "Not queued: the Change Proposal of the Work Item was merged, so no agent would read this. Further work needs a new Work Item."
	refusalWaitingForCI       = "Not queued: the current Stage waits for the CI checks of the Change Proposal and runs no agent, so no agent would read this. Please send it again once the next Stage starts."
)

// HumanInputRoute returns how the Work Item's ACTIVE Attempt admits human
// input, with restored the Definition of that Attempt. Without an ACTIVE
// activation, nothing runs.
func (item WorkItem) HumanInputRoute(restored definition.Definition) HumanInputRoute {
	route := item.humanInputRoute(restored)
	if item.ChangeProposalEnd.State != ChangeProposalMerged {
		return route
	}
	// Only an agent whose Turn runs reads anything now. The next Turn of any other
	// would hand the Attempt off, also of one that waits (UI-Q55).
	if route.Refusal != "" || slices.ContainsFunc(item.Waits, Wait.Open) {
		route.Refusal = refusalMerged
	}
	route.Gone = nil
	for _, participant := range item.Participants {
		if participant.ID != route.Running {
			route.Gone = append(route.Gone, participant.ID)
		}
	}
	return route
}

func (item WorkItem) humanInputRoute(restored definition.Definition) HumanInputRoute {
	var activations []Activation
	var gone []string
	for _, participant := range item.Participants {
		if !participant.Current() {
			gone = append(gone, participant.ID)
		}
	}
	retiring := false
	if attempt, active := item.ActiveAttempt(); active {
		activations = attempt.Activations
		retiring = slices.ContainsFunc(item.Effects, func(effect Effect) bool {
			return effect.Attempt == attempt.Number && effect.Kind == EffectRetireRounds && effect.State == EffectPending
		})
	}
	for _, activation := range activations {
		if activation.State != ActivationActive {
			continue
		}
		route := HumanInputRoute{Running: activation.Participant, RoundsRetired: retiring, Gone: gone}
		if _, waiting := item.Waiting(activation.ID); waiting {
			return route
		}
		stage, found := restored.Stage(activation.Stage)
		switch {
		case activation.Checks != nil:
			route.Refusal = refusalWaitingForCI
		case !found || !canPause(stage):
			route.Refusal = refusalCannotPause
		case activation.Outcome != "" && !slices.ContainsFunc(stage.Outcomes(), func(outcome definition.Outcome) bool {
			return outcome.Name == activation.Outcome && definition.KindWaits(outcome.Kind)
		}):
			route.Refusal = refusalDeclared
		case activation.Settling:
			route.Refusal = refusalSettling
		}
		return route
	}
	return HumanInputRoute{Refusal: refusalBetweenActivations, RoundsRetired: retiring, Gone: gone}
}

// CannotPause reports whether the ACTIVE activation of participant runs a
// Stage of restored, the Definition of the Work Item's ACTIVE Attempt, that
// defines no outcome that waits for human input, so it cannot ask a human
// (D8): its clarification request is rejected, and no round is recorded
// that no answer could continue. A Participant without an ACTIVE
// activation is not refused here; its fenced request is.
func (item WorkItem) CannotPause(restored definition.Definition, participant string) bool {
	attempt, active := item.ActiveAttempt()
	if !active {
		return false
	}
	for _, activation := range attempt.Activations {
		if activation.State == ActivationActive && activation.Participant == participant {
			stage, found := restored.Stage(activation.Stage)
			return !found || !canPause(stage)
		}
	}
	return false
}

// canPause reports whether stage defines an outcome that waits for human
// input.
func canPause(stage definition.Stage) bool {
	return slices.ContainsFunc(stage.Outcomes(), func(outcome definition.Outcome) bool { return definition.KindWaits(outcome.Kind) })
}

// Resumable reports whether the activation waits for a human answer in a
// way that human input can end: its wait is open, and it is an ACTIVE
// activation of the Work Item's ACTIVE Attempt.
func (item WorkItem) Resumable(activation Activation) bool {
	attempt, active := item.ActiveAttempt()
	if _, waiting := item.Waiting(activation.ID); !active || !waiting || activation.State != ActivationActive {
		return false
	}
	return slices.ContainsFunc(attempt.Activations, func(candidate Activation) bool { return candidate.ID == activation.ID })
}

// Participant returns the current Participant of an Agent Profile, if any.
func (item WorkItem) Participant(profile string) (Participant, bool) {
	index := slices.IndexFunc(item.Participants, func(participant Participant) bool { return participant.Profile == profile && participant.Current() })
	if index < 0 {
		return Participant{}, false
	}
	return item.Participants[index], true
}

// Blocking reports whether effect FAILED in an Attempt that is still
// active, so that no later effect runs until the Attempt moves to Human
// Handoff for it (Q14). A FAILED effect of a completed, handed-off, or
// cancelled Attempt blocks nothing: the escalation already happened, whether
// the effect caused it or failed after it, such as an outcome action queued
// before a handoff or a failing hook action. Neither does a FAILED effect
// whose failure is ignored (IgnoreFailure).
func (item WorkItem) Blocking(effect Effect) bool {
	return effect.State == EffectFailed && !effect.IgnoreFailure && effect.Attempt >= 1 && effect.Attempt <= len(item.Attempts) &&
		item.Attempts[effect.Attempt-1].State == AttemptActive
}

// HandedOff reports whether effect is the FAILED effect for which its
// Attempt moved to Human Handoff.
func (item WorkItem) HandedOff(effect Effect) bool {
	if effect.State != EffectFailed || effect.Attempt < 1 || effect.Attempt > len(item.Attempts) {
		return false
	}
	handoff := item.Attempts[effect.Attempt-1].Handoff
	return handoff != nil && handoff.Effect == effect.ID
}

// DueAt returns when the Work Item is due at now, the earliest of when its
// next effect, its projection job, and the next checks poll of its active
// activation are due, if any is (EffectDue, Projection.Due, ChecksDue).
func (item WorkItem) DueAt(now time.Time) (time.Time, bool) {
	var due []time.Time
	if index, found := item.NextDueEffect(now); found {
		due = append(due, item.Effects[index].NotBefore)
	}
	if item.Projection.Due(now) {
		due = append(due, item.Projection.NotBefore)
	}
	if checks, found := item.ChecksDue(now); found {
		due = append(due, checks.NextPoll)
	}
	if len(due) == 0 {
		return time.Time{}, false
	}
	return slices.MinFunc(due, time.Time.Compare), true
}

// ActiveChecks returns the active github_checks activation of the Work
// Item's active Attempt, if any.
func (item WorkItem) ActiveChecks() (*Activation, bool) {
	attempt, found := item.ActiveAttempt()
	if !found {
		return nil, false
	}
	for index := range attempt.Activations {
		if activation := &attempt.Activations[index]; activation.State == ActivationActive && activation.Checks != nil {
			return activation, true
		}
	}
	return nil, false
}

// ChecksDue returns the evaluation of the active github_checks activation of
// the Work Item's active Attempt when its poll is due at now. It is not due while
// the Attempt still has to keep the subject open (EffectKindKeepOpen), since the
// poll may merge the Change Proposal; the wait counts towards the deadline.
func (item WorkItem) ChecksDue(now time.Time) (ChecksEvaluation, bool) {
	activation, found := item.ActiveChecks()
	if !found || !activation.Checks.PollDue(now) || slices.ContainsFunc(item.Effects, func(effect Effect) bool {
		return effect.Kind == EffectKindKeepOpen && effect.State == EffectPending && effect.Attempt == len(item.Attempts)
	}) {
		return ChecksEvaluation{}, false
	}
	return *activation.Checks, true
}

// Clone returns a deep copy of item.
func (item WorkItem) Clone() WorkItem {
	item.Texts = slices.Clone(item.Texts)
	item.IssueLabels = slices.Clone(item.IssueLabels)
	item.Entries = slices.Clone(item.Entries)
	item.ChangeProposal = bytes.Clone(item.ChangeProposal)
	item.LastChecks.ChangeProposal = bytes.Clone(item.LastChecks.ChangeProposal)
	item.ChangeProposalEnd.ChangeProposal = bytes.Clone(item.ChangeProposalEnd.ChangeProposal)
	item.Events = slices.Clone(item.Events)
	for index := range item.Events {
		item.Events[index].Payload = bytes.Clone(item.Events[index].Payload)
	}
	item.Waits = slices.Clone(item.Waits)
	for index := range item.Waits {
		item.Waits[index].Answers = slices.Clone(item.Waits[index].Answers)
	}
	item.Effects = slices.Clone(item.Effects)
	for index := range item.Effects {
		item.Effects[index].ChangeProposal = bytes.Clone(item.Effects[index].ChangeProposal)
	}
	item.Attempts = slices.Clone(item.Attempts)
	for index := range item.Attempts {
		attempt := &item.Attempts[index]
		attempt.Activations = slices.Clone(attempt.Activations)
		for position := range attempt.Activations {
			activation := &attempt.Activations[position]
			activation.Capabilities = slices.Clone(activation.Capabilities)
			activation.TriggerInput = bytes.Clone(activation.TriggerInput)
			if activation.Checks != nil {
				checks := *activation.Checks
				checks.State = bytes.Clone(checks.State)
				activation.Checks = &checks
			}
		}
		if attempt.Handoff != nil {
			handoff := *attempt.Handoff
			attempt.Handoff = &handoff
		}
		attempt.StageRoles = maps.Clone(attempt.StageRoles)
	}
	item.Participants = slices.Clone(item.Participants)
	return item
}

// Validate checks that next is a valid aggregate and, when stored is not
// nil, a valid change of the stored aggregate. snapshotStored reports
// whether a Definition snapshot hash is stored. Every failure wraps
// ErrInvalid.
func Validate(stored *WorkItem, next WorkItem, snapshotStored func(hash string) bool) error {
	if next.ID == "" {
		return invalid("a Work Item needs an ID")
	}
	if next.Workflow == "" && len(next.Attempts) != 0 {
		return invalid("only a Work Item that nobody started has no Workflow")
	}
	if err := validateIdentity(stored, next); err != nil {
		return err
	}
	for _, entry := range next.Entries {
		if err := ValidateEntry(entry); err != nil {
			return err
		}
	}
	// Another Workflow starts on a Work Item without an ACTIVE Attempt
	// (UI-Q28), in the write that starts its Attempt.
	if stored != nil && next.Workflow != stored.Workflow {
		if _, active := stored.ActiveAttempt(); active || stored.Closed || len(next.Attempts) <= len(stored.Attempts) {
			return invalid("the Workflow of a Work Item changes only when its next Attempt starts, while none is active")
		}
	}
	if len(next.ChangeProposal) != 0 && !jsonObject(next.ChangeProposal) {
		return invalid("the Change Proposal association is not a JSON object")
	}
	if last := next.LastChecks; last.Outcome == "" && len(last.ChangeProposal) != 0 ||
		last.Outcome != "" && (!slices.Contains(ChecksOutcomes, last.Outcome) || !jsonObject(last.ChangeProposal)) {
		return invalid("the last checks have an outcome of checks and the Change Proposal that they were for, or neither")
	}
	if end := next.ChangeProposalEnd; end.State == "" && len(end.ChangeProposal) != 0 ||
		end.State != "" && (!slices.Contains(ChangeProposalEnds, end.State) || !jsonObject(end.ChangeProposal)) {
		return invalid("the end of a Change Proposal says merged or closed and which Change Proposal ended, or neither")
	}
	if next.Closed && next.Dormant {
		return invalid("a Work Item is closed or dormant, never both")
	}
	if _, active := next.ActiveAttempt(); active && (next.Closed || next.Dormant) {
		return invalid("a closed or dormant Work Item has no ACTIVE Attempt")
	}
	if stored != nil && !keepsChangeProposalRefs(stored.ChangeProposal, next.ChangeProposal) {
		return invalid("the recorded refs of the Change Proposal association never change")
	}
	if err := validateParticipants(stored, next); err != nil {
		return err
	}
	if err := validateAttempts(stored, next, snapshotStored); err != nil {
		return err
	}
	if err := validateEvents(stored, next); err != nil {
		return err
	}
	if err := validateWaits(stored, next); err != nil {
		return err
	}
	if err := validateHandoffs(next); err != nil {
		return err
	}
	if err := validateEffects(stored, next); err != nil {
		return err
	}
	return validateProjection(stored, next)
}

// validateIdentity checks what a Work Item is, which never changes once it
// is stored: its number, repository, the Linked Issue once it has one
// (UI-Q15), and the revisions of its texts, to which an edit only appends
// (UI-Q5); and what is known of its mirror.
func validateIdentity(stored *WorkItem, next WorkItem) error {
	if next.Repository.ID <= 0 || next.Repository.Owner == "" || next.Repository.Name == "" {
		return invalid("a Work Item belongs to one repository, with its ID, owner, and name")
	}
	if next.Issue != (LinkedIssue{}) && !next.Issue.valid() {
		return invalid("the Linked Issue of a Work Item has an ID and a number")
	}
	if len(next.Texts) == 0 {
		return invalid("a Work Item has a first revision of its title and description")
	}
	for _, text := range next.Texts {
		if text.Title == "" || !slices.Contains(personKinds, text.Author.Kind) || text.Author.Name == "" || text.At.IsZero() {
			return invalid("a revision of a title and description has a title, an author with a known kind and a name, and a time")
		}
	}
	if min(next.Mirror.Title.Revision, next.Mirror.Description.Revision) < 0 || max(next.Mirror.Title.Revision, next.Mirror.Description.Revision) > len(next.Texts) || next.Mirror.Changes < 0 {
		return invalid("the Linked Issue holds a recorded revision of the title and description, or none")
	}
	if (next.Mirror.NestWaits || len(next.IssueLabels) != 0) && !next.Mirror.Parent.valid() {
		return invalid("an Issue is nested, and has labels, only when the source has a Linked Issue")
	}
	if stored == nil {
		if next.Number != 0 {
			return invalid("the repository numbers a new Work Item")
		}
		return nil
	}
	if next.Mirror.Changes < stored.Mirror.Changes || !stored.Mirror.Asked.IsZero() && !next.Mirror.Asked.Equal(stored.Mirror.Asked) {
		return invalid("the changes to mirror only grow, and the time a new Issue was asked for never changes")
	}
	if next.Mirror.Parent != stored.Mirror.Parent || next.Mirror.NestWaits && !stored.Mirror.NestWaits || !slices.Equal(next.IssueLabels, stored.IssueLabels) {
		return invalid("the parent and the labels of the Issue of a Work Item never change, and it is nested once")
	}
	if next.Number != stored.Number || next.Repository.ID != stored.Repository.ID || stored.Issue != (LinkedIssue{}) && next.Issue != stored.Issue ||
		len(next.Texts) < len(stored.Texts) || !slices.EqualFunc(next.Texts[:len(stored.Texts)], stored.Texts, sameText) {
		return invalid("the number, repository, Linked Issue, and recorded texts of a Work Item never change")
	}
	return nil
}

func validateParticipants(stored *WorkItem, next WorkItem) error {
	ids, sessions, profiles := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, participant := range next.Participants {
		if participant.ID == "" || participant.Profile == "" || participant.SessionID == "" {
			return invalid("a Participant needs an ID, an Agent Profile, and an Agent Session")
		}
		if participant.RuntimeBinding != "" && !sha256Hex(participant.RuntimeBinding) {
			return invalid("a Participant's runtime binding is a lowercase hex SHA-256 digest")
		}
		if ids[participant.ID] || sessions[participant.SessionID] || participant.Current() && profiles[participant.Profile] {
			return invalid("Participant IDs and Agent Sessions are unique and each Agent Profile has one current Participant")
		}
		ids[participant.ID], sessions[participant.SessionID] = true, true
		if participant.Current() {
			profiles[participant.Profile] = true
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Participants) < len(stored.Participants) {
		return invalid("Participants are never removed")
	}
	for index, before := range stored.Participants {
		after := next.Participants[index]
		if after.ID != before.ID || after.Profile != before.Profile || after.SessionID != before.SessionID ||
			before.Retired && !after.Retired || before.Superseded && !after.Superseded ||
			before.RuntimeBinding != "" && after.RuntimeBinding != before.RuntimeBinding {
			return invalid("Participants and their Agent Sessions never change but by retiring, superseding, or recording their runtime binding once")
		}
	}
	return nil
}

func validateAttempts(stored *WorkItem, next WorkItem, snapshotStored func(hash string) bool) error {
	participants, current := map[string]bool{}, map[string]bool{}
	for _, participant := range next.Participants {
		participants[participant.ID], current[participant.ID] = true, participant.Current()
	}
	activationIDs, turnRequests, occurrences := map[string]bool{}, map[string]bool{}, map[string]bool{}
	planRevisions, published := map[int]bool{}, map[int]bool{}
	activeActivations := 0
	for index, attempt := range next.Attempts {
		if attempt.Number != index+1 {
			return invalid("Attempts are numbered 1, 2, ... in order")
		}
		switch attempt.State {
		case AttemptActive:
			if index != len(next.Attempts)-1 {
				return invalid("only the latest Attempt may be active")
			}
		case AttemptCompleted, AttemptHumanHandoff, AttemptCancelled:
		default:
			return invalid("unknown Attempt state")
		}
		if !attempt.Ended.IsZero() && attempt.State != AttemptCompleted && attempt.State != AttemptCancelled {
			return invalid("only a completed or cancelled Attempt records when it ended")
		}
		if (attempt.State == AttemptHumanHandoff) != (attempt.Handoff != nil) {
			return invalid("an Attempt in Human Handoff, and only one, records its Handoff")
		}
		for stage, bound := range attempt.StageRoles {
			if stage == "" || bound == "" {
				return invalid("an Attempt binds named Stages to named Roles")
			}
		}
		if attempt.Definition == "" || attempt.SourceCommit == "" || !snapshotStored(attempt.Definition) {
			return invalid("an Attempt names a stored Definition snapshot and its source commit")
		}
		for _, activation := range attempt.Activations {
			if activation.ID == "" || activation.Stage == "" || activation.Trigger == "" {
				return invalid("an activation needs an ID, a Stage, and a trigger")
			}
			if !activation.Started.IsZero() && (activation.State == ActivationPending || activation.Dropped != "") {
				return invalid("only an activation that was active records when it started")
			}
			if !activation.Ended.IsZero() && activation.State != ActivationEnded {
				return invalid("only an ended activation records when it ended")
			}
			if activationIDs[activation.ID] || activation.TurnRequestID != "" && turnRequests[activation.TurnRequestID] {
				return invalid("activation IDs and Turn request IDs are unique")
			}
			if wait, waiting := next.Waiting(activation.ID); waiting && (activation.State != ActivationActive || activation.Outcome != "" || activation.TurnRequestID != wait.TurnRequestID) {
				return invalid("a waiting activation is active with the Turn request that began the wait and no declaration")
			}
			if latest, waited := next.latestWait(activation.ID); waited && latest.Continuation != "" && RetriedRequest(activation.TurnRequestID) != latest.Continuation {
				return invalid("an activation whose wait ended runs the Turn request that continued it, or a retry of it")
			}
			if latest, waited := next.latestWait(activation.ID); waited && latest.Closed && (activation.State != ActivationEnded || activation.TurnRequestID != latest.TurnRequestID) {
				return invalid("an activation whose wait was closed ended with the Turn request that began the wait")
			}
			activationIDs[activation.ID] = true
			if activation.TurnRequestID != "" {
				turnRequests[activation.TurnRequestID] = true
			}
			if activation.Occurrence != "" {
				if occurrences[activation.Occurrence] {
					return invalid("a trigger occurrence requests at most one activation")
				}
				occurrences[activation.Occurrence] = true
			}
			if activation.Participant != "" && !participants[activation.Participant] {
				return invalid("an activation names a Participant of the Work Item")
			}
			if activation.State != ActivationEnded && activation.Participant != "" && !current[activation.Participant] {
				return invalid("a pending or active activation names a current Participant")
			}
			switch activation.Dropped {
			case "":
			case DropSuperseded, DropStaleRevision:
				if activation.State != ActivationEnded || activation.Capabilities != nil || activation.Outcome != "" || activation.Settling {
					return invalid("only an ended activation with no Turn grant, no declaration, and not settling is dropped")
				}
			default:
				return invalid("unknown drop reason")
			}
			if err := validateDeclaration(activation); err != nil {
				return err
			}
			if activation.PlanRevision != 0 {
				if planRevisions[activation.PlanRevision] {
					return invalid("plan revision numbers are unique in a Work Item")
				}
				planRevisions[activation.PlanRevision] = true
			}
			if activation.PublishedRevision != 0 {
				published[activation.PublishedRevision] = true
			}
			if activation.Stopping && (activation.State != ActivationEnded || activation.Capabilities == nil) {
				return invalid("only an ended activation with a Turn grant stops")
			}
			if err := validateChecks(activation); err != nil {
				return err
			}
			if activation.TriggerInput != nil && !json.Valid(activation.TriggerInput) {
				return invalid("an activation's trigger input is JSON")
			}
			if activation.OnChangeProposal && activation.Occurrence == "" {
				return invalid("only an activation that a trigger occurrence requested was requested on the Change Proposal")
			}
			if activation.Capabilities == nil && (activation.Head != "" || activation.HeadRequest != "") {
				return invalid("an activation records its head with its Turn grant")
			}
			if activation.Settling && (activation.State == ActivationPending || activation.Outcome != "") {
				return invalid("a settling activation was active and has no declaration")
			}
			switch activation.State {
			case ActivationActive, ActivationPending:
				if activation.State == ActivationActive {
					activeActivations++
				} else if activation.Outcome != "" || activation.Capabilities != nil {
					return invalid("a pending activation has no declaration and no Turn grant")
				}
				if attempt.final() {
					return invalid("a final Attempt has no active or pending activation")
				}
			case ActivationEnded:
			default:
				return invalid("unknown activation state")
			}
		}
	}
	if activeActivations > 1 {
		return invalid("a Work Item has at most one active activation")
	}
	for revision := range published {
		if !planRevisions[revision] {
			return invalid("a published plan revision is one of the Work Item's plan revisions")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Attempts) < len(stored.Attempts) {
		return invalid("Attempts are never removed")
	}
	for index, before := range stored.Attempts {
		if err := validateAttemptChange(before, next.Attempts[index], next.Waits); err != nil {
			return err
		}
	}
	return nil
}

func validateAttemptChange(before, after Attempt, waits []Wait) error {
	if after.Definition != before.Definition || after.SourceCommit != before.SourceCommit {
		return invalid("an Attempt never changes its Definition snapshot")
	}
	if !after.Started.Equal(before.Started) {
		return invalid("when an Attempt started never changes")
	}
	if !maps.Equal(after.StageRoles, before.StageRoles) {
		return invalid("an Attempt never changes the Roles of its Stages")
	}
	if before.final() && (after.State != before.State || !after.Ended.Equal(before.Ended)) {
		return invalid("a final Attempt keeps its state and when it ended")
	}
	if before.Handoff != nil && (after.Handoff == nil || !sameHandoff(*after.Handoff, *before.Handoff)) {
		return invalid("a recorded Handoff never changes")
	}
	if len(after.Activations) < len(before.Activations) {
		return invalid("activations are never removed")
	}
	if before.final() && len(after.Activations) != len(before.Activations) {
		return invalid("a final Attempt gets no new activation")
	}
	for index, previous := range before.Activations {
		current := after.Activations[index]
		if current.ID != previous.ID || current.Stage != previous.Stage || current.Trigger != previous.Trigger ||
			current.Revision != previous.Revision || current.Occurrence != previous.Occurrence || !sameState(current.TriggerInput, previous.TriggerInput) ||
			current.OnChangeProposal != previous.OnChangeProposal {
			return invalid("an activation's identity, revision, trigger occurrence, trigger input, and its target never change")
		}
		// An activation moves off a Participant that retired before any
		// of its Turns was submitted (V5 r1 D7), and on no other change.
		if current.Participant != previous.Participant &&
			(previous.State == ActivationEnded || previous.Capabilities != nil || current.Capabilities != nil) {
			return invalid("an activation's Participant changes only before its first Turn submission")
		}
		if current.Dropped != "" && previous.State != ActivationPending && current.Dropped != previous.Dropped {
			return invalid("only a pending activation, which was never active, is dropped")
		}
		if (current.Checks == nil) != (previous.Checks == nil) {
			return invalid("an activation's kind never changes")
		}
		if previous.Checks != nil && previous.State == ActivationActive && !current.Checks.Deadline.Equal(previous.Checks.Deadline) {
			return invalid("the deadline of an active checks activation never changes")
		}
		if previous.Checks != nil && (current.Checks.ProviderHead != previous.Checks.ProviderHead ||
			previous.Checks.ProviderHead && previous.Checks.Head != "" && current.Checks.Head != previous.Checks.Head) {
			return invalid("a checks evaluation never changes whether its provider reads its head, nor a head its provider read")
		}
		// Of the Turn that began it, a wait records the request and the
		// declaration, and its continuation the next request: only these
		// moves change them.
		began := slices.ContainsFunc(waits, func(wait Wait) bool {
			return wait.Activation == previous.ID && wait.TurnRequestID == previous.TurnRequestID &&
				waitDeclaration(wait) == declaration(previous)
		})
		continued := slices.ContainsFunc(waits, func(wait Wait) bool {
			return wait.Activation == previous.ID && wait.TurnRequestID == previous.TurnRequestID && wait.Continuation == current.TurnRequestID
		})
		retried := current.TurnRequestID == RetryRequest(previous.TurnRequestID) && previous.Outcome == "" && !previous.Settling
		if current.TurnRequestID != previous.TurnRequestID && !continued && !retried {
			return invalid("an activation's Turn request changes only to the continuation of its wait or to its retry")
		}
		if previous.State == ActivationEnded && (!sameActivation(current, previous) || current.Stopping && !previous.Stopping) {
			return invalid("an ended activation never changes but by finishing to stop")
		}
		if previous.Settling && !current.Settling {
			return invalid("a settling activation stays settling")
		}
		if previous.State == ActivationActive && current.State == ActivationPending {
			return invalid("an active activation never becomes pending again")
		}
		if previous.State == ActivationActive && !current.Started.Equal(previous.Started) {
			return invalid("when an activation started never changes")
		}
		if previous.Outcome != "" && declaration(current) != declaration(previous) && (current.Outcome != "" || !began) {
			return invalid("a recorded declaration never changes but by moving to the wait it began")
		}
		if previous.Capabilities != nil && !slices.Equal(current.Capabilities, previous.Capabilities) {
			return invalid("a recorded Turn grant never changes")
		}
		if (current.Head != previous.Head || current.HeadRequest != previous.HeadRequest) &&
			(previous.HeadRequest != "" && (current.HeadRequest == previous.HeadRequest || current.HeadRequest != current.TurnRequestID)) {
			return invalid("an activation's frozen head changes only with its Turn request")
		}
		if current.Stopping && !previous.Stopping && (previous.State != ActivationActive || current.State != ActivationEnded) {
			return invalid("only an active activation that ends starts stopping")
		}
	}
	return nil
}

// sameActivation reports whether two activations are equal.
func sameActivation(left, right Activation) bool {
	return left.ID == right.ID && left.Stage == right.Stage && left.Trigger == right.Trigger && left.State == right.State &&
		left.Participant == right.Participant && left.TurnRequestID == right.TurnRequestID && declaration(left) == declaration(right) &&
		(left.Capabilities == nil) == (right.Capabilities == nil) && slices.Equal(left.Capabilities, right.Capabilities) &&
		sameChecks(left.Checks, right.Checks) && left.Settling == right.Settling && left.Revision == right.Revision && left.Head == right.Head &&
		left.HeadRequest == right.HeadRequest && left.Occurrence == right.Occurrence && left.Dropped == right.Dropped &&
		sameState(left.TriggerInput, right.TriggerInput) && left.OnChangeProposal == right.OnChangeProposal &&
		left.Started.Equal(right.Started) && left.Ended.Equal(right.Ended)
}

// sameState reports whether two opaque provider states are equal, byte for
// byte: an empty state stays apart from none.
func sameState(left, right json.RawMessage) bool {
	return (left == nil) == (right == nil) && bytes.Equal(left, right)
}

func sameChecks(left, right *ChecksEvaluation) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Head == right.Head && left.ProviderHead == right.ProviderHead && sameState(left.State, right.State) &&
		left.Started.Equal(right.Started) && left.Deadline.Equal(right.Deadline) &&
		left.NextPoll.Equal(right.NextPoll) && left.ClaimedUntil.Equal(right.ClaimedUntil)
}

// validateChecks checks the evaluation state of a github_checks activation:
// it runs no Turn and so never settles, it evaluates a head from a start
// not after its deadline, and its provider state, if any, is JSON. Only an
// evaluation whose provider reads its head lacks one, until that read.
func validateChecks(activation Activation) error {
	checks := activation.Checks
	if checks == nil {
		return nil
	}
	if activation.Participant != "" || activation.TurnRequestID != "" || activation.Capabilities != nil || activation.Settling {
		return invalid("a github_checks activation has no Participant, no Turn request, no Turn grant, and never settles")
	}
	if checks.Head == "" && !checks.ProviderHead || checks.Started.IsZero() || checks.Deadline.IsZero() || checks.Started.After(checks.Deadline) {
		return invalid("a checks evaluation needs a head and a start not after its deadline")
	}
	if checks.State != nil && !json.Valid(checks.State) {
		return invalid("a checks evaluation's provider state is JSON")
	}
	return nil
}

// validateHandoffs checks the Handoff of every Attempt in Human Handoff: a
// known cause; an activation of the Attempt; for LIMIT_EXHAUSTED only,
// optionally the event of the Attempt whose activation the budget refused;
// for EFFECT_FAILED only, optionally the FAILED effect of the Attempt; and
// a bounded detail.
func validateHandoffs(next WorkItem) error {
	for _, attempt := range next.Attempts {
		handoff := attempt.Handoff
		if handoff == nil {
			continue
		}
		if handoff.Cause.Explained() == "" {
			return invalid("unknown Handoff cause")
		}
		if !slices.ContainsFunc(attempt.Activations, func(activation Activation) bool { return activation.ID == handoff.Activation }) {
			return invalid("a Handoff names an activation of its Attempt")
		}
		if handoff.Event != "" && (handoff.Cause != HandoffLimitExhausted || !slices.ContainsFunc(next.Events, func(event Event) bool {
			return event.ID == handoff.Event && event.Attempt == attempt.Number && event.Refusal == RefusalBudgetExhausted
		})) {
			return invalid("only the Handoff of an exhausted limit names an event: one of its Attempt that the budget refused")
		}
		if handoff.Effect != "" && (handoff.Cause != HandoffEffectFailed || !slices.ContainsFunc(next.Effects, func(effect Effect) bool {
			return effect.ID == handoff.Effect && effect.Attempt == attempt.Number && effect.State == EffectFailed
		})) {
			return invalid("only the Handoff of a failed effect names an effect: a FAILED one of its Attempt")
		}
		if handoff.Stage != "" && handoff.Cause != HandoffLimitExhausted {
			return invalid("only the Handoff of an exhausted limit names the refused Stage")
		}
		if handoff.Occurrence != "" && handoff.Cause != HandoffLimitExhausted {
			return invalid("only the Handoff of an exhausted limit records a refused trigger occurrence")
		}
		if handoff.TriggerInput != "" && (handoff.Occurrence == "" || handoff.Interrupted != "") {
			return invalid("only the Handoff of a refused human trigger, while no activation was active, records the refused trigger's input")
		}
		if handoff.TriggerInput != "" && !json.Valid([]byte(handoff.TriggerInput)) {
			return invalid("a Handoff's refused trigger input is JSON")
		}
		if handoff.Interrupted != "" && !slices.ContainsFunc(attempt.Activations, func(activation Activation) bool { return activation.ID == handoff.Interrupted }) {
			return invalid("a Handoff interrupts an activation of its Attempt")
		}
		if !utf8.ValidString(handoff.Detail) || utf8.RuneCountInString(handoff.Detail) > MaxHandoffDetail {
			return invalid("a Handoff detail is bounded UTF-8 text")
		}
	}
	return nil
}

// validateEvents checks that every event names an Attempt, has a unique ID,
// a name, and its provenance (its source activation and Stage, or for an
// event a Started Work Item sent, its sender), records a trigger occurrence
// that no other event or activation records, if any, and activated an
// activation of its Attempt or recorded why not, an event sent to the
// Source Work Item neither, and that events are append-only.
func validateEvents(stored *WorkItem, next WorkItem) error {
	ids, occurrences := map[string]bool{}, map[string]bool{}
	for _, attempt := range next.Attempts {
		for _, activation := range attempt.Activations {
			if activation.Occurrence != "" {
				occurrences[activation.Occurrence] = true
			}
		}
	}
	for _, event := range next.Events {
		if event.ID == "" || event.Name == "" || ids[event.ID] {
			return invalid("an event needs a unique ID and a name")
		}
		ids[event.ID] = true
		if event.Sender == "" && (event.SourceActivation == "" || event.SourceStage == "") {
			return invalid("an event of the Work Item needs its source activation and Stage")
		}
		if event.Sender != "" && (event.Sender == next.ID || event.SourceActivation != "" || event.ToSource || event.Occurrence != "" || event.Revision != "") {
			return invalid("an event that a Started Work Item sent names another Work Item as its sender, no source activation, no revision, and no trigger occurrence, and is not sent on")
		}
		if event.ToSource && (event.Activation != "" || event.Refusal != "" || event.Occurrence != "") {
			return invalid("an event sent to the Source Work Item activates nothing in its own Work Item")
		}
		if event.Occurrence != "" {
			if occurrences[event.Occurrence] {
				return invalid("a trigger occurrence requests at most one activation or routed event")
			}
			occurrences[event.Occurrence] = true
		}
		if event.Attempt < 1 || event.Attempt > len(next.Attempts) {
			return invalid("an event names an Attempt of the Work Item")
		}
		if len(event.Payload) != 0 && !jsonObject(event.Payload) {
			return invalid("an event payload is a JSON object")
		}
		switch event.Refusal {
		case "":
		case RefusalBudgetExhausted, RefusalAttemptCompleted, RefusalAttemptInactive:
			if event.Activation != "" {
				return invalid("a refused event activated nothing")
			}
			if event.Refusal == RefusalAttemptInactive && event.Sender == "" || event.Refusal == RefusalAttemptCompleted && event.Sender != "" {
				return invalid("only an event that a Started Work Item sent is refused for an inactive Attempt, and only an event of the Work Item for its completion")
			}
		default:
			return invalid("unknown event refusal")
		}
		if event.Activation != "" && !slices.ContainsFunc(next.Attempts[event.Attempt-1].Activations, func(activation Activation) bool { return activation.ID == event.Activation }) {
			return invalid("an event activates an activation of its Attempt")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Events) < len(stored.Events) {
		return invalid("events are never removed")
	}
	for index, before := range stored.Events {
		after := next.Events[index]
		if after.ID != before.ID || after.Attempt != before.Attempt || after.Name != before.Name || after.SourceActivation != before.SourceActivation ||
			after.SourceStage != before.SourceStage || after.Revision != before.Revision || !sameOptionalJSON(after.Payload, before.Payload) ||
			after.Activation != before.Activation || after.Refusal != before.Refusal || after.Occurrence != before.Occurrence ||
			after.ToSource != before.ToSource || after.Sender != before.Sender {
			return invalid("an emitted event never changes")
		}
	}
	return nil
}

// validateWaits checks the waits of the Work Item's activations: each names
// an activation of the Work Item and the Turn request and Agent Turn that
// began it with the declaration, whole; no two waits began in one Turn
// request, no two continued with one, and no wait continues with the
// request that began it, while a continuation may begin the activation's
// next wait; an activation waits once at a time; a closed wait has neither
// a continuation nor answers; and waits are append-only, each changing only
// once: when its continuation starts with the answers delivered to it, or
// when it is closed.
func validateWaits(stored *WorkItem, next WorkItem) error {
	activations := map[string]bool{}
	for _, attempt := range next.Attempts {
		for _, activation := range attempt.Activations {
			activations[activation.ID] = true
		}
	}
	began, continued, open := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, wait := range next.Waits {
		if !activations[wait.Activation] || wait.TurnRequestID == "" || wait.AgentTurn == "" || wait.Outcome == "" || wait.Summary == "" || wait.Operation == "" {
			return invalid("a wait names an activation of the Work Item and the Turn request, the Agent Turn, and the declaration that began it")
		}
		if began[wait.TurnRequestID] || wait.Continuation != "" && (continued[wait.Continuation] || wait.Continuation == wait.TurnRequestID) {
			return invalid("no two waits begin or continue in one Turn request, and no wait continues in the request that began it")
		}
		began[wait.TurnRequestID] = true
		if wait.Closed {
			if wait.Continuation != "" || len(wait.Answers) != 0 {
				return invalid("a closed wait has neither a continuation nor answers")
			}
			continue
		}
		if wait.Open() {
			if len(wait.Answers) != 0 || open[wait.Activation] {
				return invalid("an activation waits once at a time, and an open wait has no answers")
			}
			open[wait.Activation] = true
			continue
		}
		continued[wait.Continuation] = true
		if len(wait.Answers) == 0 || slices.ContainsFunc(wait.Answers, func(answer Answer) bool { return answer.Reference == "" || answer.Source == "" }) {
			return invalid("a continued wait records the answers delivered to its continuation")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Waits) < len(stored.Waits) {
		return invalid("waits are never removed")
	}
	for index, before := range stored.Waits {
		after := next.Waits[index]
		if after.Activation != before.Activation || after.TurnRequestID != before.TurnRequestID || after.AgentTurn != before.AgentTurn ||
			waitDeclaration(after) != waitDeclaration(before) || !after.Began.Equal(before.Began) {
			return invalid("a wait's Turn request, declaration, and beginning never change")
		}
		if !before.Open() && (after.Continuation != before.Continuation || !slices.Equal(after.Answers, before.Answers) || after.Closed != before.Closed) {
			return invalid("a continued or closed wait never changes")
		}
	}
	return nil
}

// validateEffects checks the effect queue: unique IDs, known states, strict
// order, so no effect ends after one that is PENDING or blocks the queue
// (Blocking), the effects SKIPPED only right after the FAILED effect of a
// Human Handoff, in an Attempt that the closure of its Issue cancelled, as a
// Turn submission whose activation ended before its turn in the order, or as an
// action on a Change Proposal that the Work Item did not have when it was
// queued, every other action on the Change Proposal with its reference, and
// append-only effects of which an ended one never changes. Stops keep the order
// of their own lane and are never SKIPPED (Effect).
func validateEffects(stored *WorkItem, next WorkItem) error {
	ids := map[string]bool{}
	// open is an earlier effect that has not ended or blocks the queue;
	// skippable, the run right after the FAILED effect of a Human Handoff.
	open, skippable, stopOpen := false, false, false
	for _, effect := range next.Effects {
		if effect.ID == "" || effect.Kind == "" || ids[effect.ID] {
			return invalid("an effect needs a unique ID and a kind")
		}
		ids[effect.ID] = true
		if effect.Attempt < 1 || effect.Attempt > len(next.Attempts) || effect.Tries < 0 {
			return invalid("an effect names an activation of an Attempt of the Work Item")
		}
		attempt := next.Attempts[effect.Attempt-1]
		index := slices.IndexFunc(attempt.Activations, func(activation Activation) bool { return activation.ID == effect.Activation })
		if index < 0 {
			return invalid("an effect names an activation of an Attempt of the Work Item")
		}
		if effect.Options != "" && !jsonObject(json.RawMessage(effect.Options)) {
			return invalid("an effect's options are a JSON object")
		}
		if len(effect.ChangeProposal) != 0 && (!effect.OnChangeProposal || !json.Valid(effect.ChangeProposal)) {
			return invalid("only an action on the Change Proposal names one, in JSON")
		}
		if effect.OnChangeProposal && len(effect.ChangeProposal) == 0 && effect.State == EffectDone {
			return invalid("an action on the Change Proposal that is DONE names the one it acted on")
		}
		if effect.Kind == EffectKindStopTurn {
			// The stop lane keeps its own order, and no stop is skipped.
			switch effect.State {
			case EffectDone, EffectFailed:
				if stopOpen {
					return invalid("a stop never ends before an earlier stop ended")
				}
			case EffectPending:
				stopOpen = true
			default:
				return invalid("a stop is PENDING, DONE, or FAILED")
			}
			continue
		}
		switch effect.State {
		case EffectSkipped:
			ended := effect.Kind == EffectKindSubmitTurn && attempt.Activations[index].State == ActivationEnded && !open
			if !skippable && !ended && attempt.State != AttemptCancelled && (!effect.OnChangeProposal || len(effect.ChangeProposal) != 0) {
				return invalid("only the effects right after the FAILED effect of a Human Handoff, of a cancelled Attempt, or on a missing Change Proposal, and the Turn submission of an ended activation are skipped")
			}
		case EffectDone, EffectFailed:
			if open {
				return invalid("an effect never ends before an earlier effect took effect")
			}
			open, skippable = next.Blocking(effect), next.HandedOff(effect)
		case EffectPending:
			open, skippable = true, false
		default:
			return invalid("unknown effect state")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Effects) < len(stored.Effects) {
		return invalid("effects are never removed")
	}
	for index, before := range stored.Effects {
		after := next.Effects[index]
		if after.ID != before.ID || after.Attempt != before.Attempt || after.Activation != before.Activation || after.Kind != before.Kind || after.Value != before.Value ||
			after.IgnoreFailure != before.IgnoreFailure || effectOptions(after) != effectOptions(before) || after.Options != before.Options ||
			!sameTarget(after, before) && (!after.OnChangeProposal || !before.OnChangeProposal || len(before.ChangeProposal) != 0) {
			return invalid("an effect's identity and order never change")
		}
		if before.State != EffectPending && !sameEffect(after, before) {
			return invalid("an ended effect never changes")
		}
		if after.Tries < before.Tries {
			return invalid("an effect's tries never decrease")
		}
	}
	return nil
}

// validateProjection checks the projection job: counts that are never
// negative, a Projected that never passes Requested, and counts that never
// decrease.
func validateProjection(stored *WorkItem, next WorkItem) error {
	projection := next.Projection
	if projection.Projected < 0 || projection.Requested < projection.Projected || projection.Tries < 0 {
		return invalid("a projection job projects at most what was requested")
	}
	if stored != nil && (projection.Requested < stored.Projection.Requested || projection.Projected < stored.Projection.Projected) {
		return invalid("a projection job's counts never decrease")
	}
	return nil
}

func sameEffect(left, right Effect) bool {
	return left.ID == right.ID && left.Attempt == right.Attempt && left.Activation == right.Activation && left.Kind == right.Kind &&
		left.Value == right.Value && left.IgnoreFailure == right.IgnoreFailure && effectOptions(left) == effectOptions(right) && left.Options == right.Options && sameTarget(left, right) &&
		left.State == right.State && left.Tries == right.Tries && left.NotBefore.Equal(right.NotBefore) &&
		left.ClaimedUntil.Equal(right.ClaimedUntil) && left.LastError == right.LastError && left.FinishedAt.Equal(right.FinishedAt)
}

// sameTarget reports whether two effects act on the same target.
func sameTarget(left, right Effect) bool {
	return left.OnChangeProposal == right.OnChangeProposal && sameState(left.ChangeProposal, right.ChangeProposal)
}

// effectOptions returns the action options of an effect.
func effectOptions(effect Effect) [3]bool {
	return [3]bool{effect.IncludeAgentOutput, effect.IncludeHandoffCause, effect.Unredacted}
}

// validateDeclaration checks that an activation records a declaration
// whole or not at all.
func validateDeclaration(activation Activation) error {
	if activation.Outcome == "" {
		if declaration(activation) != (recordedDeclaration{}) {
			return invalid("declaration details are recorded only with an outcome")
		}
		return nil
	}
	if activation.OutcomeSummary == "" || activation.OutcomeOperation == "" {
		return invalid("an outcome is recorded with its summary and its operation")
	}
	if activation.OutcomeOutput == "" && activation.RedactedOutcomeOutput != "" {
		return invalid("a redacted output is recorded only with its output")
	}
	if activation.PlanRevision < 0 || (activation.PlanRevision == 0) != (activation.InvestigatedCommit == "") {
		return invalid("a plan revision is numbered from 1 and recorded with the commit its Turn investigated")
	}
	if activation.PublishedRevision < 0 || activation.PublishedRevision != 0 && (activation.Checks == nil || activation.PlanRevision != 0) {
		return invalid("a published plan revision is numbered from 1 and recorded with the outcome of an evaluated activation")
	}
	return nil
}

// Redacted returns the copy of a written agent text without the
// deployment's credentials (LL3), from the redacted copy recorded beside
// it: "" when the text held none, so the copy is the text itself.
func Redacted(written, redacted string) string {
	if redacted == "" {
		return written
	}
	return redacted
}

// recordedDeclaration is the declaration that an activation records, or
// that a wait moved from it.
type recordedDeclaration struct {
	outcome, head, summary, redactedSummary, output, redactedOutput, operation string
	planRevision, publishedRevision                                            int
	investigatedCommit                                                         string
}

// declaration returns the recorded declaration of an activation.
func declaration(activation Activation) recordedDeclaration {
	return recordedDeclaration{
		outcome: activation.Outcome, head: activation.OutcomeHead, summary: activation.OutcomeSummary, redactedSummary: activation.RedactedOutcomeSummary,
		output: activation.OutcomeOutput, redactedOutput: activation.RedactedOutcomeOutput, operation: activation.OutcomeOperation,
		planRevision: activation.PlanRevision, investigatedCommit: activation.InvestigatedCommit, publishedRevision: activation.PublishedRevision,
	}
}

// waitDeclaration returns the declaration that a wait moved from its
// activation: one of a kind that waits, which verifies no head and is no
// plan revision.
func waitDeclaration(wait Wait) recordedDeclaration {
	return recordedDeclaration{
		outcome: wait.Outcome, summary: wait.Summary, redactedSummary: wait.RedactedSummary,
		output: wait.Output, redactedOutput: wait.RedactedOutput, operation: wait.Operation,
	}
}

func jsonObject(content []byte) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(content, &object) == nil && object != nil
}

// changeProposalRefs are the members of a Change Proposal association that
// record the refs it was published with.
var changeProposalRefs = []string{"head_ref", "base_ref", "base_repository_id"}

// keepsChangeProposalRefs reports whether the association next keeps every
// ref that the stored association recorded, when it names the same Change
// Proposal, the same pull_request_id; an association of another Change
// Proposal records its own refs.
func keepsChangeProposalRefs(stored, next []byte) bool {
	var recorded, kept map[string]json.RawMessage
	if len(stored) == 0 || json.Unmarshal(stored, &recorded) != nil {
		return true
	}
	if len(next) != 0 && json.Unmarshal(next, &kept) != nil {
		return false
	}
	if !sameOptionalJSON(recorded["pull_request_id"], kept["pull_request_id"]) {
		return true
	}
	for _, member := range changeProposalRefs {
		if value, found := recorded[member]; found && !sameOptionalJSON(value, kept[member]) {
			return false
		}
	}
	return true
}

// sameOptionalJSON is sameJSON, with two absent values equal.
func sameOptionalJSON(left, right []byte) bool {
	if len(left) == 0 || len(right) == 0 {
		return len(left) == len(right)
	}
	return sameJSON(left, right)
}

func sameJSON(left, right []byte) bool {
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	leftCanonical, _ := json.Marshal(leftValue)
	rightCanonical, _ := json.Marshal(rightValue)
	return bytes.Equal(leftCanonical, rightCanonical)
}

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }

// retrySeparator separates a retried Turn request's identity from its retry
// ordinal.
const retrySeparator = ".r"

// RetryRequest is the identity of the Turn request that retries requestID
// (Q11): the retried request followed by ".r" and the retry's ordinal from
// 1, so that a retry of a retry counts on, as "<request>.r2", rather than
// nesting.
func RetryRequest(requestID string) string {
	retried, retries := retriedRequest(requestID)
	return retried + retrySeparator + strconv.Itoa(retries+1)
}

// RetriedRequest is the Turn request that requestID retries, through every
// retry, or requestID itself when it retries nothing.
func RetriedRequest(requestID string) string {
	retried, _ := retriedRequest(requestID)
	return retried
}

// Retries counts the retries that requestID is of the request it retries: 0
// for a request that retries nothing.
func Retries(requestID string) int {
	_, retries := retriedRequest(requestID)
	return retries
}

// PreviousRequest is the Turn request that the retry requestID retries
// directly: the previous retry, or the retried request for the first retry;
// "" for a request that retries nothing.
func PreviousRequest(requestID string) string {
	retried, retries := retriedRequest(requestID)
	switch retries {
	case 0:
		return ""
	case 1:
		return retried
	}
	return retried + retrySeparator + strconv.Itoa(retries-1)
}

func retriedRequest(requestID string) (string, int) {
	index := strings.LastIndex(requestID, retrySeparator)
	if index <= 0 {
		return requestID, 0
	}
	ordinal := requestID[index+len(retrySeparator):]
	retries, err := strconv.Atoi(ordinal)
	if err != nil || retries <= 0 || strconv.Itoa(retries) != ordinal {
		return requestID, 0
	}
	return requestID[:index], retries
}

// sha256Hex reports whether value is a lowercase hex SHA-256 digest.
func sha256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}
