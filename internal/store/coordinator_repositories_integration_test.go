//go:build integration

package store_test

// Phase-two plan sections 3.13 and 8 (Q21, Q23), V1 PostgreSQL part: the
// configurable coordinator's repositories bound to PostgreSQL pass the same
// conformance suite as the memory binding, and the fenced write that records
// a Turn's declaration (SaveFenced) re-checks the execution's authority
// inside its own transaction against the platform's durable lease, so an
// execution that lost its lease records nothing.
//
// Expected PostgreSQL API, written before it exists:
//
//	// CoordinatorRepositories binds the configurable coordinator's
//	// repositories (internal/coordinator/repository) to the Store's
//	// database: provider-neutral coordinator tables in the same database
//	// as the execution platform, so SaveFenced re-checks a Turn
//	// execution's authority in the write's own transaction.
//	func (*Store) CoordinatorRepositories() repository.Repositories
//
// The fence the coordinator passes to SaveFenced is the registration-bound
// mutation ledger of the claimed execution (TurnExecution.Ledger), so these
// tests use exactly that fence. SaveFenced may identify the claim from the
// fence's authority (Participant, Session, Turn, execution epoch, and
// control revision) or obtain a transactional hold from the platform
// adapter; either way, a fence that merely reports itself valid never
// stands in for the in-transaction check (execution.AuthorityFence).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// TestPostgresCoordinatorRepositoriesConform runs the coordinator repository
// conformance suite on PostgreSQL, each test on its own clean database, with
// the fences of real claimed Turns of the PostgreSQL platform.
func TestPostgresCoordinatorRepositoriesConform(t *testing.T) {
	t.Parallel()
	var databases sync.Map // *testing.T -> coordinatorDatabase
	binding := repositorytest.Binding{
		Open: func(t *testing.T) repository.Repositories {
			// Every subtest starts by opening its own database, and some open more.
			if _, opened := databases.Load(t); !opened {
				t.Parallel()
			}
			database, pool := openCleanStore(t, conformanceRoute)
			databases.Store(t, coordinatorDatabase{database: database, pool: pool})
			return database.CoordinatorRepositories()
		},
		Execution: func(t *testing.T, _ repository.Repositories) (execution.AuthorityFence, func()) {
			opened, found := databases.Load(t)
			if !found {
				t.Fatal("Execution() before Open() in the same test")
			}
			database := opened.(coordinatorDatabase)
			return claimedExecution(t, database.database, database.pool)
		},
		Turns: coordinatorTurns(&databases),
	}
	repositorytest.Run(t, binding)
	t.Run("ProjectionAndGrants", func(t *testing.T) { repositorytest.RunProjectionAndGrants(t, binding) })
	t.Run("ChecksEvaluation", func(t *testing.T) { repositorytest.RunChecksEvaluation(t, binding) })
}

