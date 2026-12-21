//go:build integration

package configurabletarget_test

// M7 slice S3 fix round 1, PostgreSQL part: the closure of a Started Work
// Item that was never bound is recorded on its link before work_item.closed
// is delivered, so a failed delivery and a reopened Issue still deliver it
// (M7-Q78; closedFailedAndReopened).

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

func TestPostgresAClosureRecordedBeforeAFailedDeliveryStillReachesTheSource(t *testing.T) {
	t.Parallel()
	fault := &receivedFault{}
	var probe *postgrestarget.Probe
	target := func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		var factory scenario.TargetFactory
		factory, probe = postgrestarget.NewProbed(t, observed)
		return factory
	}
	link := func(t *testing.T) (repository.StartedWorkItem, error) {
		var source string
		if err := probe.Pool().QueryRow(t.Context(), `SELECT source_work_item_id FROM coordinator_started_work_items WHERE key = 'S1'`).Scan(&source); err != nil {
			return repository.StartedWorkItem{}, err
		}
		return probe.Database().CoordinatorRepositories().StartedWorkItems.Get(t.Context(), source, "S1")
	}
	armed := func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		factory := target(t, observed)
		probe.FailWorkItemSaves(fault.fail)
		return factory
	}
	closedFailedAndReopened(t, armed, link, fault)
}
