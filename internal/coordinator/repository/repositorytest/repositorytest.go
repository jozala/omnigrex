// Package repositorytest is the conformance suite of the configurable
// coordinator's repositories (phase-two plan section 8, Q23): one suite per
// coordinator repository, run against the memory implementation in V1 and
// against the PostgreSQL implementation from V1's PostgreSQL part on. It is
// test support and never imported by production code.
//
// The suite was written from the plan before the repositories exist. It
// assumes this API of package internal/coordinator/repository:
//
//	var ErrNotFound, ErrExists, ErrStale, ErrInvalid error
//
//	// Repositories are the coordinator's persistence ports. The two
//	// repositories of one Repositories share one store: an Attempt may only
//	// name a Definition snapshot that Snapshots holds.
//	type Repositories struct {
//		Snapshots DefinitionSnapshots
//		WorkItems WorkItems
//	}
//
//	// DefinitionSnapshot is the content-addressed Definition snapshot of an
//	// Attempt (Q8), modelled on runtime_profile_contracts: Hash is the
//	// lowercase hex SHA-256 of Canonical, a compact JSON object.
//	type DefinitionSnapshot struct {
//		Hash      string
//		Canonical []byte
//	}
//	type DefinitionSnapshots interface {
//		// Put stores snapshot under its hash; storing the same content
//		// again changes nothing. A hash that is not the content's, or
//		// content that is no JSON object, is ErrInvalid. Stored content is
//		// immutable.
//		Put(ctx context.Context, snapshot DefinitionSnapshot) error
//		// Get returns the exact stored bytes, or ErrNotFound.
//		Get(ctx context.Context, hash string) (DefinitionSnapshot, error)
//	}
//
//	// WorkItem is the coordinator's aggregate of one Work Item and its
//	// Workflow: the Workflow it is bound to (Q9), its Attempts with their
//	// Definition snapshots (Q8) and activations (Q15), and its Participants
//	// (Q22). Repository is the repository it belongs to, Issue its Linked
//	// Issue, and Texts the revisions of its title and description, none of
//	// which changes (M8 slice S1). Number, which starts at 1, and Revision
//	// are assigned by the repository.
//	type WorkItem struct {
//		ID           string
//		Number       int64
//		Repository   CodeRepository
//		Issue        LinkedIssue
//		Texts        []TextRevision
//		Workflow     string
//		Revision     int64
//		Attempts     []Attempt
//		Participants []Participant
//	}
//	type AttemptState string     // AttemptActive, AttemptCompleted
//	type Attempt struct {
//		Number       int    // 1, 2, ... in order
//		Definition   string // the snapshot hash
//		SourceCommit string
//		State        AttemptState
//		Activations  []Activation
//	}
//	type ActivationState string  // ActivationActive, ActivationEnded
//	type Activation struct {
//		ID, Stage, Trigger string
//		State              ActivationState
//		Participant        string // the Participant ID of an agent Stage
//		TurnRequestID      string
//		Outcome            string // the outcome it ended with, if any
//		// The declaration recorded with Outcome (review fix C3): the
//		// verified Change Proposal head of its evidence, if its kind has
//		// one, the declared bounded summary, and the complete_stage
//		// operation that declared it. All are empty without an Outcome,
//		// the summary and operation are required with one, and a recorded
//		// declaration never changes.
//		OutcomeHead, OutcomeSummary, OutcomeOperation string
//	}
//	// Participant is the one Participant of the Work Item's Workflow for an
//	// Agent Profile, with its Agent Session (Q22).
//	type Participant struct { ID, Profile, SessionID string }
//
//	type WorkItems interface {
//		// Create stores a new Work Item at revision 1 and returns it. A
//		// Work Item with the same ID is ErrExists, returned unchanged, so a
//		// second binding never replaces the first (Q9).
//		Create(ctx context.Context, item WorkItem) (WorkItem, error)
//		// Get returns the Work Item, or ErrNotFound.
//		Get(ctx context.Context, id string) (WorkItem, error)
//		// Save stores item when its Revision is the stored revision and
//		// returns it at the next revision; a stale revision is ErrStale and
//		// a change that breaks an invariant of the aggregate is ErrInvalid.
//		Save(ctx context.Context, item WorkItem) (WorkItem, error)
//		// SaveFenced is Save while fence, a live Turn execution's
//		// authority, still holds (review fix C2). The authority is
//		// re-checked atomically with the write: an authority that no
//		// longer holds stores nothing, and its error wraps
//		// execution.ErrAuthorityLost.
//		SaveFenced(ctx context.Context, item WorkItem, fence execution.AuthorityFence) (WorkItem, error)
//	}
//
// Implementations may add fields and methods; the suite only relies on these.
// The invariants are enforced by the repository itself, not only by its
// caller, so that the memory and PostgreSQL bindings agree on them.
//
// A binding under test is a Binding (V1 PostgreSQL part): Open returns its
// empty repositories, and Execution returns the authority of a live Turn
// execution of the execution platform that the binding's SaveFenced
// re-checks, with lose, which makes that execution lose its authority as the
// platform records it. A binding that validates the fence under the same
// lock as its write, as the memory binding does, uses ControlledExecution; a
// durable binding returns the real fence of a claimed Turn of its platform,
// and lose expires that Turn's lease.
package repositorytest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Open returns empty repositories of the implementation under test, released
// when the test ends.
type Open func(t *testing.T) repository.Repositories

