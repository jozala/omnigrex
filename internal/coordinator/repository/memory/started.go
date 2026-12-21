package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type started struct{ store *store }

func cloneLink(link repository.StartedWorkItem) repository.StartedWorkItem {
	link.Subject = bytes.Clone(link.Subject)
	return link
}

// find returns the index of the source's link of key. Callers hold the
// mutex.
func (links started) find(source, key string) int {
	return slices.IndexFunc(links.store.started, func(link repository.StartedWorkItem) bool {
		return link.Source == source && link.Key == key
	})
}

func (links started) Reserve(_ context.Context, link repository.StartedWorkItem, limit int) (repository.StartedWorkItem, bool, error) {
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, false, err
	}
	if link.Started() || link.Settled != "" || limit <= 0 {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a reservation records no Started Work Item and no settlement and has a positive limit", repository.ErrInvalid)
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	if index := links.find(link.Source, link.Key); index >= 0 {
		return cloneLink(links.store.started[index]), false, nil
	}
	count := 0
	for _, stored := range links.store.started {
		if stored.Source == link.Source && stored.Workflow == link.Workflow {
			count++
		}
	}
	if count >= limit {
		return repository.StartedWorkItem{}, false, fmt.Errorf("Work Item %s into Workflow %s: %w", link.Source, link.Workflow, repository.ErrStartLimit)
	}
	links.store.started = append(links.store.started, cloneLink(link))
	return cloneLink(link), true, nil
}

func (links started) Start(_ context.Context, source, key, workItem string, subject json.RawMessage) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	index := links.find(source, key)
	if index < 0 {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	link := links.store.started[index]
	if link.Started() {
		if link.WorkItem != workItem || !bytes.Equal(link.Subject, subject) {
			return repository.StartedWorkItem{}, fmt.Errorf("%w: the Started Work Item %s of Work Item %s is recorded and never changes", repository.ErrInvalid, key, source)
		}
		return cloneLink(link), nil
	}
	if slices.ContainsFunc(links.store.started, func(other repository.StartedWorkItem) bool { return other.WorkItem == workItem }) {
		return repository.StartedWorkItem{}, fmt.Errorf("%w: Work Item %s already has a source", repository.ErrInvalid, workItem)
	}
	link.WorkItem, link.Subject = workItem, bytes.Clone(subject)
	link.Settled, link.SettledAt = "", time.Time{}
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, err
	}
	links.store.started[index] = link
	return cloneLink(link), nil
}

func (links started) Get(_ context.Context, source, key string) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	index := links.find(source, key)
	if index < 0 {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	return cloneLink(links.store.started[index]), nil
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

func (links started) Settle(_ context.Context, source, key string, settlement repository.StartSettlement, at time.Time) (repository.StartedWorkItem, error) {
	if settlement != repository.StartBound && settlement != repository.StartClosed && settlement != repository.StartRetired || at.IsZero() {
		return repository.StartedWorkItem{}, fmt.Errorf("%w: a settlement of a Started Work Item is BOUND, CLOSED, or RETIRED at a time", repository.ErrInvalid)
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	index := links.find(source, key)
	if index < 0 {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	link := &links.store.started[index]
	if link.Settled == "" && link.Fits(settlement) {
		link.Settled, link.SettledAt = settlement, at.UTC().Truncate(time.Microsecond)
	}
	return cloneLink(*link), nil
}

func (links started) Unbound(_ context.Context, reservedBefore time.Time, limit int) ([]repository.StartedWorkItem, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: a positive limit of unbound Started Work Items", repository.ErrInvalid)
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	var unbound []repository.StartedWorkItem
	for _, link := range links.store.started {
		if link.Settled != "" || !link.Started() && link.Reserved.After(reservedBefore) {
			continue
		}
		unbound = append(unbound, cloneLink(link))
	}
	slices.SortStableFunc(unbound, func(left, right repository.StartedWorkItem) int { return left.Reserved.Compare(right.Reserved) })
	return unbound[:min(len(unbound), limit)], nil
}
