package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// startMirroring starts the lanes that item does not have yet, those to its
// Linked Issue once it is mirrored. Callers hold the mutex and recorded the
// entries of the write before.
func (shared *store) startMirroring(item repository.WorkItem) {
	lanes := shared.lanes[item.ID]
	if len(lanes) == 0 {
		lanes = []repository.MirrorJob{{WorkItem: item.ID, Lane: repository.MirrorReviews}}
	}
	if item.Mirrored() && len(lanes) == 1 {
		lanes = []repository.MirrorJob{
			{WorkItem: item.ID, Lane: repository.MirrorConversation, Handled: int64(len(shared.conversations[item.ID]))},
			{WorkItem: item.ID, Lane: repository.MirrorIssue},
			lanes[0],
		}
	}
	shared.lanes[item.ID] = lanes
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
			conversation, waits := mirroring.store.conversations[id], false
			switch lane.Lane {
			case repository.MirrorConversation:
				waits = item.Issue.ID != 0 && int64(len(conversation)) > lane.Handled
			case repository.MirrorIssue:
				waits = item.Mirror.Changes > lane.Handled
			case repository.MirrorReviews:
				waits = slices.ContainsFunc(conversation, func(entry repository.Entry) bool {
					return entry.Position > lane.Handled && entry.ReviewsInOmnigrex()
				})
			}
			if waits && !lane.NotBefore.After(now) && !lane.ClaimedUntil.After(now) {
				due = append(due, lane)
			}
		}
	}
	slices.SortFunc(due, func(left, right repository.MirrorJob) int {
		items := mirroring.store.workItems
		return cmp.Or(left.NotBefore.Compare(right.NotBefore), cmp.Compare(items[left.WorkItem].Number, items[right.WorkItem].Number),
			cmp.Compare(left.Lane, right.Lane))
	})
	return due[:min(limit, len(due))], nil
}

func (mirroring mirroring) Lanes(_ context.Context, workItem string) ([]repository.MirrorJob, error) {
	mirroring.store.mutex.Lock()
	defer mirroring.store.mutex.Unlock()
	return slices.Clone(mirroring.store.lanes[workItem]), nil
}

func (mirroring mirroring) Retire(context.Context) error {
	mirroring.store.mutex.Lock()
	defer mirroring.store.mutex.Unlock()
	for id, item := range mirroring.store.workItems {
		if item.Mirror.StateWaits {
			item.Mirror.StateWaits, item.Mirror.LeftApart = false, true
			item.Revision++
			mirroring.store.workItems[id] = item
		}
	}
	for id, lanes := range mirroring.store.lanes {
		for index := range lanes {
			lane, latest := &lanes[index], int64(0)
			switch lane.Lane {
			case repository.MirrorConversation:
				latest = int64(len(mirroring.store.conversations[id]))
			case repository.MirrorIssue:
				latest = mirroring.store.workItems[id].Mirror.Changes
			}
			if lane.Handled < latest {
				lane.Handled, lane.Tries, lane.NotBefore, lane.ClaimedUntil = latest, 0, time.Time{}, time.Time{}
			}
		}
	}
	return nil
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
