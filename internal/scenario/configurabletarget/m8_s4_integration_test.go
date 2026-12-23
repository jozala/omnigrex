//go:build integration

package configurabletarget_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

// The integration tier also races human inputs on the PostgreSQL target.
func init() {
	inputTargets["postgres"] = func(t *testing.T, observed *configurabletarget.Intake, wrap func(repository.Collaboration) repository.Collaboration) (scenario.TargetFactory, func() repository.Repositories) {
		factory, probe := postgrestarget.NewProbed(t, observed)
		probe.WrapCollaboration(wrap)
		return factory, func() repository.Repositories { return probe.Database().CoordinatorRepositories() }
	}
}
