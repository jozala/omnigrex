//go:build integration

package configurabletarget_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

// The integration tier also runs the M8 S2 scenarios on the PostgreSQL
// target, reading the stored conversation through the probe's production
// repositories.
func init() {
	conversationTargets["postgres"] = func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
		factory, probe := postgrestarget.NewProbed(t, observed)
		return factory, func() repository.Repositories { return probe.Database().CoordinatorRepositories() }
	}
}