// Execution returns the authority of a live Turn execution that the
// SaveFenced of repositories, which Open returned for the same test,
// re-checks, and lose, which makes that execution lose its authority the way
// the execution platform records it.
type Execution func(t *testing.T, repositories repository.Repositories) (fence execution.AuthorityFence, lose func())

// Binding is the implementation under test.
type Binding struct {
	Open      Open
	Execution Execution
	// Turns starts live Turns of Participants on the binding's execution
	// platform for the Collaboration tests (collaboration.go).
	Turns Turns
}

// Run runs every conformance test of the coordinator repositories against
// binding.
func Run(t *testing.T, binding Binding) {
	t.Run("DefinitionSnapshots", func(t *testing.T) { RunDefinitionSnapshots(t, binding.Open) })
	t.Run("WorkItems", func(t *testing.T) { RunWorkItems(t, binding) })
	t.Run("Collaboration", func(t *testing.T) { RunCollaboration(t, binding) })
	t.Run("StartedWorkItems", func(t *testing.T) { RunStartedWorkItems(t, binding.Open) })
	t.Run("Conversation", func(t *testing.T) { RunConversation(t, binding.Open) })
	t.Run("Mirroring", func(t *testing.T) { RunMirroring(t, binding.Open) })
	t.Run("Changes", func(t *testing.T) { RunChanges(t, binding.Open) })
}

// ControlledExecution is the Execution of a binding that validates the fence
// under the same lock as its write: a fence whose Validate the test controls,
// which lose makes fail with execution.ErrAuthorityLost.
func ControlledExecution(*testing.T, repository.Repositories) (execution.AuthorityFence, func()) {
	controlled := &fence{}
	return controlled, func() {
		controlled.mutex.Lock()
		defer controlled.mutex.Unlock()
		controlled.err = fmt.Errorf("lease expired: %w", execution.ErrAuthorityLost)
	}
}

// RunDefinitionSnapshots runs the conformance tests of DefinitionSnapshots.
func RunDefinitionSnapshots(t *testing.T, open Open) {
	t.Run("PutAndGetTheExactContent", func(t *testing.T) {
		snapshots := open(t).Snapshots
		snapshot := snapshotOf(`{"name":"x","version":1}`)
		if err := snapshots.Put(t.Context(), snapshot); err != nil {
			t.Fatalf("Put() error = %v", err)
		}
		got, err := snapshots.Get(t.Context(), snapshot.Hash)
		if err != nil || !reflect.DeepEqual(got, snapshot) {
			t.Fatalf("Get() = (%+v, %v), want %+v", got, err, snapshot)
		}
	})
	t.Run("PutIsIdempotentAndContentAddressed", func(t *testing.T) {
		snapshots := open(t).Snapshots
		snapshot := snapshotOf(`{"name":"x","version":1}`)
		for range 2 {
			if err := snapshots.Put(t.Context(), snapshotOf(string(snapshot.Canonical))); err != nil {
				t.Fatalf("Put() of equal content error = %v", err)
			}
		}
		other := snapshotOf(`{"name":"y","version":1}`)
		if err := snapshots.Put(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		for _, want := range []repository.DefinitionSnapshot{snapshot, other} {
			if got, err := snapshots.Get(t.Context(), want.Hash); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("Get(%s) = (%+v, %v), want %+v", want.Hash, got, err, want)
			}
		}
	})
	t.Run("PutRejectsContentThatIsNotItsHash", func(t *testing.T) {
		snapshots := open(t).Snapshots
		stored := snapshotOf(`{"name":"x","version":1}`)
		if err := snapshots.Put(t.Context(), stored); err != nil {
			t.Fatal(err)
		}
		forged := repository.DefinitionSnapshot{Hash: stored.Hash, Canonical: []byte(`{"name":"forged","version":1}`)}
		other := snapshotOf(`{"name":"y","version":1}`)
		for name, snapshot := range map[string]repository.DefinitionSnapshot{
			"other content under a stored hash": forged,
			"content under another hash":        {Hash: stored.Hash, Canonical: other.Canonical},
			"uppercase hash":                    {Hash: upper(other.Hash), Canonical: other.Canonical},
			"short hash":                        {Hash: other.Hash[:63], Canonical: other.Canonical},
			"no hash":                           {Canonical: other.Canonical},
			"not JSON":                          snapshotOf(`version: 1`),
			"not an object":                     snapshotOf(`[1]`),
			"empty":                             snapshotOf(``),
		} {
			if err := snapshots.Put(t.Context(), snapshot); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("%s: Put() error = %v, want ErrInvalid", name, err)
			}
		}
		if got, err := snapshots.Get(t.Context(), stored.Hash); err != nil || !reflect.DeepEqual(got, stored) {
			t.Errorf("Get() after rejected writes = (%+v, %v), want the stored content unchanged", got, err)
		}
		if _, err := snapshots.Get(t.Context(), other.Hash); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Get() of rejected content error = %v, want ErrNotFound", err)
		}
	})
	t.Run("GetOfAnUnknownHashIsNotFound", func(t *testing.T) {
		if _, err := open(t).Snapshots.Get(t.Context(), snapshotOf(`{}`).Hash); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("Get() error = %v, want ErrNotFound", err)
		}
	})
	t.Run("StoredContentSharesNoMemoryWithCallers", func(t *testing.T) {
		snapshots := open(t).Snapshots
		snapshot := snapshotOf(`{"name":"x","version":1}`)
		put := repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: slices.Clone(snapshot.Canonical)}
		if err := snapshots.Put(t.Context(), put); err != nil {
			t.Fatal(err)
		}
		put.Canonical[2] = 'X'
		got, err := snapshots.Get(t.Context(), snapshot.Hash)
		if err != nil {
			t.Fatal(err)
		}
		got.Canonical[2] = 'Y'
		if again, err := snapshots.Get(t.Context(), snapshot.Hash); err != nil || !reflect.DeepEqual(again, snapshot) {
			t.Fatalf("Get() after callers changed their copies = (%s, %v), want %s", again.Canonical, err, snapshot.Canonical)
		}
	})
}

