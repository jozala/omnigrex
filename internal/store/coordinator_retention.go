package store

import (
	"context"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
)

// CoordinatorRetention binds the configurable coordinator's Participant
// retention to the retention generations of its Work Items: the owner of a
// Work Item's Participants is the Work Item (decision D-OWN), so the
// coordinator schedules and cancels the owner's generation by token, and a
// Work Item with an unfinished Turn is coordinator.ErrRetentionBusy.
func (store *Store) CoordinatorRetention() coordinator.Retention {
	return coordinatorRetention{store: store}
}

type coordinatorRetention struct{ store *Store }

func (retention coordinatorRetention) ScheduleRetention(ctx context.Context, workItem, token string, deadline time.Time) error {
	err := retention.store.ScheduleParticipantRetention(ctx, workItemOwner(workItem), token, deadline)
	if errors.Is(err, ErrParticipantRetentionBusy) {
		return errors.Join(coordinator.ErrRetentionBusy, err)
	}
	return err
}

func (retention coordinatorRetention) CancelRetention(ctx context.Context, workItem, token string) error {
	return retention.store.CancelParticipantRetention(ctx, workItemOwner(workItem), token)
}
