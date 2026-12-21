//go:build integration

package configurabletarget_test

// M7 S1 fix rounds 1 and 2, PostgreSQL part.
//
// I1 and N1 (round 1) and the coordinator-side completion (rounds 2 and
// 3): the create_work_item call cut off after it recorded the Started Work
// Item's link and before it bound the Work Item stays UNKNOWN when the
// Dispatcher's Turn ends. Mutation reconciliation recovers it through the
// production binding, before the effect worker looks for unbound Started
// Work Items, and the create_work_item reconciler finds the link without
// its Work Item, so it is DEFINITELY_FAILED with the unavailable record,
// never FOUND. Without any further call, the effect worker then binds the
// Work Item that the link records and starts its first Stage.
//
// Integrity nit A (round 2): a reconciled call whose content differs from
// the content the key's link records is the refusal of changed content.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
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
	probe.HoldStartedWorkItemCompletion()
	run.Script(dispatcher,
		arm(probe.CutWorkItemCreation),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	// Reconciliation ran while the effect worker saw no unbound Started
	// Work Item, so the Work Item was never bound: the link without its
	// Work Item is DEFINITELY_FAILED with the unavailable record, never
	// FOUND.
	cutCall := onlyMutation(t, probe, toolCreateWorkItem)
	wantReconciledThroughTheBinding(t, probe, toolCreateWorkItem)
	if cutCall.state != "FAILED" || !strings.HasPrefix(cutCall.lastError, "create_work_item_unavailable") {
		t.Fatalf("the cut create_work_item = %+v, want FAILED with the unavailable record: its Work Item was never bound", cutCall)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))

	// The effect worker looks after the next consumed Turn result, here of
	// a Dispatcher Turn that makes no call, and completes the Started Work
	// Item without any create_work_item call.
	probe.ReleaseStartedWorkItemCompletion()
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	run.Comment(maintainer, source, "/omnigrex dispatch")
	run.Step()
	settle(run)

	wantIssueAdmissions(t, run,
		fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source),
		fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	onlyMutation(t, probe, toolCreateWorkItem)
	wantCompletionLogged(t, intake, "S1")
	if creations := issueCreations(run); len(creations) != 1 {
		t.Errorf("the Developer App's Issue creations = %+v, want only the first", creations)
	}
	var settled *string
	if err := probe.Pool().QueryRow(t.Context(), `SELECT settled FROM coordinator_started_work_items WHERE key = 'S1'`).Scan(&settled); err != nil ||
		settled == nil || *settled != string(repository.StartBound) {
		t.Errorf("the settlement of the link of S1 = (%v, %v), want BOUND", settled, err)
	}
}

// Integrity nit A: S1 exists; the Dispatcher's call of S1 with another
// title is cut off when it reads the key's link, so it stays UNKNOWN, and
// reconciliation compares the call's own content with the link's: it is
// DEFINITELY_FAILED with the refusal of changed content, never FOUND.
func TestPostgresReconcilesAChangedContentCallAsTheRefusal(t *testing.T) {
	t.Parallel()
	run, maintainer, source, probe, _ := probedM7Run(t)
	run.Script(dispatcher,
		createSlice(),
		arm(probe.CancelStartedWorkItemRead),
		createWorkItem("S1", "slice", "S1: Another title", sliceBody, sliceWorkLabel),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	var calls []ledgerMutation
	for _, mutation := range ledgerMutations(t, probe) {
		if mutation.tool == toolCreateWorkItem {
			calls = append(calls, mutation)
		}
	}
	if len(calls) != 2 || calls[0].state != "SUCCEEDED" {
		t.Fatalf("create_work_item mutations = %+v, want the first SUCCEEDED and the cut one", calls)
	}
	wantReconciledThroughTheBinding(t, probe, toolCreateWorkItem)
	if calls[1].state != "FAILED" || !strings.HasPrefix(calls[1].lastError, "create_work_item_refused") || !strings.Contains(calls[1].lastError, "already names") {
		t.Errorf("the reconciled call of changed content = %+v, want FAILED with the refusal of changed content", calls[1])
	}
	wantOneIssueCreatedAndLinked(t, run)
}
