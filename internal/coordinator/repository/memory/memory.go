// Package memory binds the configurable coordinator's repositories to one
// in-memory store. It is test support for the scenario target and the
// conformance suite; production code binds PostgreSQL.
package memory

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// New returns empty in-memory repositories sharing one store.
func New() repository.Repositories {
	shared := &store{snapshots: map[string][]byte{}, workItems: map[string]repository.WorkItem{}, collaborations: map[string]*workItemCollaboration{}}
	return repository.Repositories{Snapshots: snapshots{shared}, WorkItems: workItems{shared}, Collaboration: collaborations{shared}}
}

type store struct {
	mutex     sync.Mutex
	snapshots map[string][]byte
	workItems map[string]repository.WorkItem
	// collaborations are the Work Items' collaborations by Work Item.
	collaborations map[string]*workItemCollaboration
}

// snapshotStored reports whether hash is stored. Callers hold the mutex.
func (shared *store) snapshotStored(hash string) bool {
	_, found := shared.snapshots[hash]
	return found
}

type snapshots struct{ store *store }

func (snapshots snapshots) Put(_ context.Context, snapshot repository.DefinitionSnapshot) error {
	if err := repository.ValidateSnapshot(snapshot); err != nil {
		return err
	}
	snapshots.store.mutex.Lock()
	defer snapshots.store.mutex.Unlock()
	if !snapshots.store.snapshotStored(snapshot.Hash) {
		snapshots.store.snapshots[snapshot.Hash] = bytes.Clone(snapshot.Canonical)
	}
	return nil
}

func (snapshots snapshots) Get(_ context.Context, hash string) (repository.DefinitionSnapshot, error) {
	snapshots.store.mutex.Lock()
	defer snapshots.store.mutex.Unlock()
	canonical, found := snapshots.store.snapshots[hash]
	if !found {
		return repository.DefinitionSnapshot{}, fmt.Errorf("Definition snapshot %s: %w", hash, repository.ErrNotFound)
	}
	return repository.DefinitionSnapshot{Hash: hash, Canonical: bytes.Clone(canonical)}, nil
}

type workItems struct{ store *store }

func (items workItems) Create(_ context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	if stored, found := items.store.workItems[item.ID]; found {
		return stored.Clone(), fmt.Errorf("Work Item %s: %w", item.ID, repository.ErrExists)
	}
	if err := repository.Validate(nil, item, items.store.snapshotStored); err != nil {
		return repository.WorkItem{}, err
	}
	created := item.Clone()
	created.Revision = 1
	items.store.workItems[created.ID] = created
	return created.Clone(), nil
}

func (items workItems) Get(_ context.Context, id string) (repository.WorkItem, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	stored, found := items.store.workItems[id]
	if !found {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: %w", id, repository.ErrNotFound)
	}
	return stored.Clone(), nil
}

func (items workItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	return items.save(ctx, item, nil)
}

func (items workItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if fence == nil {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: a fenced save needs a fence: %w", item.ID, repository.ErrInvalid)
	}
	return items.save(ctx, item, fence)
}

// save stores item; with a fence, only while the fence validates, under the
// same lock as the write. Validating the fence under the store's lock is the
// in-transaction re-check that SaveFenced requires only because this binding
// is the whole store: the memory execution platform's authority lives in the
// same process, and no other writer can commit between the check and the
// write. A durable binding cannot share a lock with the platform and must
// re-check the authority inside the write's transaction instead.
func (items workItems) save(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	stored, found := items.store.workItems[item.ID]
	if !found {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: %w", item.ID, repository.ErrNotFound)
	}
	if item.Revision != stored.Revision {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s at revision %d: %w", item.ID, item.Revision, repository.ErrStale)
	}
	if err := repository.Validate(&stored, item, items.store.snapshotStored); err != nil {
		return repository.WorkItem{}, err
	}
	if fence != nil {
		if err := fence.Validate(ctx); err != nil {
			return repository.WorkItem{}, err
		}
	}
	saved := item.Clone()
	saved.Revision = stored.Revision + 1
	items.store.workItems[saved.ID] = saved
	return saved.Clone(), nil
}

func (items workItems) DueEffects(_ context.Context, now time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: the limit of due effects must be positive", repository.ErrInvalid)
	}
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	type due struct {
		id string
		at time.Time
	}
	var found []due
	for id, item := range items.store.workItems {
		if item.EffectDue(now) {
			index, _ := item.NextEffect()
			found = append(found, due{id: id, at: item.Effects[index].NotBefore})
		}
	}
	slices.SortFunc(found, func(left, right due) int {
		if order := left.at.Compare(right.at); order != 0 {
			return order
		}
		return strings.Compare(left.id, right.id)
	})
	ids := make([]string, 0, min(limit, len(found)))
	for _, item := range found[:min(limit, len(found))] {
		ids = append(ids, item.id)
	}
	return ids, nil
}

func (items workItems) Answered(_ context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: the limit of answered Work Items must be positive", repository.ErrInvalid)
	}
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	var answered []string
	for id, item := range items.store.workItems {
		collaboration, found := items.store.collaborations[id]
		if !found {
			continue
		}
		for _, wait := range item.Waits {
			if wait.Open() && collaboration.state.Pending(waitingParticipant(item, wait)) {
				answered = append(answered, id)
				break
			}
		}
	}
	slices.Sort(answered)
	return answered[:min(limit, len(answered))], nil
}

// waitingParticipant is the Participant of the activation that waits.
func waitingParticipant(item repository.WorkItem, wait repository.Wait) string {
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.ID == wait.Activation {
				return activation.Participant
			}
		}
	}
	return ""
}
