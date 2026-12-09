//go:build integration

package store_test

// Phase-two slice V6 after merging V3: a Human Handoff closes the open wait
// of its activation (decision 0076). In the database itself a wait changes
// from open to closed once and never again: a closed wait is never
// reopened, continued, or deleted, and WorkItems.Answered never reports a
// Work Item for a closed wait, whatever its activation's state.

import (
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// storeWaiting stores the declaration needs_input of the Work Item's one
// activation and moves it to an open wait, as settlement does.
func storeWaiting(t *testing.T, repositories repository.Repositories, item repository.WorkItem) repository.WorkItem {
	t.Helper()
	ctx := t.Context()
	declared := item.Clone()
	activation := &declared.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
	declared, err := repositories.WorkItems.Save(ctx, declared)
	if err != nil {
		t.Fatalf("record the declaration: %v", err)
	}
	waiting := declared.Clone()
	activation = &waiting.Attempts[0].Activations[0]
	waiting.Waits = append(waiting.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: "agent-turn-1",
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	})
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
	waiting, err = repositories.WorkItems.Save(ctx, waiting)
	if err != nil {
		t.Fatalf("begin the wait: %v", err)
	}
	return waiting
}

// A Human Handoff's write closes the wait; the database then refuses to
// reopen it, to close it again, to continue it, or to delete it.
func TestCoordinatorWaitsCloseOnceAndNeverReopen(t *testing.T) {
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	ctx := t.Context()
	waiting := storeWaiting(t, repositories, coordinatorWorkItem(t, repositories))

	closed := waiting.Clone()
	closed.Attempts[0].Activations[0].State = repository.ActivationEnded
	closed.Attempts[0].State = repository.AttemptHumanHandoff
	closed.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffTurnFailed, Activation: "activation-1", Detail: "The Turn failed."}
	closed.Waits[0].Closed = true
	if _, err := repositories.WorkItems.Save(ctx, closed); err != nil {
		t.Fatalf("close the wait with the Human Handoff: %v", err)
	}
	for name, statement := range map[string]string{
		"a reopening":     `UPDATE coordinator_waits SET closed = false WHERE work_item_id = $1`,
		"a second close":  `UPDATE coordinator_waits SET closed = true WHERE work_item_id = $1`,
		"a continuation":  `UPDATE coordinator_waits SET closed = false, continuation_turn_request_id = 'activation-1.1', answers = '[]'::jsonb WHERE work_item_id = $1`,
		"the declaration": `UPDATE coordinator_waits SET outcome_summary = 'Another question?' WHERE work_item_id = $1`,
		"a deletion":      `DELETE FROM coordinator_waits WHERE work_item_id = $1`,
	} {
		if _, err := pool.Exec(ctx, statement, closed.ID); err == nil {
			t.Errorf("%s of a closed wait changed it, want the change refused", name)
		}
	}
	stored, err := repositories.WorkItems.Get(ctx, closed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Waits) != 1 || !stored.Waits[0].Closed || stored.Waits[0].Continuation != "" || stored.Waits[0].Summary != "Which greeting?" {
		t.Errorf("waits = %+v, want the one closed wait unchanged", stored.Waits)
	}
}

// WorkItems.Answered reads only open waits: once the wait is closed, the
// Work Item is not answered, even where its activation and Attempt are
// still ACTIVE in the database and its Participant has pending human
// input. Kills: dropping the closed condition of the Answered query.
func TestCoordinatorAnsweredExcludesAClosedWait(t *testing.T) {
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	ctx := t.Context()
	waiting := storeWaiting(t, repositories, coordinatorWorkItem(t, repositories))
	if err := repositories.Collaboration.Open(ctx, waiting.ID, repository.CollaborationIssue{RepositoryID: 9123, IssueID: 1001, IssueNumber: 1}); err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	receipt, err := repositories.Collaboration.AdmitHumanInput(ctx, webhook.HumanInput{
		WorkItemID: waiting.ID, Command: collaboration.Command{Kind: "steer", Body: "Use English."}, Authorized: true, At: time.Now(),
		Actor: collaboration.Actor{ID: "alice", Name: "alice"}, Source: collaboration.Source{Channel: "github_issue_comment", ID: "4001"},
	})
	if err != nil || receipt.ResponseID == "" {
		t.Fatalf("AdmitHumanInput() = %+v, %v, want the steering message accepted for the waiting developer", receipt, err)
	}
	answered := func() bool {
		t.Helper()
		ids, err := repositories.WorkItems.Answered(ctx, 10)
		if err != nil {
			t.Fatalf("Answered() error = %v", err)
		}
		return slices.Contains(ids, waiting.ID)
	}
	if !answered() {
		t.Fatal("Answered() excludes the waiting Work Item with pending input, want it answered")
	}

	if _, err := pool.Exec(ctx, `UPDATE coordinator_waits SET closed = true WHERE work_item_id = $1`, waiting.ID); err != nil {
		t.Fatalf("closing an open wait was refused: %v", err)
	}
	if answered() {
		t.Error("Answered() includes the Work Item whose only wait is closed, want it excluded")
	}
}
