// Package assignmentcollection binds the retention Worker's Assignment
// collection port to the legacy Workflow action queue and retention
// generations of the Store.
package assignmentcollection

import (
	"context"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/retention"
	"github.com/jozala/omnigrex/internal/store"
)

// Store is the Store's durable Assignment collection boundary.
type Store interface {
	ClaimJobKind(context.Context, string, string, string, time.Duration) (*store.JobLease, error)
	HeartbeatJob(context.Context, store.JobLease, time.Duration) error
	AuthorizeAssignmentCollection(context.Context, store.JobLease) (store.AssignmentCollectionAuthorization, error)
	FinalizeAssignmentCollection(context.Context, store.JobLease, []store.AssignmentCleanupTarget) (store.AssignmentCollection, error)
	AcknowledgeAssignmentCollectionFailure(context.Context, store.JobLease, error, bool, time.Duration) (store.WorkflowActionFailureAcknowledgement, error)
}

var _ Store = (*store.Store)(nil)

// Bind binds retention collection to COLLECT_ASSIGNMENTS jobs of the Workflow action queue.
func Bind(durable Store) retention.Collections { return collections{store: durable} }

type collections struct{ store Store }

func (binding collections) ClaimCollection(ctx context.Context, owner string, leaseDuration time.Duration) (retention.CollectionJob, bool, error) {
	lease, err := binding.store.ClaimJobKind(ctx, store.WorkflowActionQueue, store.CollectAssignmentsJobKind, owner, leaseDuration)
	if err != nil || lease == nil {
		return nil, false, err
	}
	return job{store: binding.store, lease: *lease}, true, nil
}

type job struct {
	store Store
	lease store.JobLease
}

func (job job) Heartbeat(ctx context.Context, extension time.Duration) error {
	return classify(job.store.HeartbeatJob(ctx, job.lease, extension))
}

func (job job) Authorize(ctx context.Context) ([]retention.CleanupTarget, error) {
	authorization, err := job.store.AuthorizeAssignmentCollection(ctx, job.lease)
	if err != nil {
		return nil, classify(err)
	}
	targets := make([]retention.CleanupTarget, 0, len(authorization.Targets))
	for _, target := range authorization.Targets {
		targets = append(targets, retention.CleanupTarget(target))
	}
	return targets, nil
}

func (job job) Finalize(ctx context.Context, targets []retention.CleanupTarget) error {
	captured := make([]store.AssignmentCleanupTarget, 0, len(targets))
	for _, target := range targets {
		captured = append(captured, store.AssignmentCleanupTarget(target))
	}
	_, err := job.store.FinalizeAssignmentCollection(ctx, job.lease, captured)
	return classify(err)
}

func (job job) AcknowledgeFailure(ctx context.Context, cause error, retryable bool, retryDelay time.Duration) (bool, error) {
	acknowledgement, err := job.store.AcknowledgeAssignmentCollectionFailure(ctx, job.lease, cause, retryable, retryDelay)
	return acknowledgement.RetryScheduled, err
}

func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrJobLeaseLost) || errors.Is(err, store.ErrAssignmentCollectionFenceLost):
		return retention.Classified(err, retention.ErrCollectionFenceLost)
	case errors.Is(err, store.ErrAssignmentCollectionIncomplete):
		return retention.Classified(err, retention.ErrCollectionPermanent)
	case errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) || errors.Is(err, store.ErrAgentTurnResultPending):
		return retention.Classified(err, retention.ErrCollectionDeferred)
	}
	return err
}
