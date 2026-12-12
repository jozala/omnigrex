package configurabletarget_test

// V1 PostgreSQL part: V1's scenarios are target-parametrized. Each runs on
// every target of targets, in name order, as a subtest named after the
// target: memory always, and postgres in the integration tier
// (targets_integration_test.go), where the configurable coordinator runs on
// the production PostgreSQL bindings (internal/scenario/postgrestarget).

import (
	"slices"
	"testing"

	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
)

// newTarget returns the factory of a target of the configurable
// coordinator, recording its webhook intake in observed.
type newTarget func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory

// targets are the targets the V1 scenarios run on, by name.
var targets = map[string]newTarget{
	"memory": func(_ testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		return configurabletarget.MemoryObserved(repositorymemory.New(), observed)
	},
}

// The V1 PostgreSQL fix round 1 (T3) guard: the target registry is exactly
// memory in the default tier and memory and postgres in the integration
// tier, so the PostgreSQL target cannot silently drop out of the integration
// build. integrationBuild is defined once per tier (build_*_test.go), so
// removing the integration tier's definition fails that build too.
func TestEveryTierRegistersItsTargets(t *testing.T) {
	t.Parallel()
	want := []string{"memory"}
	if integrationBuild {
		want = append(want, "postgres")
	}
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("registered targets = %q, want %q (integration tier: %t)", names, want, integrationBuild)
	}
}

// onTargets runs test on every target as a subtest named after it.
func onTargets(t *testing.T, test func(t *testing.T, target newTarget)) {
	t.Helper()
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) { test(t, targets[name]) })
	}
}

// observedOn is a target that fails the test, when it ends, for every
// delivery that failed permanently.
func observedOn(t *testing.T, target newTarget) scenario.TargetFactory {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	return target(t, intake)
}
