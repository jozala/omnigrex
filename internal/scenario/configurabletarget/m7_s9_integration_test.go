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

// The integration tier also runs the S9 scenarios on the PostgreSQL target,
// reading each Work Item by its Issue through the probe's production
// repositories.
func init() {
	issuesTargets["postgres"] = func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, issueReader) {
		factory, probe := postgrestarget.NewProbed(t, observed)
		return factory, func(ctx context.Context, number int) (repository.WorkItem, error) {
			var id string
			if err := probe.Pool().QueryRow(ctx, `SELECT id FROM coordinator_work_items WHERE (subject->'issue'->>'number')::bigint = $1`, number).Scan(&id); err != nil {
				return repository.WorkItem{}, err
			}
			return probe.Database().CoordinatorRepositories().WorkItems.Get(ctx, id)
		}
	}
}
