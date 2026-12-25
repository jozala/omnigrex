// Package memory binds the configurable coordinator's repositories to one
// in-memory store. It is test support for the scenario target and the
// conformance suite; production code binds PostgreSQL.
package memory

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// New returns empty in-memory repositories sharing one store.
func New() repository.Repositories {
	shared := &store{snapshots: map[string][]byte{}, workItems: map[string]repository.WorkItem{}, linked: map[int64]string{}, collaborations: map[string]*workItemCollaboration{}, conversations: map[string][]repository.Entry{}, shown: map[string]repository.ShownTexts{}, lanes: map[string][]repository.MirrorJob{}, effects: map[string][]uint64{}, users: map[string]repository.User{}}
	return repository.Announcing(repository.Repositories{Snapshots: snapshots{shared}, WorkItems: workItems{shared}, Collaboration: collaborations{shared}, StartedWorkItems: started{shared}, Conversation: conversations{shared}, Mirroring: mirroring{shared}, Users: users{shared}, Installed: installed{shared}, ModelCalls: modelCalls{shared}}, &repository.Changes{})
}

type store struct {
	mutex     sync.Mutex
	snapshots map[string][]byte
	workItems map[string]repository.WorkItem
	// linked are the IDs of the Work Items by the ID of their Linked Issue.
	linked map[int64]string
	// collaborations are the Work Items' collaborations by Work Item.
	collaborations map[string]*workItemCollaboration
	// conversations are the entries of the Work Items, and shown the texts
	// their Turns were shown, by Work Item.
	conversations map[string][]repository.Entry
	shown         map[string]repository.ShownTexts
	// lanes are the mirroring lanes of the mirrored Work Items, by Work Item.
	lanes map[string][]repository.MirrorJob
	// started are the links of Started Work Items, in the order of their
	// creation.
	started []repository.StartedWorkItem
	// recorded orders every effect ever stored across the Work Items:
	// effects[id][position] is the order in which the store first recorded
	// the effect at position of Work Item id, which DueEffects breaks a tie
	// of due times by, as PostgreSQL's coordinator_effects.recorded does.
	recorded uint64
	effects  map[string][]uint64
	// users are the people who opened the UI, by ID.
	users map[string]repository.User
	// installed are the repositories that Omnigrex is installed on.
	installed []repository.CodeRepository
	// modelCalls are the finished model calls, in the order of their recording.
	modelCalls []repository.ModelCall
}

// record numbers the effects of item that the store records for the first
// time, its new effects, since a Work Item only appends effects. Callers
// hold the mutex.
func (shared *store) record(item repository.WorkItem) {
	for len(shared.effects[item.ID]) < len(item.Effects) {
		shared.recorded++
		shared.effects[item.ID] = append(shared.effects[item.ID], shared.recorded)
	}
}

// rename gives the repository of named its owner and name in every Work Item.
// Callers hold the mutex.
func (shared *store) rename(named repository.CodeRepository) {
	for id, item := range shared.workItems {
		if item.Repository.ID == named.ID {
			item.Repository = named
			shared.workItems[id] = item
		}
	}
}

// recordedDue returns the earliest recording order of the next due effects
// of item at now, one per lane, as WorkItem.NextDueEffect takes them, if
// any is due. Callers hold the mutex.
func (shared *store) recordedDue(item repository.WorkItem, now time.Time) (uint64, bool) {
	due := func(index int, found bool) bool {
		if !found {
			return false
		}
		effect := item.Effects[index]
		return effect.State == repository.EffectPending && !effect.NotBefore.After(now) && !effect.ClaimedUntil.After(now)
	}
	order, found := uint64(0), false
	consider := func(index int) {
		if recorded := shared.effects[item.ID][index]; !found || recorded < order {
			order, found = recorded, true
		}
	}
	if index, stop := item.NextStop(); due(index, stop) && !item.SubmissionInFlight(item.Effects[index], now) {
		consider(index)
	}
	if index, queued := item.NextEffect(); due(index, queued) {
		consider(index)
	}
	return order, found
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
	return items.create(item)
}

