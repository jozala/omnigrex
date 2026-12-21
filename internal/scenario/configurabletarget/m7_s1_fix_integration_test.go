//go:build integration

package configurabletarget_test

// M7 S1 fix rounds 1 and 2, PostgreSQL part.
//
// I1 and N1 (round 1) and the coordinator-side completion (round 2): the
// create_work_item call cut off after it recorded the Started Work Item's
// link and before it bound the Work Item stays UNKNOWN when the
// Dispatcher's Turn ends. Mutation reconciliation recovers it through the
// production binding and the create_work_item reconciler finds the link
// without its Work Item, so it is DEFINITELY_FAILED with the unavailable
// record, never FOUND, unless the effect worker bound the Work Item
// first. Without any further call, the effect worker binds the Work Item
// that the link records and starts its first Stage.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// probedM7Run starts a Run of the M7 files on a probed PostgreSQL target,
// and returns its Probe and the Intake that records its coordinator log.
func probedM7Run(t *testing.T) (*scenario.Run, fakegithub.User, int, *postgrestarget.Probe, *configurabletarget.Intake) {
	t.Helper()
	var probe *postgrestarget.Probe
	var intake *configurabletarget.Intake
	target := func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		var factory scenario.TargetFactory
		factory, probe = postgrestarget.NewProbed(t, observed)
		intake = observed
		return factory
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	return run, maintainer, source, probe, intake
}

func TestPostgresReconcilesCreateWorkItemCutBeforeBinding(t *testing.T) {
	t.Parallel()
	run, maintainer, source, probe, intake := probedM7Run(t)
	run.Script(dispatcher,
		arm(probe.CutWorkItemCreation),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	// Reconciliation finds the call only once the Work Item is bound: it
	// is FOUND after the effect worker bound it, and before that
	// DEFINITELY_FAILED with the unavailable record.
	cutCall := onlyMutation(t, probe, toolCreateWorkItem)
	wantReconciledThroughTheBinding(t, probe, toolCreateWorkItem)
	bound := slices.Contains(issueAdmissions(run), "implement DEVELOPER #2")
	if cutCall.state == "SUCCEEDED" && !bound || cutCall.state == "FAILED" && !strings.HasPrefix(cutCall.lastError, "create_work_item_unavailable") ||
		cutCall.state != "SUCCEEDED" && cutCall.state != "FAILED" {
		t.Fatalf("the cut create_work_item = %+v, Work Item bound %t, want FOUND only of a bound Work Item, and otherwise FAILED with the unavailable record", cutCall, bound)
	}
	created := wantOneIssueCreatedAndLinked(t, run)

	// The effect worker completes the Started Work Item by its next look
	// at the latest, without any create_work_item call.
	run.AdvanceClock(time.Minute)
	run.Step()
	settle(run)

	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	wantCompletionLogged(t, intake, "S1")
	if creations := issueCreations(run); len(creations) != 1 {
		t.Errorf("the Developer App's Issue creations = %+v, want only the first", creations)
	}
}

