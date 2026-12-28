//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

func TestSubscriptionAdmissionFailureCanBeRecordedBeforeMutationAdmission(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	database := databases[0]
	_, lease, _ := openCollaborationTurn(t, database, pool, ctx, 3110, role.Developer, "")
	if _, err := pool.Exec(ctx, `UPDATE agent_turns SET mutation_admission_open = FALSE, mutation_admission_closed_at = NULL WHERE id = $1`, lease.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "", "SUBSCRIPTION_QUOTA"); err != nil {
		t.Fatal(err)
	}
	var class string
	var closed bool
	if err := pool.QueryRow(ctx, `SELECT prompt_error_class, mutation_admission_closed_at IS NOT NULL FROM agent_turns WHERE id = $1`, lease.ID).Scan(&class, &closed); err != nil {
		t.Fatal(err)
	}
	if class != "SUBSCRIPTION_QUOTA" || !closed {
		t.Fatalf("early subscription evidence = (%s, closed %t), want SUBSCRIPTION_QUOTA with admission closed", class, closed)
	}
	consumeLiveTurn(t, database, ctx, lease, store.AgentTurnTechnicalResult{PromptError: "SUBSCRIPTION_QUOTA", PromptDiagnostic: "subscription_quota: operator recovery required"})
}
