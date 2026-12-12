//go:build integration

package configurabletarget_test

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

// The integration tier also reads the Work Item on the PostgreSQL target,
// through its probe's production repositories.
func init() {
	readableTargets["postgres"] = func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
		factory, probe := postgrestarget.NewProbed(t, observed)
		return factory, func(ctx context.Context) (repository.WorkItem, error) {
			var id string
			if err := probe.Pool().QueryRow(ctx, `SELECT id FROM coordinator_work_items`).Scan(&id); err != nil {
				return repository.WorkItem{}, err
			}
			return probe.Database().CoordinatorRepositories().WorkItems.Get(ctx, id)
		}
	}
}
