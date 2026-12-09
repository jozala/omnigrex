//go:build integration

package configurabletarget_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

// The integration tier also shares the PostgreSQL target's production
// repositories, through its probe.
func init() {
	sharedTargets["postgres"] = func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, shared) {
		factory, probe := postgrestarget.NewProbed(t, observed)
		read := func(ctx context.Context) (repository.WorkItem, error) {
			var id string
			if err := probe.Pool().QueryRow(ctx, `SELECT id FROM coordinator_work_items`).Scan(&id); err != nil {
				return repository.WorkItem{}, err
			}
			return probe.Database().CoordinatorRepositories().WorkItems.Get(ctx, id)
		}
		return factory, shared{
			repositories: func() repository.Repositories { return probe.Database().CoordinatorRepositories() },
			read:         read, now: func(*scenario.Run) time.Time { return time.Now() },
			corrupt: func(t *testing.T, raw json.RawMessage) {
				if _, err := probe.Pool().Exec(t.Context(), `UPDATE coordinator_work_items SET change_proposal = $1::jsonb`, string(raw)); err != nil {
					t.Fatalf("corrupt the stored Change Proposal association: %v", err)
				}
			},
		}
	}
}
