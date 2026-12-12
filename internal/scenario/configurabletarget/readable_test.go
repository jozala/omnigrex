package configurabletarget_test

// V2 review fix round 1: scenarios that read the coordinator's Work Item run
// on every target, as V1's scenarios do (targets_test.go). A readable target
// is a target with a reader of the Run's one Work Item: memory always, over
// repositories the test holds, and postgres in the integration tier
// (readable_integration_test.go), through the PostgreSQL target's probe.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// workItemReader reads the Run's one Work Item. It never fails the test, so
// a scriptedagent.Hook may call it during a Turn.
type workItemReader func(context.Context) (repository.WorkItem, error)

// readableTarget returns the factory of a target, recording its webhook
// intake in observed, and the reader of the Work Item of the Run on it.
type readableTarget func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader)

var readableTargets = map[string]readableTarget{
	"memory": func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
		repositories := repositorymemory.New()
		items := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
		repositories.WorkItems = items
		return configurabletarget.MemoryObserved(repositories, observed), items.read
	},
}

// read returns the one Work Item the coordinator created.
func (items *recordedWorkItems) read(ctx context.Context) (repository.WorkItem, error) {
	items.mutex.Lock()
	created := slices.Clone(items.created)
	items.mutex.Unlock()
	if len(created) != 1 {
		return repository.WorkItem{}, errors.New("the coordinator did not create exactly one Work Item")
	}
	return items.WorkItems.Get(ctx, created[0])
}

// Every tier reads the Work Item on each of its targets.
func TestEveryTierHasReadableTargets(t *testing.T) {
	t.Parallel()
	var names, readable []string
	for name := range targets {
		names = append(names, name)
	}
	for name := range readableTargets {
		readable = append(readable, name)
	}
	slices.Sort(names)
	slices.Sort(readable)
	if !slices.Equal(readable, names) {
		t.Fatalf("readable targets = %q, want every target %q", readable, names)
	}
}

// onReadableTargets runs test on every readable target as a subtest named
// after it.
func onReadableTargets(t *testing.T, test func(t *testing.T, target readableTarget)) {
	t.Helper()
	names := make([]string, 0, len(readableTargets))
	for name := range readableTargets {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) { test(t, readableTargets[name]) })
	}
}

// readableRun starts a Run on target with the Agent Profiles and files, and
// an Issue, and returns the reader of its Work Item. When the test ends it
// fails for every delivery that failed permanently.
func readableRun(t *testing.T, target readableTarget, files map[string]string) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, read := target(t, intake)
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: factory, Files: all})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors."), read
}

// mustRead reads the Work Item or fails the test.
func mustRead(t *testing.T, read workItemReader) repository.WorkItem {
	t.Helper()
	item, err := read(t.Context())
	if err != nil {
		t.Fatalf("read the Work Item: %v", err)
	}
	return item
}
