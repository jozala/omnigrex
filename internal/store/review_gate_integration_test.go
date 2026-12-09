//go:build integration

package store_test

// Decision 0076 D4: the owner-neutral Store no longer gates request_review
// or submit_review on human input. The one rule is the coordinator's,
// applied identically on both platforms through the capability hook
// contract: submit_review is refused while the Reviewer has unassessed,
// pending, or uncertain input (conformance: configurabletarget
// TestSubmitReviewIsRefusedWhileHumanInputIsPending,
// TestSubmitReviewIsRefusedWhileDeliveredInputIsUnassessed,
// TestSubmitReviewIsRefusedWhileAnAssessmentIsUncertain,
// TestSubmitReviewIsAllowedWithAnAssessedButUnresolvedRound, and
// TestSubmitReviewIsAllowedWithAnOpenUnansweredRound).

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

func TestTheStoreReservesReviewToolsWhateverTheHumanInput(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tools := map[role.ID]string{role.Developer: "request_review", role.Reviewer: "submit_review"}
	number := 9940
	for _, roleID := range []role.ID{role.Developer, role.Reviewer} {
		tool := tools[roleID]
		t.Run(string(roleID)+"/pending", func(t *testing.T) {
			number++
			fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, number, roleID, "head")
			receipt, err := database.AdmitHumanInput(ctx, webhook.HumanInput{WorkItemID: fixture.owner.ID, Command: collaboration.Command{Kind: "steer", Body: "Consider compatibility first."}, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "during-turn"}, Authorized: true, At: time.Now()})
			if err != nil || receipt.ResponseID == "" {
				t.Fatal(receipt, err)
			}
			if _, err := database.ReserveMutation(ctx, lease, store.MutationSpec{ToolName: tool, OperationID: "review", Request: json.RawMessage(`{"operation_id":"review"}`), ExternalService: "fixture", ExternalResourceID: "resource"}); err != nil {
				t.Errorf("ReserveMutation(%s) with pending input = %v, want it reserved: the Store no longer gates review tools", tool, err)
			}
		})
		t.Run(string(roleID)+"/unassessed", func(t *testing.T) {
			number++
			fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, number, roleID, "head")
			state := collaboration.State{}
			if admitted := state.Accept("delivered-input", collaboration.Command{Kind: "steer", Body: "Reconsider the retention decision."}, collaboration.Admission{Active: true, Authorized: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "delivered"}, At: time.Now()}); admitted.ResponseID == "" {
				t.Fatal(admitted)
			}
			state.Prepare(lease.AgentParticipantID, lease.ID)
			saveCollaborationState(t, pool, ctx, fixture.owner, state)
			if _, err := database.ReserveMutation(ctx, lease, store.MutationSpec{ToolName: tool, OperationID: "review", Request: json.RawMessage(`{"operation_id":"review"}`), ExternalService: "fixture", ExternalResourceID: "resource"}); err != nil {
				t.Errorf("ReserveMutation(%s) with delivered, unassessed input = %v, want it reserved: the Store no longer gates review tools", tool, err)
			}
		})
	}
}
