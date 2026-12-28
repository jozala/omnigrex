//go:build integration

package store_test

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// The V7 carry-over 2 cases of turn_platform_v7_conformance_test.go on the
// PostgreSQL bindings.

func TestPostgresNeverStartedRecoveryConformance(t *testing.T) {
	t.Parallel()
	runNeverStartedRecoveryConformance(t, newPostgresPlatformHarness)
}

func TestPostgresNeverStartedProofRefusedAfterPromptActivityConformance(t *testing.T) {
	t.Parallel()
	runNeverStartedProofRefusedAfterPromptActivityConformance(t, newPostgresPlatformHarness)
}

func TestPostgresPromptEvidenceClosureConformance(t *testing.T) {
	t.Parallel()
	runPromptEvidenceClosureConformance(t, newPostgresPlatformHarness)
}

// RevokeDispatch revokes the execution's dispatch through the Store's
// backend view of the execution ledger, as the Docker exact-label cleaner
// does when it stops the exact key.
func (harness *postgresPlatformHarness) RevokeDispatch(ctx context.Context, key execution.Key) error {
	_, _, err := harness.database.RevokeExecution(ctx, key)
	return err
}
