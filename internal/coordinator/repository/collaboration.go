package repository

import (
	"context"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// CollaborationChannel is a provider's identity of the channel that a Work
// Item's collaboration with its humans is bound to, such as an Issue:
// Provider names the integration provider, and ID is the provider's own key
// of the channel, which the coordinator never interprets. The pair is the
// identity, so the same key of two providers names two channels.
type CollaborationChannel struct {
	Provider, ID string
}

// The byte limits of a collaboration channel's provider name and key.
const (
	MaxChannelProviderLength = 64
	MaxChannelIDLength       = 256
)

// Valid reports whether the channel names its provider and its key, each
// within its limit.
func (channel CollaborationChannel) Valid() bool {
	return channel.Provider != "" && len(channel.Provider) <= MaxChannelProviderLength &&
		channel.ID != "" && len(channel.ID) <= MaxChannelIDLength
}

// Collaboration stores the collaboration of each Work Item with its humans
// (plan section 3.10, decision 0055): the clarification rounds its
// Participants asked, the human inputs accepted on its channel, and the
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
// effect once. A provider's intake resolves the Work Item of its channel and
// admits human input through it, and mutation recovery reconciles the
// group's mutations against it.
type Collaboration interface {
	// Open binds the Work Item's collaboration to its channel. Opening it
	// again for the same channel changes nothing. Another channel for the
	// Work Item, a channel already bound to another Work Item, or a channel
	// without its provider or key is ErrInvalid, and binds nothing.
	Open(ctx context.Context, workItem string, channel CollaborationChannel) error
	// FindCollaborationWorkItem returns the Work Item whose collaboration is
	// bound to channel, or "" when none is; it never creates anything.
	FindCollaborationWorkItem(ctx context.Context, channel CollaborationChannel) (string, error)
	// AdmitHumanInput admits one human input and returns its receipt; the
	// zero Receipt records that the Work Item ignored the input silently.
	AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error)
	// ReserveCollaborationReceipt reserves the publication of a receipt of
	// an admitted input, and RejectCollaborationReceipt releases a
	// reservation whose publication was rejected.
	ReserveCollaborationReceipt(ctx context.Context, workItem, receipt string, artifact collaboration.RenderedPublication) (collaboration.RenderedPublication, uint64, error)
	RejectCollaborationReceipt(ctx context.Context, workItem, receipt string, attempt uint64) error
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
	// of the Work Item, with its introduction, after preflight accepted the
	// complete round. A rejected round is recorded
	// and returned as its *collaboration.RequestValidationError.
	Request(ctx context.Context, fence execution.AuthorityFence, workItem, operation, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error)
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
