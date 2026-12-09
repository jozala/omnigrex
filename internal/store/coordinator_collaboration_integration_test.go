//go:build integration

package store_test

// Phase-two slice V6 review fix round 1 (C3): the live Turns of the
// PostgreSQL platform that the repository conformance suite's
// Collaboration tests use (repositorytest.Turns): Participants owned by the
// configurable coordinator's Work Item, each with a claimed Turn whose
// registration-bound ledger is the fence of its collaboration records and
// holds its in-flight reservations.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/store"
)

// coordinatorTurns starts claimed Turns of Participants of the Work Item
// on the PostgreSQL platform of the test's database in databases.
func coordinatorTurns(databases *sync.Map) repositorytest.Turns {
	return func(t *testing.T, _ repository.Repositories, workItem, _ string) repositorytest.Turn {
		t.Helper()
		opened, found := databases.Load(t)
		if !found {
			t.Fatal("Turns() before Open() in the same test")
		}
		database := opened.(coordinatorDatabase)
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		next, _ := coordinatorFixtureSessions.LoadOrStore(database.pool, new(int))
		number := next.(*int)
		*number++
		fixture := seedWorkItemSession(t, database.pool, 900+*number, workItem)
		turn, err := prepareFixtureAgentTurn(t, database.database, database.pool, ctx, fixture.turnSpec())
		if err != nil {
			t.Fatalf("submit the fixture Turn: %v", err)
		}
		if err := prioritizeFixtureJob(database.pool, ctx, agentTurnExecutionJob(t, database.pool, ctx, turn).ID, store.AgentTurnQueue, store.RunAgentTurnJobKind); err != nil {
			t.Fatal(err)
		}
		captured := &capturedExecutions{}
		claim, claimed, err := database.database.TurnSource(captured).Claim(ctx, "coordinator-collaboration", time.Minute, 100)
		if err != nil || !claimed || len(captured.executed) != 1 || captured.executed[0].Key.AgentTurnID != turn.ID {
			t.Fatalf("claim the fixture Turn = (%+v, %t, %v), executions %+v", claim, claimed, err, captured.executed)
		}
		if err := claim.Turn.OpenMutationAdmission(ctx); err != nil {
			t.Fatalf("open the fixture Turn's mutation admission: %v", err)
		}
		ledger := captured.executed[0].Ledger
		return repositorytest.Turn{
			Participant: fixture.assignmentID, ID: turn.ID, Fence: ledger,
			Reserve: func(t *testing.T, tool string, arguments map[string]any) string {
				t.Helper()
				operation := uuid.NewString()
				arguments["operation_id"] = operation
				encoded, err := json.Marshal(arguments)
				if err != nil {
					t.Fatal(err)
				}
				reservation, err := ledger.ReserveMutation(t.Context(), mcp.MutationRequest{
					OperationID: operation, ToolName: tool, Arguments: encoded,
					Metadata: mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: workItem},
				})
				if err != nil {
					t.Fatalf("reserve %s: %v", tool, err)
				}
				if err := ledger.StartMutation(t.Context(), reservation.ID); err != nil {
					t.Fatalf("start %s: %v", tool, err)
				}
				return reservation.ID
			},
		}
	}
}

// seedWorkItemSession seeds an active Agent Session of a Participant owned
// by the configurable coordinator's Work Item, as provisioning leaves it.
func seedWorkItemSession(t *testing.T, pool *pgxpool.Pool, number int, workItem string) agentFixture {
	t.Helper()
	fixture := agentFixture{
		owner:        store.Owner{Kind: coordinator.OwnerKind, ID: workItem},
		assignmentID: fmt.Sprintf("40000000-0000-4000-8000-%012d", number*10+3),
		sessionID:    fmt.Sprintf("40000000-0000-4000-8000-%012d", number*10+4),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	binding := fixtureRuntimeBinding()
	path := "assignment-" + fixture.assignmentID + "/runtime-state"
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, fixture.assignmentID, fixture.owner.Kind, fixture.owner.ID,
		binding.Name, binding.Version, binding.ContentSHA256, binding.Image, path); err != nil {
		t.Fatalf("seed Agent Participant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_session_id, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status, runtime_capabilities
)
VALUES ($1, $2, 1, $3, $4, $5, $6, $7, $8, $9, $10)`, fixture.sessionID, fixture.assignmentID, fixture.sessionID,
		binding.Name, binding.Version, binding.ContentSHA256, binding.Image, path, store.AgentSessionActive,
		json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)); err != nil {
		t.Fatalf("seed Agent Session: %v", err)
	}
	return fixture
}