// RunWorkItems runs the conformance tests of WorkItems.
func RunWorkItems(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("CreateAndGet", func(t *testing.T) {
		repositories := open(t)
		created, err := repositories.WorkItems.Create(t.Context(), newWorkItem("work-item-1", "x"))
		if err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		want := newWorkItem("work-item-1", "x")
		want.Revision, want.Number = 1, 1
		wantWorkItem(t, "Create()", created, want)
		got, err := repositories.WorkItems.Get(t.Context(), "work-item-1")
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		wantWorkItem(t, "Get()", got, want)
	})
	// A binding and its first Attempt can be stored atomically: Create
	// accepts the initial aggregate under the same invariants as Save.
	t.Run("CreateStoresTheInitialAggregate", func(t *testing.T) {
		repositories := open(t)
		if err := repositories.Snapshots.Put(t.Context(), testDefinition); err != nil {
			t.Fatal(err)
		}
		initial := withAttempt(repositories, t, newWorkItem("work-item-1", "x"), repository.AttemptActive)
		created, err := repositories.WorkItems.Create(t.Context(), initial)
		if err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		want := cloneWorkItem(initial)
		want.Revision, want.Number = 1, 1
		wantWorkItem(t, "Create()", created, want)
		got, err := repositories.WorkItems.Get(t.Context(), "work-item-1")
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get()", got, want)
		twoActive := withAttempt(repositories, t, newWorkItem("work-item-2", "x"), repository.AttemptActive)
		twoActive.Attempts[0].Activations = append(twoActive.Attempts[0].Activations, activation("activation-2", "turn-request-2", repository.ActivationActive))
		if _, err := repositories.WorkItems.Create(t.Context(), twoActive); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Create() of an aggregate with two active activations error = %v, want ErrInvalid", err)
		}
		// Only a Work Item that nobody started has no Workflow (UI-Q29).
		if _, err := repositories.WorkItems.Create(t.Context(), withAttempt(repositories, t, newWorkItem("work-item-3", ""), repository.AttemptActive)); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Create() of an Attempt without a Workflow error = %v, want ErrInvalid", err)
		}
	})
	t.Run("CreateRejectsAnIncompleteWorkItem", func(t *testing.T) {
		repositories := open(t)
		with := func(change func(*repository.WorkItem)) repository.WorkItem {
			item := newWorkItem("work-item-1", "x")
			change(&item)
			return item
		}
		for name, item := range map[string]repository.WorkItem{
			"no ID":                           newWorkItem("", "x"),
			"no repository":                   with(func(item *repository.WorkItem) { item.Repository = repository.CodeRepository{} }),
			"unnamed repository":              with(func(item *repository.WorkItem) { item.Repository.Name = "" }),
			"Linked Issue without a number":   with(func(item *repository.WorkItem) { item.Issue.Number = 0 }),
			"Linked Issue without an ID":      with(func(item *repository.WorkItem) { item.Issue.ID = 0 }),
			"no title and description":        with(func(item *repository.WorkItem) { item.Texts = nil }),
			"no title":                        with(func(item *repository.WorkItem) { item.Texts[0].Title = "" }),
			"no author":                       with(func(item *repository.WorkItem) { item.Texts[0].Author.Name = "" }),
			"unknown kind of author":          with(func(item *repository.WorkItem) { item.Texts[0].Author.Kind = "ROBOT" }),
			"no time":                         with(func(item *repository.WorkItem) { item.Texts[0].At = time.Time{} }),
			"chosen number":                   with(func(item *repository.WorkItem) { item.Number = 1 }),
			"Attempt of an unstored snapshot": withAttempt(repositories, t, newWorkItem("work-item-1", "x"), repository.AttemptActive),
		} {
			if _, err := repositories.WorkItems.Create(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("%s: Create() error = %v, want ErrInvalid", name, err)
			}
		}
		if _, err := repositories.WorkItems.Get(t.Context(), "work-item-1"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Get() after rejected creations error = %v, want ErrNotFound", err)
		}
	})
	// A second binding never replaces the first (Q9): creating a Work Item
	// that exists returns the stored one, so the coordinator can tell a
	// repeated binding from a conflicting one.
	t.Run("CreateOfAnExistingWorkItemReturnsTheStoredOne", func(t *testing.T) {
		repositories := open(t)
		stored, err := repositories.WorkItems.Create(t.Context(), newWorkItem("work-item-1", "x"))
		if err != nil {
			t.Fatal(err)
		}
		for _, workflow := range []string{"y", "x"} {
			existing, err := repositories.WorkItems.Create(t.Context(), newWorkItem("work-item-1", workflow))
			if !errors.Is(err, repository.ErrExists) {
				t.Fatalf("Create() of an existing Work Item bound to %s error = %v, want ErrExists", workflow, err)
			}
			wantWorkItem(t, "Create() of an existing Work Item", existing, stored)
		}
		got, err := repositories.WorkItems.Get(t.Context(), "work-item-1")
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get()", got, stored)
	})
	t.Run("GetAndSaveOfAnUnknownWorkItemAreNotFound", func(t *testing.T) {
		repositories := open(t)
		if _, err := repositories.WorkItems.Get(t.Context(), "work-item-1"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Get() error = %v, want ErrNotFound", err)
		}
		item := newWorkItem("work-item-1", "x")
		item.Revision = 1
		if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Save() error = %v, want ErrNotFound", err)
		}
	})
	t.Run("SaveStoresTheAggregateAtTheNextRevision", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		item = withAttempt(repositories, t, item, repository.AttemptActive)
		saved, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		want := item
		want.Revision = 2
		wantWorkItem(t, "Save()", saved, want)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after Save()", got, want)

		// The active activation records its declaration.
		declare(&got.Attempts[0].Activations[0])
		recorded, err := repositories.WorkItems.Save(t.Context(), timed(got))
		if err != nil {
			t.Fatalf("Save() of the declaration error = %v", err)
		}
		want = got
		want.Revision = 3
		wantWorkItem(t, "Save() of the declaration", recorded, want)

		// The activation ends with its outcome and the Attempt completes.
		got = recorded
		got.Attempts[0].Activations[0].State = repository.ActivationEnded
		got.Attempts[0].State = repository.AttemptCompleted
		completed, err := repositories.WorkItems.Save(t.Context(), got)
		if err != nil {
			t.Fatalf("Save() of the completed Attempt error = %v", err)
		}
		want = got
		want.Revision = 4
		wantWorkItem(t, "Save() of the completed Attempt", completed, want)
	})
	t.Run("SaveRejectsAStaleRevision", func(t *testing.T) {
		repositories := open(t)
		loaded := create(t, repositories, "work-item-1")
		first := withAttempt(repositories, t, loaded, repository.AttemptActive)
		saved, err := repositories.WorkItems.Save(t.Context(), first)
		if err != nil {
			t.Fatal(err)
		}
		second := loaded
		second.Participants = []repository.Participant{{ID: "participant-reviewer", Profile: "reviewer", SessionID: "session-reviewer"}}
		if _, err := repositories.WorkItems.Save(t.Context(), second); !errors.Is(err, repository.ErrStale) {
			t.Fatalf("Save() from a stale revision error = %v, want ErrStale", err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), loaded.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after a stale Save()", got, saved)
	})
	t.Run("ConcurrentSavesFromOneRevisionHaveOneWinner", func(t *testing.T) {
		repositories := open(t)
		loaded := create(t, repositories, "work-item-1")
		const writers = 8
		var wait sync.WaitGroup
		results := make([]error, writers)
		for writer := range writers {
			wait.Add(1)
			go func() {
				defer wait.Done()
				item := cloneWorkItem(loaded)
				item.Participants = []repository.Participant{{ID: fmt.Sprintf("participant-%d", writer), Profile: "developer", SessionID: fmt.Sprintf("session-%d", writer)}}
				_, results[writer] = repositories.WorkItems.Save(context.Background(), item)
			}()
		}
		wait.Wait()
		winners := 0
		for _, err := range results {
			switch {
			case err == nil:
				winners++
			case !errors.Is(err, repository.ErrStale):
				t.Errorf("concurrent Save() error = %v, want nil or ErrStale", err)
			}
		}
		if winners != 1 {
			t.Fatalf("%d concurrent Saves from one revision succeeded, want exactly one", winners)
		}
		if got, err := repositories.WorkItems.Get(t.Context(), loaded.ID); err != nil || got.Revision != 2 || len(got.Participants) != 1 {
			t.Fatalf("Get() after concurrent Saves = (%+v, %v), want the winner's aggregate at revision 2", got, err)
		}
	})
	t.Run("GetReturnsCopies", func(t *testing.T) {
		repositories := open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		saved, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatal(err)
		}
		want := cloneWorkItem(saved)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		got.Texts[0].Title = "changed"
		got.Attempts[0].Activations[0].Stage = "changed"
		got.Attempts[0].State = repository.AttemptCompleted
		got.Participants[0].SessionID = "changed"
		saved.Attempts[0].Definition = "changed"
		item.Participants[0].Profile = "changed"
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after callers changed their copies", again, want)
	})
	runChangeProposalAssociation(t, binding)
	runEventsAndEffects(t, binding)
	runWaits(t, binding)
	runClosedWaits(t, binding)
	runWorkItemInvariants(t, binding)
	runIdentity(t, binding)
	runSettling(t, binding)
	runHandoff(t, binding)
	runFailedEffectsAfterHandoff(t, binding)
	runStopLane(t, binding)
	runStopLaneR4(t, binding)
	runStageRoles(t, binding)
	runStageOutput(t, binding)
	runPublishedRevision(t, binding)
	runStateTimes(t, binding)
	runListing(t, binding)
	runInbox(t, binding)
	runUsers(t, binding)
	runInstalled(t, binding)
	runModelCalls(t, binding)
}

