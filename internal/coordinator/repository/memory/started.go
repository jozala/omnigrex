package memory

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type started struct{ store *store }

func cloneLink(link repository.StartedWorkItem) repository.StartedWorkItem {
	link.DependsOn = slices.Clone(link.DependsOn)
	link.Pins = slices.Clone(link.Pins)
	if len(link.Pins) == 0 {
		link.Pins = nil
	}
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
	if link.Called.IsZero() {
		link.Called = link.Reserved
	}
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, false, err
	}
	if link.Started() || link.Settled != "" || link.Linked != "" || !link.Called.Equal(link.Reserved) || limit <= 0 {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a reservation records no Started Work Item, settlement, or linking comment, is called when reserved, and has a positive limit", repository.ErrInvalid)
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

func (links started) Start(_ context.Context, source, key, workItem string, issue repository.LinkedIssue) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	index := links.find(source, key)
	if index < 0 {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	link := links.store.started[index]
	if link.Started() {
		if link.Issue != issue {
			return repository.StartedWorkItem{}, fmt.Errorf("%w: the Started Work Item %s of Work Item %s is recorded and never changes", repository.ErrInvalid, key, source)
		}
		return cloneLink(link), nil
	}
	if owner, linked := links.store.linked[issue.ID]; linked {
		workItem = owner
	}
	if slices.ContainsFunc(links.store.started, func(other repository.StartedWorkItem) bool { return other.WorkItem == workItem }) {
		return repository.StartedWorkItem{}, fmt.Errorf("%w: Work Item %s already has a source", repository.ErrInvalid, workItem)
	}
	link.WorkItem, link.Issue = workItem, issue
	link.Settled, link.SettledAt = "", time.Time{}
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, err
	}
	links.store.linked[issue.ID] = workItem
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

// List returns the source's links in reverse order of their reservations,
// which append them.
func (links started) List(_ context.Context, source string) ([]repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	var listed []repository.StartedWorkItem
	for index := len(links.store.started) - 1; index >= 0; index-- {
		if link := links.store.started[index]; link.Source == source {
			listed = append(listed, cloneLink(link))
		}
	}
	return listed, nil
}

func (links started) Source(_ context.Context, workItem string) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	for _, link := range links.store.started {
		if link.Started() && link.WorkItem == workItem {
			return cloneLink(link), nil
		}
	}
	return repository.StartedWorkItem{}, fmt.Errorf("the source of Work Item %s: %w", workItem, repository.ErrNotFound)
}

// stored returns the source's link of key. Callers hold the mutex.
func (links started) stored(source, key string) (*repository.StartedWorkItem, error) {
	index := links.find(source, key)
	if index < 0 {
		return nil, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	return &links.store.started[index], nil
}

func (links started) Call(_ context.Context, source, key string, at time.Time, pins []repository.PlanPin) (repository.StartedWorkItem, error) {
	if err := repository.ValidatePlanPins(pins); err != nil {
		return repository.StartedWorkItem{}, err
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	link, err := links.stored(source, key)
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	if !link.Started() {
		if at = at.UTC().Truncate(time.Microsecond); !at.Before(link.Called) {
			link.Called = at
			link.Pins = cloneLink(repository.StartedWorkItem{Pins: pins}).Pins
		}
		if link.Settled == repository.StartRetired {
			link.Settled, link.SettledAt = "", time.Time{}
		}
	}
	return cloneLink(*link), nil
}

func (links started) Settle(_ context.Context, read repository.StartedWorkItem, settlement repository.StartSettlement, at time.Time) (repository.StartedWorkItem, error) {
	if settlement != repository.StartBound && settlement != repository.StartClosed && settlement != repository.StartRetired || at.IsZero() {
		return repository.StartedWorkItem{}, fmt.Errorf("%w: a settlement of a Started Work Item is BOUND, CLOSED, or RETIRED at a time", repository.ErrInvalid)
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	link, err := links.stored(read.Source, read.Key)
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	if link.Settled == "" && link.Fits(settlement) && (settlement != repository.StartRetired || link.Called.Equal(read.Called)) {
		link.Settled, link.SettledAt = settlement, at.UTC().Truncate(time.Microsecond)
	}
	return cloneLink(*link), nil
}

func (links started) Link(_ context.Context, source, key string, linked repository.StartLink) (repository.StartedWorkItem, bool, error) {
	if linked != repository.StartLinked && linked != repository.StartUnlinkable {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a linking comment of a Started Work Item is POSTED or ABANDONED", repository.ErrInvalid)
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	link, err := links.stored(source, key)
	if err != nil {
		return repository.StartedWorkItem{}, false, err
	}
	recorded := link.Started() && link.Linked == ""
	if recorded {
		link.Linked = linked
	}
	return cloneLink(*link), recorded, nil
}

func (links started) Report(_ context.Context, source, key string) (repository.StartedWorkItem, error) {
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	link, err := links.stored(source, key)
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	if link.Settled == repository.StartClosed {
		link.Reported = true
	}
	return cloneLink(*link), nil
}

func (links started) Unfinished(_ context.Context, calledBefore time.Time, limit int) ([]repository.StartedWorkItem, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: a positive limit of unfinished Started Work Items", repository.ErrInvalid)
	}
	links.store.mutex.Lock()
	defer links.store.mutex.Unlock()
	var unbound []repository.StartedWorkItem
	for _, link := range links.store.started {
		unsettled := link.Settled == "" && (link.Started() || !link.Called.After(calledBefore))
		unreported := link.Settled == repository.StartClosed && !link.Reported
		if !unsettled && !unreported && !(link.Started() && link.Linked == "") {
			continue
		}
		unbound = append(unbound, cloneLink(link))
	}
	slices.SortStableFunc(unbound, func(left, right repository.StartedWorkItem) int { return left.Reserved.Compare(right.Reserved) })
	return unbound[:min(len(unbound), limit)], nil
}
