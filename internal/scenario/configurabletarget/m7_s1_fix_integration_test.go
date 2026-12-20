//go:build integration

package configurabletarget_test

// M7 S1 fix round 1 (I1, N1), PostgreSQL part: the create_work_item call
// cut off after it recorded the Started Work Item's link and before it
// bound the Work Item stays UNKNOWN when the Dispatcher's Turn ends.
// Mutation reconciliation recovers it through the production binding and
// the create_work_item reconciler finds the link without its Work Item, so
// it is DEFINITELY_FAILED with the unavailable record, never FOUND. The
// Dispatcher's next call with the same key binds the Work Item the link
// records, without creating a second Issue, and starts its first Stage.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestPostgresReconcilesCreateWorkItemCutBeforeBinding(t *testing.T) {
	t.Parallel()
	var probe *postgrestarget.Probe
	target := func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		var factory scenario.TargetFactory
		factory, probe = postgrestarget.NewProbed(t, observed)
		return factory
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		arm(probe.CutWorkItemCreation),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	startMilestone(t, run, maintainer, source)

	cutCall := onlyMutation(t, probe, toolCreateWorkItem)
	wantReconciledThroughTheBinding(t, probe, toolCreateWorkItem)
	if cutCall.state != "FAILED" || !strings.HasPrefix(cutCall.lastError, "create_work_item_unavailable") {
		t.Fatalf("the cut create_work_item = %+v, want FAILED with the unavailable record: its Work Item was never bound", cutCall)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))

	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	redispatch(run, maintainer, source)

	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run,
		fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source),
		fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}
