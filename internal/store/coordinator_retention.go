package store

import (
	"context"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
)

// CoordinatorRetention binds the configurable coordinator's Participant
// retention to the retention generations of its Work Items (V1p r2, Q12):
// the owner of a Work Item's Participants is the Work Item (decision
// D-OWN), so the closure of its Issue schedules the owner's generation by
// token, and a Work Item with an unfinished Turn is
// coordinator.ErrRetentionBusy; a new Attempt of a Work Item first cancels
// every retention its owner has scheduled (Reactivate), so the collector
// never removes a Session the Attempt uses, and learns which Participants
// the platform already collected, whose Agent Sessions can never run again.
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