// runWorkItemInvariants checks that Save rejects every change that breaks an
// invariant of the aggregate with ErrInvalid and stores nothing.
func runWorkItemInvariants(t *testing.T, binding Binding) {
	open := binding.Open
	for _, tc := range []struct {
		name string
		// start is the stored aggregate the change applies to.
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		// The Workflow changes only in the write that starts the next Attempt
		// (rebinding.go; UI-Q28), whatever the state of the latest one, and
		// never while the Work Item is closed.
		// What the Work Item is never changes (UI-Q2, Q3, Q5, Q15).
		{"WorkflowIsImmutableWhileOpen", nil, func(item *repository.WorkItem) { item.Workflow = "y" }},
		{"WorkflowIsImmutableWhileAnAttemptIsActive", activeAttempt, func(item *repository.WorkItem) { item.Workflow = "y" }},
		{"WorkflowIsImmutableAfterACompletedAttempt", completedAttempt, func(item *repository.WorkItem) { item.Workflow = "y" }},
		{"WorkflowIsImmutableWhileClosed", closedWorkItem, func(item *repository.WorkItem) { item.Workflow = "y" }},
		{"NumberIsImmutable", nil, func(item *repository.WorkItem) { item.Number++ }},
		{"RepositoryIsImmutable", nil, func(item *repository.WorkItem) { item.Repository.ID++ }},
		{"LinkedIssueIsImmutable", nil, func(item *repository.WorkItem) { item.Issue = issueOf(2) }},
		{"TextsAreImmutable", nil, func(item *repository.WorkItem) { item.Texts[0].Title = "Another title" }},
		{"AnInvalidConversationEntry", nil, func(item *repository.WorkItem) { item.Entries = []repository.Entry{{Kind: repository.EntryMessage}} }},
		// Attempts are numbered 1, 2, ... and never removed or renumbered.
		{"AttemptsStartAtOne", nil, func(item *repository.WorkItem) {
			item.Attempts = []repository.Attempt{attempt(2, testDefinition.Hash, repository.AttemptActive)}
		}},
		{"AttemptsAreConsecutive", completedAttempt, func(item *repository.WorkItem) {
			item.Attempts = append(item.Attempts, attemptOf(3, testDefinition.Hash, repository.AttemptActive, "3"))
		}},
		{"AttemptsAreNeverRemoved", completedAttempt, func(item *repository.WorkItem) { item.Attempts = nil }},
		// At most one Attempt is active, and only the latest (Q11, Q15).
		{"OneActiveAttempt", endedActivation, func(item *repository.WorkItem) {
			item.Attempts = append(item.Attempts, attemptOf(2, testDefinition.Hash, repository.AttemptActive, "2"))
		}},
		{"OnlyTheLatestAttemptIsActive", endedActivation, func(item *repository.WorkItem) {
			item.Attempts = append(item.Attempts, attemptOf(2, testDefinition.Hash, repository.AttemptCompleted, "2"))
		}},
		{"UnknownAttemptState", nil, func(item *repository.WorkItem) {
			item.Attempts = []repository.Attempt{attempt(1, testDefinition.Hash, "PAUSED")}
		}},
		// Every activation of an Attempt uses its snapshot (Q8): the snapshot
		// must be stored, and the Attempt never changes it.
		{"AttemptNamesAStoredSnapshot", nil, func(item *repository.WorkItem) {
			item.Attempts = []repository.Attempt{attempt(1, snapshotOf(`{"name":"unstored"}`).Hash, repository.AttemptActive)}
		}},
		{"AttemptDefinitionIsImmutable", activeAttempt, func(item *repository.WorkItem) { item.Attempts[0].Definition = otherDefinition.Hash }},
		{"AttemptSourceCommitIsImmutable", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].SourceCommit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}},
		// COMPLETED is final (Q28).
		{"CompletedAttemptStaysCompleted", completedAttempt, func(item *repository.WorkItem) { item.Attempts[0].State = repository.AttemptActive }},
		{"CompletedAttemptGetsNoActivation", completedAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations = append(item.Attempts[0].Activations, activation("activation-2", "turn-request-2", repository.ActivationEnded))
		}},
		{"CompletedAttemptHasNoActiveActivation", activeAttempt, func(item *repository.WorkItem) { item.Attempts[0].State = repository.AttemptCompleted }},
		// At most one active activation per Work Item (Q15).
		{"OneActiveActivation", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations = append(item.Attempts[0].Activations, activation("activation-2", "turn-request-2", repository.ActivationActive))
		}},
		{"UnknownActivationState", nil, func(item *repository.WorkItem) {
			item.Attempts = []repository.Attempt{attempt(1, testDefinition.Hash, repository.AttemptActive)}
			item.Attempts[0].Activations[0].State = "WAITING"
		}},
		{"ActivationIDsAreUnique", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State = repository.ActivationEnded
			item.Attempts[0].Activations = append(item.Attempts[0].Activations, activation("activation-1", "turn-request-2", repository.ActivationActive))
		}},
		{"TurnRequestIDsAreUnique", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State = repository.ActivationEnded
			item.Attempts[0].Activations = append(item.Attempts[0].Activations, activation("activation-2", "turn-request-1", repository.ActivationActive))
		}},
		{"ActivationsNeedIdentityAndStage", nil, func(item *repository.WorkItem) {
			item.Attempts = []repository.Attempt{attempt(1, testDefinition.Hash, repository.AttemptActive)}
			item.Attempts[0].Activations[0].Stage = ""
		}},
		{"ActivationsAreNeverRemoved", activeAttempt, func(item *repository.WorkItem) { item.Attempts[0].Activations = nil }},
		{"ActivationIdentityIsImmutable", activeAttempt, func(item *repository.WorkItem) { item.Attempts[0].Activations[0].Stage = "review" }},
		{"EndedActivationStaysEnded", endedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State = repository.ActivationActive
		}},
		{"EndedActivationKeepsItsOutcome", endedActivation, func(item *repository.WorkItem) { item.Attempts[0].Activations[0].Outcome = "blocked" }},
		// A declaration is recorded whole, with its verified head, summary,
		// and operation, and never changes once recorded (C2, C3).
		{"OutcomeNeedsItsOperation", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].OutcomeOperation = ""
		}},
		{"OutcomeNeedsItsSummary", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].OutcomeSummary = ""
		}},
		{"DeclarationDetailsNeedAnOutcome", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].Outcome = ""
		}},
		{"RecordedOutcomeIsImmutable", declaredOutcome, func(item *repository.WorkItem) { item.Attempts[0].Activations[0].Outcome = "opened" }},
		{"RecordedOutcomeHeadIsImmutable", declaredOutcome, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].OutcomeHead = "dddddddddddddddddddddddddddddddddddddddd"
		}},
		{"RecordedOutcomeSummaryIsImmutable", declaredOutcome, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].OutcomeSummary = "Something else."
		}},
		{"RecordedOutcomeOperationIsImmutable", declaredOutcome, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].OutcomeOperation = "operation-2"
		}},
		{"RecordedDeclarationIsNeverCleared", declaredOutcome, func(item *repository.WorkItem) {
			activation := &item.Attempts[0].Activations[0]
			activation.Outcome, activation.OutcomeHead, activation.OutcomeSummary, activation.OutcomeOperation = "", "", "", ""
		}},
		// One Participant per (Workflow, Agent Profile), whose Agent Session
		// never changes (Q22).
		{"OneParticipantPerProfile", activeAttempt, func(item *repository.WorkItem) {
			item.Participants = append(item.Participants, repository.Participant{ID: "participant-2", Profile: "developer", SessionID: "session-2"})
		}},
		{"ParticipantIDsAreUnique", activeAttempt, func(item *repository.WorkItem) {
			item.Participants = append(item.Participants, repository.Participant{ID: "participant-developer", Profile: "reviewer", SessionID: "session-2"})
		}},
		{"ParticipantSessionIsImmutable", activeAttempt, func(item *repository.WorkItem) { item.Participants[0].SessionID = "session-2" }},
		{"ParticipantsAreNeverRemoved", activeAttempt, func(item *repository.WorkItem) { item.Participants = nil }},
		{"ParticipantsNeedIdentity", nil, func(item *repository.WorkItem) {
			item.Participants = []repository.Participant{{Profile: "developer", SessionID: "session-1"}}
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := open(t)
			item := create(t, repositories, "work-item-1")
			if tc.start != nil {
				item = tc.start(repositories, t, item)
			}
			before := cloneWorkItem(item)
			changed := cloneWorkItem(item)
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", got, before)
		})
	}
	runFencedSaves(t, binding)
	runRebinding(t, binding)
	runParticipantBindings(t, binding)
	// The positive counterparts: a new Attempt may start after a completed
	// one, keeping the Participants and their Sessions across Attempts (Q22).
	t.Run("SaveAcceptsANewAttemptAfterACompletedOne", func(t *testing.T) {
		repositories := open(t)
		item := completedAttempt(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts = append(item.Attempts, attemptOf(2, otherDefinition.Hash, repository.AttemptActive, "2"))
		item.Participants = append(item.Participants, repository.Participant{ID: "participant-reviewer", Profile: "reviewer", SessionID: "session-reviewer"})
		saved, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() error = %v", err)
		}
		want := item
		want.Revision = item.Revision + 1
		wantWorkItem(t, "Save()", saved, want)
	})
}

