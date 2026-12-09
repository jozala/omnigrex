//go:build integration

package store_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// The publication rows are fixture ledger evidence, not real GitHub effects.
// Refresh receipts have the same shape and exact execution identity as production.
const productionFixtureHead = "0123456789abcdef0123456789abcdef01234567"

func completeRecoveryFixture(t *testing.T, database *store.Store, lease store.AgentTurnLease, repo mcpgithub.RepositoryScope, index int, tool string) store.MutationReservation {
	t.Helper()
	op := fmt.Sprintf("fixture-success-%d", index)
	request, _ := json.Marshal(map[string]any{"operation_id": op})
	spec := store.MutationSpec{OperationID: op, ToolName: tool, Request: request}
	if tool == mcp.ToolRefreshDefaultBranch {
		spec.ExternalService = "workspace"
		spec.ExternalResourceID = fmt.Sprintf("%d:%s:%s:%s:%d", repo.ID, lease.AgentParticipantID, lease.AgentSessionID, lease.ID, lease.ExecutionEpoch)
	}
	mutation, err := database.ReserveMutation(t.Context(), lease, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(t.Context(), lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	result := json.RawMessage(`{"fixture_success":true}`)
	if tool == mcp.ToolRefreshDefaultBranch {
		digest := sha256.Sum256([]byte(spec.ExternalResourceID + ":" + mutation.ID))
		now := time.Now().UTC()
		result, _ = json.Marshal(map[string]any{"status": "current", "repository": map[string]any{"id": repo.ID, "owner": repo.Owner, "name": repo.Name}, "branch": "main", "sha": productionFixtureHead, "ref": "refs/omnigrex/default/" + hex.EncodeToString(digest[:]), "observed_at": now, "reobserved_at": now, "observed_branch": "main", "observed_sha": productionFixtureHead})
	}
	if err := database.CompleteMutation(t.Context(), lease, mutation.ID, result); err != nil {
		t.Fatal(err)
	}
	return mutation
}

func TestRecoveryDiagnosticsCountSelectedSuccessfulEffectsSeparately(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	for i, recorded := range []bool{false, true} {
		t.Run(fmt.Sprintf("recorded=%t", recorded), func(t *testing.T) {
			ctx := t.Context()
			fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 3990+i, role.Developer, productionFixtureHead)
			for j, tool := range []string{mcp.ToolRefreshDefaultBranch, mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolRefreshDefaultBranch} {
				completeRecoveryFixture(t, database, lease, mcpgithub.RepositoryScope{ID: int64(3990 + i), Owner: "owner", Name: "repo"}, j, tool)
			}
			if _, err := database.AdmitHumanInput(ctx, webhook.HumanInput{WorkItemID: fixture.owner.ID, Command: collaboration.Command{Kind: "steer", Body: "Continue."}, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "pending"}, Authorized: true, At: time.Now()}); err != nil {
				t.Fatal(err)
			}
			mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: "yield", ToolName: mcp.ToolRequestClarification, Request: json.RawMessage(`{"operation_id":"yield","questions":[]}`)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
				t.Fatal(err)
			}
			// A request without questions is a definite rejection (decision
			// 0076) whose tool result is a successful effect like any other.
			var rejection *collaboration.RequestValidationError
			if _, err := database.RequestClarification(ctx, lease, mutation.ID, nil, nil); !errors.As(err, &rejection) {
				t.Fatalf("RequestClarification() without questions error = %v, want a request rejection", err)
			}
			rejected, err := collaboration.RequestRejectionResult(rejection)
			if err != nil {
				t.Fatal(err)
			}
			if err := database.CompleteMutation(ctx, lease, mutation.ID, rejected); err != nil {
				t.Fatal(err)
			}
			if recorded {
				err = database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", "")
			} else {
				err = database.CloseMutationAdmission(ctx, lease)
			}
			if err != nil {
				t.Fatal(err)
			}
			recovery, err := database.BeginAgentTurnRecovery(ctx, lease)
			if err != nil {
				t.Fatal(err)
			}
			stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "diagnostic-stop")
			if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
				t.Fatal(err)
			}
			// Every successful effect needs fresh verification, whether or not
			// the prompt outcome was recorded.
			const want = 5
			for attempt := 1; attempt <= 3; attempt++ {
				job := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, "diagnostic-reconcile")
				candidates, err := database.ListAgentTurnMutationsForReconciliation(ctx, job)
				if err != nil || len(candidates) != want {
					t.Fatal(candidates, err)
				}
				ack, err := database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, job, errors.New("fixture verification unavailable"), 0)
				if err != nil || ack.UnresolvedMutationCount != 0 || ack.SuccessfulVerificationCount != want || ack.VerificationCandidateCount != want || ack.Escalated != (attempt == 3) {
					t.Fatal(ack, err)
				}
				if attempt == 3 {
					if !strings.Contains(ack.Diagnostic, fmt.Sprintf("0 unknown/reconciling mutations, %d successful effects awaiting verification (%d selected candidates)", want, want)) {
						t.Fatal(ack.Diagnostic)
					}
					stored := readStoredJob(t, pool, ctx, recovery.ReconcileMutationsJobID)
					var result struct {
						Unknown    int `json:"unresolved_mutation_count"`
						Succeeded  int `json:"successful_verification_count"`
						Candidates int `json:"verification_candidate_count"`
					}
					if err := json.Unmarshal(stored.Result, &result); err != nil || result.Unknown != 0 || result.Succeeded != want || result.Candidates != want {
						t.Fatalf("result=%s err=%v", stored.Result, err)
					}
				}
			}
			var succeeded, unknown int
			if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state='SUCCEEDED'),count(*) FILTER (WHERE state IN ('UNKNOWN','RECONCILING')) FROM tool_invocations WHERE agent_turn_id=$1`, lease.ID).Scan(&succeeded, &unknown); err != nil {
				t.Fatal(err)
			}
			if succeeded != 5 || unknown != 0 {
				t.Fatalf("ledger rewritten: succeeded=%d unknown=%d", succeeded, unknown)
			}
		})
	}
}