// create stores item, whose ID is new. Callers hold the mutex.
func (items workItems) create(item repository.WorkItem) (repository.WorkItem, error) {
	if err := repository.Validate(nil, item, items.store.snapshotStored); err != nil {
		return repository.WorkItem{}, err
	}
	entries, err := repository.EntriesOf(nil, item, time.Now())
	if err != nil {
		return repository.WorkItem{}, err
	}
	if item.Issue.ID != 0 {
		if owner, linked := items.store.linked[item.Issue.ID]; linked {
			return items.store.workItems[owner].Clone(), fmt.Errorf("Work Item %s with the Linked Issue %d: %w", owner, item.Issue.ID, repository.ErrExists)
		}
		items.store.linked[item.Issue.ID] = item.ID
	}
	items.store.converse(item.ID, entries)
	items.store.startMirroring(item)
	created := item.Clone()
	created.Entries, created.DeclaredAt = nil, time.Time{}
	created.Revision, created.Number = 1, int64(len(items.store.workItems)+1)
	items.store.workItems[created.ID] = created
	items.store.rename(created.Repository)
	items.store.record(created)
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

func (items workItems) Linked(_ context.Context, issue int64) (string, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	id, found := items.store.linked[issue]
	if !found {
		return "", fmt.Errorf("the Work Item of the Issue %d: %w", issue, repository.ErrNotFound)
	}
	return id, nil
}

func (items workItems) Numbered(_ context.Context, number int64) (string, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	for id, item := range items.store.workItems {
		if item.Number == number {
			return id, nil
		}
	}
	return "", fmt.Errorf("Work Item %s: %w", repository.WorkItemName(number), repository.ErrNotFound)
}

func (items workItems) WithChangeProposal(_ context.Context, repositoryID int64, members json.RawMessage) (string, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	for id, item := range items.store.workItems {
		if item.Repository.ID == repositoryID && hasMembers(item.ChangeProposal, members) {
			return id, nil
		}
	}
	return "", fmt.Errorf("the Work Item of the Change Proposal %s: %w", members, repository.ErrNotFound)
}

// hasMembers reports whether the JSON object object has every member of
// members.
func hasMembers(object, members json.RawMessage) bool {
	var has, wanted map[string]any
	if json.Unmarshal(object, &has) != nil || json.Unmarshal(members, &wanted) != nil {
		return false
	}
	for name, value := range wanted {
		if !reflect.DeepEqual(has[name], value) {
			return false
		}
	}
	return true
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
	entries, err := repository.EntriesOf(&stored, item, time.Now())
	if err != nil {
		return repository.WorkItem{}, err
	}
	if fence != nil {
		if err := fence.Validate(ctx); err != nil {
			return repository.WorkItem{}, err
		}
	}
	if item.Issue != stored.Issue {
		if owner, linked := items.store.linked[item.Issue.ID]; linked {
			return repository.WorkItem{}, fmt.Errorf("the Issue %d belongs to Work Item %s: %w", item.Issue.ID, owner, repository.ErrExists)
		}
		items.store.linked[item.Issue.ID] = item.ID
	}
	items.store.converse(item.ID, entries)
	items.store.startMirroring(item)
	saved := item.Clone()
	saved.Entries, saved.DeclaredAt = nil, time.Time{}
	saved.Revision, saved.Repository = stored.Revision+1, stored.Repository
	items.store.workItems[saved.ID] = saved
	items.store.record(saved)
	return saved.Clone(), nil
}

func (items workItems) DueEffects(_ context.Context, now time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: the limit of due effects must be positive", repository.ErrInvalid)
	}
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	type due struct {
		id       string
		at       time.Time
		recorded uint64
	}
	var found []due
	for id, item := range items.store.workItems {
		if at, isDue := item.DueAt(now); isDue {
			// A Work Item without a due effect, due only for its projection
			// or checks, follows those with one at the same time.
			recorded, effectDue := items.store.recordedDue(item, now)
			if !effectDue {
				recorded = math.MaxUint64
			}
			found = append(found, due{id: id, at: at, recorded: recorded})
		}
	}
	slices.SortFunc(found, func(left, right due) int {
		if order := left.at.Compare(right.at); order != 0 {
			return order
		}
		if order := cmp.Compare(left.recorded, right.recorded); order != 0 {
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
		attempt, active := item.ActiveAttempt()
		if !active {
			continue
		}
		if slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
			return item.Resumable(activation) && collaboration.state.Pending(activation.Participant)
		}) {
			answered = append(answered, id)
		}
	}
	slices.Sort(answered)
	return answered[:min(limit, len(answered))], nil
}