// The two Definition snapshots the tests' Attempts name.
var (
	testDefinition  = snapshotOf(`{"name":"x","stages":{"development":{"profile":"developer"}},"version":1}`)
	otherDefinition = snapshotOf(`{"name":"x","stages":{"development":{"profile":"implementer"}},"version":1}`)
)

func snapshotOf(canonical string) repository.DefinitionSnapshot {
	digest := sha256.Sum256([]byte(canonical))
	return repository.DefinitionSnapshot{Hash: hex.EncodeToString(digest[:]), Canonical: []byte(canonical)}
}

func upper(value string) string {
	out := []byte(value)
	for index, character := range out {
		if character >= 'a' && character <= 'f' {
			out[index] = character - 'a' + 'A'
		}
	}
	return string(out)
}

// widgets is the repository of the suite's Work Items.
var widgets = repository.CodeRepository{ID: 9123, Owner: "acme", Name: "widgets"}

// issueOf is the Linked Issue numbered number of widgets.
func issueOf(number int) repository.LinkedIssue {
	return repository.LinkedIssue{ID: int64(1000 + number), Number: int64(number)}
}

// workItemOf is a new Work Item of the Issue numbered issue.
func workItemOf(id, workflow string, issue int) repository.WorkItem {
	return repository.WorkItem{ID: id, Repository: widgets, Issue: issueOf(issue), Workflow: workflow, Texts: []repository.TextRevision{{
		Title: "Add a greeting", Description: "Greet new contributors.\n",
		Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "4101"},
		At:     time.Date(2026, 9, 1, 12, 0, 0, 123456000, time.UTC),
	}}}
}

