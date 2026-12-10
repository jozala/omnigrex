package repository

import (
	"context"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// CollaborationIssue is the Issue that a Work Item's collaboration channel is
// bound to: the integration's identity of its repository and Issue.
type CollaborationIssue struct {
	RepositoryID, IssueID, IssueNumber int64
}

// Collaboration stores the collaboration of each Work Item with its humans
// (plan section 3.10, decision 0055): the clarification rounds its
// Participants asked, the human inputs accepted on its Issue, and the
// agents' resolutions and assessments, as one collaboration.State keyed by
// the Work Item.
//
// AdmitHumanInput admits input by the Work Item's HumanInputRoute, read in
// the same transaction as the collaboration it changes: without an ACTIVE
// Attempt it returns the zero Receipt and records nothing. An accepted input
// advances the Work Item's revision, so a declaration that observed the
// collaboration before the input was accepted is stale and observes it again
// (decision 0055: input accepted during a Turn fences its handoff).
//
// The clarification group reads and records it through a Turn's ports: every
// record a Turn makes is fenced by the Turn execution's authority, as
// WorkItems.SaveFenced is, and bound to the operation's reservation in the
// Turn's mutation ledger, so a retry after a lost response records its
// effect once. The webhook intake admits human input through it as
// webhook.CollaborationStore, and mutation recovery reconciles the group's
// mutations against it.
type Collaboration interface {
	webhook.CollaborationStore

	// Open binds the Work Item's collaboration to its Issue. Opening it
	// again for the same Issue changes nothing.
	Open(ctx context.Context, workItem string, issue CollaborationIssue) error
	// Get reads the Work Item's collaboration; a Work Item without one has
	// the empty state.
	Get(ctx context.Context, workItem string) (collaboration.State, error)
	// Retire retires every clarification round of the Work Item's
	// collaboration (collaboration.State.Retire) before a new Attempt of the
	// Work Item starts, so that its Participants ask afresh. A Work Item
	// without collaboration, or whose rounds are all retired, changes
	// nothing.
	Retire(ctx context.Context, workItem string) error
	// Prepare freezes the human input batch of one Turn of the Participant
	// before its prompt is rendered, with the batch delivered to the Turns
	// of the requests that the Turn's request lineage retries
	// (collaboration.State.Prepare), and returns the Turn's bounded
	// collaboration projection (collaboration.State.Project), with the
	// counts frozen by the first preparation of the Turn.
	Prepare(ctx context.Context, workItem, participant, turn string, lineage ...string) (map[string]json.RawMessage, error)
	// Record pages one record of a collaboration collection as the Turn's
	// preparation froze it (collaboration.PageRecord).
	Record(ctx context.Context, workItem, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error)

	// Request reserves the clarification round of the operation (a
	// request_clarification reservation) of the live Turn of fence, a Turn
	// of the Work Item, after
	// preflight accepted the complete round. A rejected round is recorded
	// and returned as its *collaboration.RequestValidationError.
	Request(ctx context.Context, fence execution.AuthorityFence, workItem, operation string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error)
	// ConfirmPublication records the verified publication of a round.
	ConfirmPublication(ctx context.Context, workItem, round string, source collaboration.Source) error
	// SaveArtifact saves the rendered publication artifact of a round or a
	// receipt of the live Turn of fence.
	SaveArtifact(ctx context.Context, fence execution.AuthorityFence, workItem, id string, artifact collaboration.RenderedPublication) error
	// Resolve records the resolutions of the operation (a
	// resolve_clarification reservation) of the live Turn of fence. A
	// rejected resolution is recorded and returned as its
	// *collaboration.ResolutionValidationError.
	Resolve(ctx context.Context, fence execution.AuthorityFence, workItem, operation, round string, resolutions []collaboration.Resolution) error
	// Assess records the assessments of the operation (an
	// assess_human_input reservation) of the live Turn of fence.
	Assess(ctx context.Context, fence execution.AuthorityFence, workItem, operation string, assessments []collaboration.Assessment) error

	// The reads that mutation recovery reconciles the group's mutations
	// against (clarification.RecoveryLedger and its optional ledgers).
	GetClarificationRound(ctx context.Context, workItem, round string) (collaboration.Round, error)
	GetRequestRejection(ctx context.Context, workItem, participant, turn string, epoch int64, operation string) (*collaboration.RequestValidationError, error)
	ReconcileClarificationNonPublication(ctx context.Context, workItem, turn, operation string) (bool, error)
	GetResolutionRejection(ctx context.Context, workItem, participant, operation string) (*collaboration.ResolutionValidationError, error)
	HasHumanInputAssessmentEffect(ctx context.Context, workItem, operation, participant string, assessments []collaboration.Assessment) (bool, error)
}
