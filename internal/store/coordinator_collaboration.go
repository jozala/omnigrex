package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// coordinatorCollaboration binds the configurable coordinator's
// collaboration repository to the Store's Work Item collaboration: the
// collaboration of the Work Item's owner (workItemOwner), which the webhook
// intake admits human input into and recovery reconciles against through the
// Store's own methods. A Turn's records hold the authority of the fence this
// Store issued for the Turn's execution and are bound to the operation's
// reservation in the Turn's mutation ledger; the Store takes the owner of
// such a record from the Turn's lease.
type coordinatorCollaboration struct{ *Store }

var _ repository.Collaboration = coordinatorCollaboration{}

func (collaborations coordinatorCollaboration) Open(ctx context.Context, workItem string, issue repository.CollaborationIssue) error {
	return collaborations.OpenWorkItemCollaboration(ctx, workItemOwner(workItem), WorkItemIssue(issue))
}

func (collaborations coordinatorCollaboration) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	return collaborations.GetCollaboration(ctx, workItem)
}

func (collaborations coordinatorCollaboration) Prepare(ctx context.Context, workItem, participant, turn string) (map[string]json.RawMessage, error) {
	return collaborations.PrepareCollaboration(ctx, workItemOwner(workItem), participant, turn)
}

func (collaborations coordinatorCollaboration) Record(ctx context.Context, workItem, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	page, err := collaborations.GetCollaborationRecord(ctx, workItem, participant, turn, collection, index, offset)
	return page, portError(err)
}

func (collaborations coordinatorCollaboration) Request(ctx context.Context, fence execution.AuthorityFence, _, operation string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	lease, err := fencedLease(fence)
	if err != nil {
		return collaboration.Round{}, err
	}
	round, err := collaborations.RequestClarification(ctx, lease, operation, questions, preflight)
	return round, portError(err)
}

func (collaborations coordinatorCollaboration) ConfirmPublication(ctx context.Context, workItem, round string, source collaboration.Source) error {
	return portError(collaborations.ConfirmClarificationPublication(ctx, workItem, round, source))
}

func (collaborations coordinatorCollaboration) SaveArtifact(ctx context.Context, fence execution.AuthorityFence, _, id string, artifact collaboration.RenderedPublication) error {
	lease, err := fencedLease(fence)
	if err != nil {
		return err
	}
	return portError(collaborations.SaveCollaborationArtifact(ctx, lease, id, artifact))
}

func (collaborations coordinatorCollaboration) Resolve(ctx context.Context, fence execution.AuthorityFence, _, operation, round string, resolutions []collaboration.Resolution) error {
	lease, err := fencedLease(fence)
	if err != nil {
		return err
	}
	return portError(collaborations.ResolveClarification(ctx, lease, operation, round, resolutions))
}

func (collaborations coordinatorCollaboration) Assess(ctx context.Context, fence execution.AuthorityFence, _, operation string, assessments []collaboration.Assessment) error {
	lease, err := fencedLease(fence)
	if err != nil {
		return err
	}
	return portError(collaborations.AssessHumanInput(ctx, lease, operation, assessments))
}

// fencedLease is the private lease of a fence this Store issued for a
// claimed Turn execution; any other fence is lost authority.
func fencedLease(fence execution.AuthorityFence) (AgentTurnLease, error) {
	held, ok := fence.(heldTurnLease)
	if !ok {
		return AgentTurnLease{}, AuthorityError(fmt.Errorf("the fence is no claim of this platform: %w", ErrAgentTurnFenceLost))
	}
	return held.heldTurnLease(), nil
}