// newWorkItem is a new Work Item of an Issue of its own, which its ID
// chooses.
func newWorkItem(id, workflow string) repository.WorkItem {
	return workItemOf(id, workflow, 10000+int(crc32.ChecksumIEEE([]byte(id))%1000000))
}

func create(t *testing.T, repositories repository.Repositories, id string) repository.WorkItem {
	t.Helper()
	for _, snapshot := range []repository.DefinitionSnapshot{testDefinition, otherDefinition} {
		if err := repositories.Snapshots.Put(t.Context(), snapshot); err != nil {
			t.Fatal(err)
		}
	}
	created, err := repositories.WorkItems.Create(t.Context(), newWorkItem(id, "x"))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return created
}

// attempt is Attempt number in state with the development activation
// activation-1 of Turn request turn-request-1, active exactly when the
// Attempt is.
func attempt(number int, definition string, state repository.AttemptState) repository.Attempt {
	return attemptOf(number, definition, state, "1")
}

// attemptOf is attempt with the activation activation-<suffix> of Turn
// request turn-request-<suffix>.
func attemptOf(number int, definition string, state repository.AttemptState, suffix string) repository.Attempt {
	activationState := repository.ActivationActive
	if state != repository.AttemptActive {
		activationState = repository.ActivationEnded
	}
	return repository.Attempt{
		Number: number, Definition: definition, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", State: state,
		Activations: []repository.Activation{activation("activation-"+suffix, "turn-request-"+suffix, activationState)},
	}
}