// The database itself keeps what identifies a Review that was given on the
// Code Host, whose evidence it is, and what it judged: only its text changes,
// with the edit there (UI-Q6, Q25).
func TestPostgresKeepsWhatAReviewJudged(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	item := coordinatorWorkItem(t, repositories)
	if _, err := repositories.Conversation.Record(t.Context(), item.ID, repository.Entry{
		Kind: repository.EntryReview, Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "4101"}, At: time.Now(), Text: "Good.",
		Operation: "review-1", Activation: "activation-1", ChangeProposal: 12, URL: "https://example.test/review", Review: &repository.Review{Verdict: definition.ReviewApproved, Commit: "c1"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{
		"activation_id = 'activation-2'", "change_proposal = 13", "operation = 'review-2'", "url = 'https://example.test/other'", "url = ''",
		`review = '{"verdict":"changes_requested"}'`, "author_name = 'bob'",
	} {
		if _, err := pool.Exec(t.Context(), "UPDATE work_item_conversation SET "+change); err == nil || !strings.Contains(err.Error(), "the entries of a conversation are kept") {
			t.Errorf("UPDATE of %s error = %v, want the refusal of the conversation's guard", change, err)
		}
	}
	if _, err := pool.Exec(t.Context(), "UPDATE work_item_conversation SET text = 'Better.', edited = true"); err != nil {
		t.Errorf("UPDATE of the text error = %v, want none", err)
	}
}

// TestPostgresCoordinatorSaveFencedRechecksTheLeaseInItsTransaction: once
// the execution's lease expired, its fence records nothing, even when the
// fence presented to SaveFenced reports itself valid; so does a fence whose
// authority no claim of the platform holds.
func TestPostgresCoordinatorSaveFencedRechecksTheLeaseInItsTransaction(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	item := coordinatorWorkItem(t, repositories)
	before := item

	live, lose := claimedExecution(t, database, pool)
	lose()
	if err := live.Validate(t.Context()); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Validate() of the expired execution = %v, want ErrAuthorityLost", err)
	}
	for name, fence := range map[string]execution.AuthorityFence{
		"the expired execution's own fence":     live,
		"the expired authority, reported valid": reportedValid{AuthorityFence: live},
		"an authority no claim holds": reportedValid{AuthorityFence: live, authority: &execution.TurnAuthority{
			Key: execution.Key{
				AssignmentID: "40000000-0000-4000-8000-000000000993", AgentSessionID: "40000000-0000-4000-8000-000000000994",
				AgentTurnID: "40000000-0000-4000-8000-000000000995", ExecutionEpoch: 1,
				RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
			},
			ControlRevision: 1,
		}},
	} {
		declaring := cloneDeclaring(item)
		if _, err := repositories.WorkItems.SaveFenced(t.Context(), declaring, fence); !errors.Is(err, execution.ErrAuthorityLost) {
			t.Errorf("%s: SaveFenced() error = %v, want ErrAuthorityLost", name, err)
		}
	}
	got, err := repositories.WorkItems.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != before.Revision || got.Attempts[0].Activations[0].Outcome != "" {
		t.Fatalf("Work Item after fenced-out saves = %+v, want revision %d without a declaration", got, before.Revision)
	}

	// A live execution's fence records the declaration.
	current, _ := claimedExecution(t, database, pool)
	saved, err := repositories.WorkItems.SaveFenced(t.Context(), cloneDeclaring(item), current)
	if err != nil {
		t.Fatalf("SaveFenced() with a live execution error = %v", err)
	}
	if saved.Revision != before.Revision+1 || saved.Attempts[0].Activations[0].OutcomeOperation != "operation-1" {
		t.Fatalf("SaveFenced() with a live execution = %+v, want the declaration at revision %d", saved, before.Revision+1)
	}
}

// A stored revision of a Work Item's title and description, and its Linked
// Issue, never change and are never deleted, whatever writes to the tables
// (UI-Q5, Q15).
func TestPostgresWorkItemRevisionsAndLinkedIssuesNeverChange(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	item := coordinatorWorkItem(t, database.CoordinatorRepositories())
	for _, statement := range []string{
		`UPDATE work_item_revisions SET title = 'Another title' WHERE work_item_id = $1`,
		`DELETE FROM work_item_revisions WHERE work_item_id = $1`,
		`UPDATE work_item_linked_issues SET issue_number = issue_number + 1 WHERE work_item_id = $1`,
		`DELETE FROM work_item_linked_issues WHERE work_item_id = $1`,
	} {
		var refused *pgconn.PgError
		if _, err := pool.Exec(t.Context(), statement, item.ID); !errors.As(err, &refused) || refused.Code != "P0001" {
			t.Errorf("%s: error = %v, want the table's trigger to refuse it", statement, err)
		}
	}
	got, err := database.CoordinatorRepositories().WorkItems.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Issue != item.Issue || !reflect.DeepEqual(got.Texts, item.Texts) {
		t.Errorf("Work Item = %+v with %+v, want the unchanged %+v with %+v", got.Issue, got.Texts, item.Issue, item.Texts)
	}
}

type coordinatorDatabase struct {
	database *store.Store
	pool     *pgxpool.Pool
}

// reportedValid is a fence that reports itself valid: Validate never fails,
// and its authority is the wrapped fence's, or authority when set.
type reportedValid struct {
	execution.AuthorityFence
	authority *execution.TurnAuthority
}

func (fence reportedValid) Authority() execution.TurnAuthority {
	if fence.authority != nil {
		return *fence.authority
	}
	return fence.AuthorityFence.Authority()
}

func (reportedValid) Validate(context.Context) error { return nil }

// capturedExecutions binds every claimed execution to an inert application
// and keeps the execution, as the coordinator receives it.
type capturedExecutions struct {
	mutex    sync.Mutex
	executed []store.TurnExecution
}

func (captured *capturedExecutions) Bind(claimed store.TurnExecution) (turnexecution.TurnApplication, error) {
	captured.mutex.Lock()
	defer captured.mutex.Unlock()
	captured.executed = append(captured.executed, claimed)
	return inertApplication{}, nil
}

var coordinatorFixtureSessions sync.Map // *pgxpool.Pool -> next fixture number

// claimedExecution submits one Turn into a newly seeded Agent Session,
// claims it through the production Turn source, and returns the execution's
// registration-bound ledger, which is the fence the coordinator records
// declarations under, with lose, which expires every lease of the
// execution's authority chain as a lost process leaves it.
func claimedExecution(t *testing.T, database *store.Store, pool *pgxpool.Pool) (execution.AuthorityFence, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	next, _ := coordinatorFixtureSessions.LoadOrStore(pool, new(int))
	number := next.(*int)
	*number++
	fixture := seedAgentSession(t, pool, 900+*number)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatalf("submit the fixture Turn: %v", err)
	}
	if err := prioritizeFixtureJob(pool, ctx, agentTurnExecutionJob(t, pool, ctx, turn).ID, store.AgentTurnQueue, store.RunAgentTurnJobKind); err != nil {
		t.Fatal(err)
	}
	captured := &capturedExecutions{}
	claim, claimed, err := database.TurnSource(captured).Claim(ctx, "coordinator-repositories", time.Minute, 100)
	if err != nil || !claimed || len(captured.executed) != 1 || captured.executed[0].Key.AgentTurnID != turn.ID {
		t.Fatalf("claim the fixture Turn = (%+v, %t, %v), executions %+v", claim, claimed, err, captured.executed)
	}
	ledger := captured.executed[0].Ledger
	if err := ledger.Validate(ctx); err != nil {
		t.Fatalf("Validate() of the live execution = %v", err)
	}
	key := ledger.Authority().Key
	return ledger, func() {
		t.Helper()
		if err := expireCoordinatorExecution(t.Context(), pool, key); err != nil {
			t.Fatal(err)
		}
	}
}

