//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// The V7 carry-over 1 retry lineage cases of
// turn_retry_lineage_conformance_test.go on the PostgreSQL bindings: the
// ledger TurnSource binds to a claimed execution.
func TestPostgresTurnRetryLineageConformance(t *testing.T) {
	t.Parallel()
	runTurnRetryLineageConformance(t, newPostgresLineagePlatform)
}

type postgresLineagePlatform struct {
	*postgresPlatformHarness
	bound *boundLedgers
}

func newPostgresLineagePlatform(t *testing.T) lineagePlatform {
	t.Helper()
	return &postgresLineagePlatform{postgresPlatformHarness: newPostgresPlatformHarness(t).(*postgresPlatformHarness), bound: &boundLedgers{}}
}

func (platform *postgresLineagePlatform) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Turn, bool, error) {
	claim, claimed, err := platform.database.TurnSource(ledgerRecordingStoreApplications{bound: platform.bound}).Claim(ctx, owner, leaseDuration, limit)
	if err != nil || !claimed {
		return nil, false, err
	}
	return claim.Turn, true, nil
}

func (platform *postgresLineagePlatform) LedgerOf(t *testing.T, turn turnexecution.Turn) mcp.Ledger {
	return platform.bound.of(t, turn)
}

type ledgerRecordingStoreApplications struct{ bound *boundLedgers }

func (applications ledgerRecordingStoreApplications) Bind(execution store.TurnExecution) (turnexecution.TurnApplication, error) {
	applications.bound.record(execution.Key.AgentTurnID, execution.Ledger)
	return inertApplication{}, nil
}