func activation(id, turnRequestID string, state repository.ActivationState) repository.Activation {
	return repository.Activation{
		ID: id, Stage: "development", Trigger: "workflow.started", State: state,
		Participant: "participant-developer", TurnRequestID: turnRequestID,
	}
}

// withAttempt adds Attempt 1 in state with its development activation and
// the developer Participant to item, without saving it.
func withAttempt(_ repository.Repositories, _ *testing.T, item repository.WorkItem, state repository.AttemptState) repository.WorkItem {
	item = cloneWorkItem(item)
	item.Attempts = append(item.Attempts, attempt(1, testDefinition.Hash, state))
	item.Participants = append(item.Participants, repository.Participant{ID: "participant-developer", Profile: "developer", SessionID: "session-developer"})
	return item
}

// timed is item with the time of the declarations that saving it records.
func timed(item repository.WorkItem) repository.WorkItem {
	item.DeclaredAt = stateTimesEpoch
	return item
}

func saved(t *testing.T, repositories repository.Repositories, item repository.WorkItem) repository.WorkItem {
	t.Helper()
	stored, err := repositories.WorkItems.Save(t.Context(), timed(item))
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	return stored
}

// activeAttempt stores Attempt 1, active, with its active activation.
func activeAttempt(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	return saved(t, repositories, withAttempt(repositories, t, item, repository.AttemptActive))
}

// endedActivation stores Attempt 1, active, whose activation ended with the
// outcome published.
func endedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	declare(&item.Attempts[0].Activations[0])
	return saved(t, repositories, item)
}

// declaredOutcome stores Attempt 1, active, whose active activation recorded
// the declaration of the outcome published.
func declaredOutcome(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	declare(&item.Attempts[0].Activations[0])
	return saved(t, repositories, item)
}

// declare records the declaration of the outcome published on activation.
func declare(activation *repository.Activation) {
	activation.Outcome = "published"
	activation.OutcomeHead = "cccccccccccccccccccccccccccccccccccccccc"
	activation.OutcomeSummary = "Added the greeting."
	activation.OutcomeOperation = "operation-1"
}

// completedAttempt stores Attempt 1, completed after its activation ended.
func completedAttempt(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = endedActivation(repositories, t, item)
	item.Attempts[0].State = repository.AttemptCompleted
	return saved(t, repositories, item)
}

func cloneWorkItem(item repository.WorkItem) repository.WorkItem {
	item.Texts = slices.Clone(item.Texts)
	item.Attempts = slices.Clone(item.Attempts)
	for index := range item.Attempts {
		item.Attempts[index].Activations = slices.Clone(item.Attempts[index].Activations)
	}
	item.Participants = slices.Clone(item.Participants)
	return item
}

