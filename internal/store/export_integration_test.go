//go:build integration

package store

import (
	"context"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

// BindTurnExecution exposes to the integration tests the binding that
// TurnSource gives a claimed execution, for a lease the test acquired itself.
func (store *Store) BindTurnExecution(ctx context.Context, lease AgentTurnLease) (turnexecution.Turn, TurnExecution, error) {
	bound, err := store.bindTurnExecution(ctx, lease)
	return bound.turn, bound.execution, err
}
