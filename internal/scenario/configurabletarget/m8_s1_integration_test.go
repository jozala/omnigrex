//go:build integration

package configurabletarget_test

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

// The integration tier also runs the M8 S1 scenarios on the PostgreSQL
// target, reading the stored Work Items through the probe's production
// repositories.
func init() {
	nativeTargets["postgres"] = func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, nativeReader) {
		factory, probe := postgrestarget.NewProbed(t, observed)
		return factory, func(ctx context.Context) ([]configurabletarget.NativeWorkItem, error) {
			return configurabletarget.NativeWorkItems(ctx, probe.Database().CoordinatorRepositories())
		}
	}
}