// wantWorkItem compares Work Items field by field.
func wantWorkItem(t *testing.T, what string, got, want repository.WorkItem) {
	t.Helper()
	if got.Number != want.Number || got.Repository != want.Repository || got.Issue != want.Issue {
		t.Errorf("%s: (Number, Repository, Issue) = (%d, %+v, %+v), want (%d, %+v, %+v)", what, got.Number, got.Repository, got.Issue, want.Number, want.Repository, want.Issue)
	}
	if !slices.EqualFunc(got.Texts, want.Texts, func(left, right repository.TextRevision) bool {
		return left.At.Equal(right.At) && left.Updated.Equal(right.Updated) && left.Title == right.Title && left.Description == right.Description && left.Author == right.Author
	}) {
		t.Errorf("%s: Texts = %+v, want %+v", what, got.Texts, want.Texts)
	}
	if got.ID != want.ID || got.Workflow != want.Workflow || got.Revision != want.Revision {
		t.Errorf("%s: (ID, Workflow, Revision) = (%q, %q, %d), want (%q, %q, %d)", what, got.ID, got.Workflow, got.Revision, want.ID, want.Workflow, want.Revision)
	}
	if !equalOrEmpty(got.Attempts, want.Attempts) {
		t.Errorf("%s: Attempts = %+v, want %+v", what, got.Attempts, want.Attempts)
	}
	if !equalOrEmpty(got.Participants, want.Participants) {
		t.Errorf("%s: Participants = %+v, want %+v", what, got.Participants, want.Participants)
	}
}

// equalOrEmpty compares slices deeply, treating nil and empty as equal at
// every level.
func equalOrEmpty[T any](got, want []T) bool {
	if len(got) == 0 && len(want) == 0 {
		return true
	}
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if attempt, ok := any(got[index]).(repository.Attempt); ok {
			wanted := any(want[index]).(repository.Attempt)
			activations, wantedActivations := attempt.Activations, wanted.Activations
			attempt.Activations, wanted.Activations = nil, nil
			if !reflect.DeepEqual(attempt, wanted) || !equalOrEmpty(activations, wantedActivations) {
				return false
			}
			continue
		}
		if !reflect.DeepEqual(got[index], want[index]) {
			return false
		}
	}
	return true
}

// fence is a Turn execution's authority whose validation the test controls:
// the fence of ControlledExecution.
type fence struct {
	mutex sync.Mutex
	err   error
}

func (fence *fence) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{Key: execution.Key{AssignmentID: "participant-developer", AgentSessionID: "session-developer", AgentTurnID: "turn-1", ExecutionEpoch: 1}}
}

func (fence *fence) Validate(context.Context) error {
	fence.mutex.Lock()
	defer fence.mutex.Unlock()
	return fence.err
}

// runFencedSaves checks SaveFenced: a write fenced by a live execution's
// authority, which an execution that lost its lease can no longer make
// (review fix C2). The authority is the binding's own (V1 PostgreSQL part):
// a durable binding re-checks its platform's durable authority state, so a
// fence that only reports itself valid would prove nothing.
func runFencedSaves(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("SaveFencedStoresWhileTheFenceHolds", func(t *testing.T) {
		repositories := open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		declare(&item.Attempts[0].Activations[0])
		live, _ := binding.Execution(t, repositories)
		stored, err := repositories.WorkItems.SaveFenced(t.Context(), timed(item), live)
		if err != nil {
			t.Fatalf("SaveFenced() error = %v", err)
		}
		want := item
		want.Revision = item.Revision + 1
		wantWorkItem(t, "SaveFenced()", stored, want)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after SaveFenced()", got, want)
	})
	t.Run("SaveFencedStoresNothingOnceTheFenceIsLost", func(t *testing.T) {
		repositories := open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		before := cloneWorkItem(item)
		declare(&item.Attempts[0].Activations[0])
		lost, lose := binding.Execution(t, repositories)
		lose()
		if _, err := repositories.WorkItems.SaveFenced(t.Context(), timed(item), lost); !errors.Is(err, execution.ErrAuthorityLost) {
			t.Fatalf("SaveFenced() error = %v, want the fence's ErrAuthorityLost", err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after a fenced-out SaveFenced()", got, before)
	})
	t.Run("SaveFencedKeepsTheRulesOfSave", func(t *testing.T) {
		repositories := open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		live, _ := binding.Execution(t, repositories)
		stale := cloneWorkItem(item)
		stale.Revision--
		declare(&stale.Attempts[0].Activations[0])
		if _, err := repositories.WorkItems.SaveFenced(t.Context(), stale, live); !errors.Is(err, repository.ErrStale) {
			t.Errorf("SaveFenced() of a stale revision error = %v, want ErrStale", err)
		}
		invalid := cloneWorkItem(item)
		invalid.Attempts[0].Activations[0].Outcome = "published"
		if _, err := repositories.WorkItems.SaveFenced(t.Context(), invalid, live); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("SaveFenced() of a declaration without its operation error = %v, want ErrInvalid", err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get() after rejected SaveFenced()", got, item)
	})
}
