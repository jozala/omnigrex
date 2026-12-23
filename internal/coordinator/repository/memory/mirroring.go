package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// startMirroring starts the lanes of item once it is mirrored. Callers hold
// the mutex and recorded the entries of the write before.
func (shared *store) startMirroring(item repository.WorkItem) {
	if !item.Mirrored() || shared.lanes[item.ID] != nil {
		return
	}
	shared.lanes[item.ID] = []repository.MirrorJob{
		{WorkItem: item.ID, Lane: repository.MirrorConversation, Handled: int64(len(shared.conversations[item.ID]))},
		{WorkItem: item.ID, Lane: repository.MirrorIssue},
	}
}

type mirroring struct{ store *store }

var _ repository.Mirroring = mirroring{}

func (mirroring mirroring) Due(_ context.Context, now time.Time, limit int) ([]repository.MirrorJob, error) {
	mirroring.store.mutex.Lock()
	defer mirroring.store.mutex.Unlock()
	var due []repository.MirrorJob
	for id, lanes := range mirroring.store.lanes {
		item := mirroring.store.workItems[id]
		for _, lane := range lanes {
			last := item.Mirror.Changes
			if lane.Lane == repository.MirrorConversation {
				last = int64(len(mirroring.store.conversations[id]))
			}
			if last > lane.Handled && (lane.Lane == repository.MirrorIssue || item.Issue.ID != 0) && !lane.NotBefore.After(now) && !lane.ClaimedUntil.After(now) {
				due = append(due, lane)
			}
		}
	}
	slices.SortFunc(due, func(left, right repository.MirrorJob) int {
		return cmp.Or(left.NotBefore.Compare(right.NotBefore), cmp.Compare(left.WorkItem, right.WorkItem), cmp.Compare(left.Lane, right.Lane))
	})
	return due[:min(limit, len(due))], nil
}

func (mirroring mirroring) Lanes(_ context.Context, workItem string) ([]repository.MirrorJob, error) {
	mirroring.store.mutex.Lock()
	defer mirroring.store.mutex.Unlock()
	return slices.Clone(mirroring.store.lanes[workItem]), nil
}

func (mirroring mirroring) Save(_ context.Context, stored, next repository.MirrorJob) error {
	mirroring.store.mutex.Lock()
	defer mirroring.store.mutex.Unlock()
	lanes := mirroring.store.lanes[stored.WorkItem]
	index := slices.IndexFunc(lanes, func(lane repository.MirrorJob) bool {
		return lane.Lane == stored.Lane && lane.Handled == stored.Handled && lane.Tries == stored.Tries && lane.ClaimedUntil.Equal(stored.ClaimedUntil)
	})
	if index < 0 {
		return fmt.Errorf("the mirroring lane %s of Work Item %s: %w", stored.Lane, stored.WorkItem, repository.ErrStale)
	}
	next.WorkItem, next.Lane = stored.WorkItem, stored.Lane
	lanes[index] = next
	return nil
}