// expireCoordinatorExecution expires every lease of the execution's
// authority chain in PostgreSQL, as a lost process would leave it.
func expireCoordinatorExecution(ctx context.Context, pool *pgxpool.Pool, key execution.Key) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	expired, err := tx.Exec(ctx, `UPDATE agent_turns SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE id = $1 AND execution_epoch = $2 AND lease_expires_at IS NOT NULL`, key.AgentTurnID, key.ExecutionEpoch)
	if err != nil {
		return fmt.Errorf("expire Agent Turn lease: %w", err)
	}
	if expired.RowsAffected() != 1 {
		return errors.New("expire Agent Turn lease: the execution holds no lease")
	}
	for _, statement := range []string{
		`UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE kind = '` + store.RunAgentTurnJobKind + `' AND agent_turn_id = $1 AND execution_epoch = $2 AND status = 'LEASED'`,
		`UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE status = 'LEASED' AND job_id IN (SELECT id FROM jobs WHERE kind = '` + store.RunAgentTurnJobKind + `' AND agent_turn_id = $1 AND execution_epoch = $2)`,
		`UPDATE agent_turn_slots SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE agent_turn_id = $1 AND execution_epoch = $2`,
	} {
		if _, err := tx.Exec(ctx, statement, key.AgentTurnID, key.ExecutionEpoch); err != nil {
			return fmt.Errorf("expire execution lease: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// coordinatorSnapshot is the Definition snapshot of coordinatorWorkItem.
var coordinatorSnapshot = func() repository.DefinitionSnapshot {
	canonical := `{"name":"x","stages":{"development":{"profile":"developer"}},"version":1}`
	return repository.DefinitionSnapshot{Hash: sha256Hex(canonical), Canonical: []byte(canonical)}
}()

// storedRepository is the repository of the Work Items of these tests.
var storedRepository = repository.CodeRepository{ID: 9123, Owner: "acme", Name: "widgets"}

// storedTexts is the first revision of the title and description of a Work
// Item of these tests.
func storedTexts() []repository.TextRevision {
	return []repository.TextRevision{{
		Title: "Add a greeting", Description: "Greet new contributors.", At: time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC),
		Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "4101"},
	}}
}

// coordinatorWorkItem stores a Work Item bound to Workflow x with an active
// Attempt whose development activation has not declared yet.
func coordinatorWorkItem(t *testing.T, repositories repository.Repositories) repository.WorkItem {
	t.Helper()
	if err := repositories.Snapshots.Put(t.Context(), coordinatorSnapshot); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	created, err := repositories.WorkItems.Create(t.Context(), repository.WorkItem{
		ID: "work-item-1", Repository: storedRepository, Issue: repository.LinkedIssue{ID: 1001, Number: 1}, Texts: storedTexts(), Workflow: "x",
		Attempts: []repository.Attempt{{
			Number: 1, Definition: coordinatorSnapshot.Hash, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", State: repository.AttemptActive,
			Activations: []repository.Activation{{
				ID: "activation-1", Stage: "development", Trigger: "workflow.started", State: repository.ActivationActive,
				Participant: "participant-developer", TurnRequestID: "turn-request-1",
			}},
		}},
		Participants: []repository.Participant{{ID: "participant-developer", Profile: "developer", SessionID: "session-developer"}},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return created
}

// cloneDeclaring is item with the declaration of the outcome published on
// its activation.
func cloneDeclaring(item repository.WorkItem) repository.WorkItem {
	declaring := item.Clone()
	activation := &declaring.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeHead = "published", "cccccccccccccccccccccccccccccccccccccccc"
	activation.OutcomeSummary, activation.OutcomeOperation = "Added the greeting.", "operation-1"
	declaring.DeclaredAt = time.Now()
	return declaring
}

func sha256Hex(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}
