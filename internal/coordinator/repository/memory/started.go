package memory

import (
	"context"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type started struct{ store *store }

func cloneLink(link repository.StartedWorkItem) repository.StartedWorkItem {
	link.DependsOn = slices.Clone(link.DependsOn)
	link.Pins = slices.Clone(link.Pins)
	return link
}

// link returns the source's link of key. Callers hold the mutex.
func (shared *store) link(source, key string) (repository.StartedWorkItem, bool) {
	index := slices.IndexFunc(shared.started, func(link repository.StartedWorkItem) bool {
		return link.Source == source && link.Key == key
	})
	if index < 0 {
		return repository.StartedWorkItem{}, false
	}
	return cloneLink(shared.started[index]), true
}

// CreateFrom checks everything before it stores anything.
func (items workItems) CreateFrom(_ context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	if err := repository.ValidateCreation(creation); err != nil {
		return repository.WorkItem{}, false, err
	}
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	source, found := items.store.workItems[creation.Source]
	if !found {
		return repository.WorkItem{}, false, fmt.Errorf("Work Item %s: %w", creation.Source, repository.ErrNotFound)
	}
	id, link := creation.Item.ID, creation.Link
	if link != nil {
		if stored, found := items.store.link(link.Source, link.Key); found {
			id = stored.WorkItem
		}
	}
	if stored, found := items.store.workItems[id]; found {
		return stored.Clone(), false, nil
	}
	if creation.Admit != nil {
		if err := creation.Admit(source.Clone()); err != nil {
			return repository.WorkItem{}, false, err
		}
	}
	if link != nil {
		count := 0
		for _, stored := range items.store.started {
			if stored.Source == link.Source && stored.Workflow == link.Workflow {
				count++
			}
		}
		if count >= creation.Limit {
			return repository.WorkItem{}, false, fmt.Errorf("Work Item %s into Workflow %s: %w", link.Source, link.Workflow, repository.ErrStartLimit)
		}
	}
	created, err := items.create(creation.Item)
	if err != nil {
		return repository.WorkItem{}, false, err
	}
	if link != nil {
		items.store.started = append(items.store.started, cloneLink(*link))
	}
	items.store.recordEntry(creation.Source, creation.Entry(created.Number))
	return created, true, nil
}

func (links started) Get(_ context.Context, source, key string) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	link, found := links.store.link(source, key)
	if !found {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	return link, nil
}

// List returns the source's links in reverse order of their creation, which
// appends them.
func (links started) List(_ context.Context, source string) ([]repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	var listed []repository.StartedWorkItem
	for _, link := range slices.Backward(links.store.started) {
		if link.Source == source {
			listed = append(listed, cloneLink(link))
		}
	}
	return listed, nil
}

func (links started) Source(_ context.Context, workItem string) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	for _, link := range links.store.started {
		if link.WorkItem == workItem {
			return cloneLink(link), nil
		}
	}
	return repository.StartedWorkItem{}, fmt.Errorf("the source of Work Item %s: %w", workItem, repository.ErrNotFound)
}
