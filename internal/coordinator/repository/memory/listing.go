package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func (items workItems) List(_ context.Context, filter repository.ListFilter) ([]repository.ListedWorkItem, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	var found []repository.ListedWorkItem
	for _, item := range items.store.workItems {
		if (filter.Standing == "" || filter.Standing == repository.StandingOf(item)) && (filter.Workflow == "" || filter.Workflow == item.Workflow) &&
			(filter.Repository == "" || filter.Repository == item.Repository.Owner+"/"+item.Repository.Name) &&
			(filter.Involving == "" || involves(item, items.store.conversations[item.ID], filter.Involving)) {
			found = append(found, repository.Listed(item))
		}
	}
	slices.SortFunc(found, func(left, right repository.ListedWorkItem) int { return cmp.Compare(right.Number, left.Number) })
	return found, nil
}

// involves reports whether item, whose conversation has entries, involves the
// person in Omnigrex whose ExternalID is id
// (repository.ListFilter.Involving).
func involves(item repository.WorkItem, entries []repository.Entry, id string) bool {
	is := func(person repository.Person) bool {
		return person.Kind == repository.PersonOmnigrexUser && person.ExternalID == id
	}
	return slices.ContainsFunc(item.Texts, func(text repository.TextRevision) bool { return is(text.Author) }) ||
		slices.ContainsFunc(entries, func(entry repository.Entry) bool { return is(entry.Author) })
}

func (items workItems) Needs(_ context.Context, workItems []string) (map[string][]repository.Need, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	needs := map[string][]repository.Need{}
	for _, id := range workItems {
		var state collaboration.State
		if stored, found := items.store.collaborations[id]; found {
			state = cloneState(stored.state)
		}
		if needed := items.store.workItems[id].Clone().Needs(items.store.conversations[id], state); len(needed) != 0 {
			needs[id] = needed
		}
	}
	return needs, nil
}
