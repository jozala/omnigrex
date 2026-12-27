//go:build integration

package configurabletarget_test

// The create_work_item call whose creation committed with an unknown outcome, on
// PostgreSQL. It stays UNKNOWN when the Dispatcher's Turn ends, and mutation
// reconciliation recovers it through the production binding from what is stored:
// FOUND with the Started Work Item when the write took effect, and else
// DEFINITELY_FAILED with the unavailable record, after which nothing of the Work
// Item exists and a call again creates it (UI-Q31).
//
// Integrity nit A (round 2): a reconciled call whose content differs from
// the content the key's link records is the refusal of changed content.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// probedM7Run starts a Run of the M7 files on a probed PostgreSQL target,
// and returns its Probe.
func probedM7Run(t *testing.T) (*scenario.Run, fakegithub.User, int, *postgrestarget.Probe) {
	t.Helper()
	var probe *postgrestarget.Probe
	target := func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		var factory scenario.TargetFactory
		factory, probe = postgrestarget.NewProbed(t, observed)
		return factory
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	return run, maintainer, source, probe
}

func TestPostgresReconcilesACreateWorkItemOfUnknownOutcome(t *testing.T) {
	t.Parallel()
	for name, committed := range map[string]bool{"committed": true, "not committed": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, maintainer, source, probe := probedM7Run(t)
			run.Script(dispatcher, arm(func() { probe.AmbiguousCreation(committed) }), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
			startMilestone(t, run, maintainer, source)

			cutCall := onlyMutation(t, probe, toolCreateWorkItem)
			wantReconciledThroughTheBinding(t, probe, toolCreateWorkItem)
			if committed {
				if cutCall.state != "SUCCEEDED" {
					t.Fatalf("the cut create_work_item = %+v, want it SUCCEEDED: its Work Item exists", cutCall)
				}
			} else {
				if cutCall.state != "FAILED" || cutCall.lastError != "create_work_item_unavailable" {
					t.Fatalf("the cut create_work_item = %+v, want FAILED with the unavailable record: nothing exists", cutCall)
				}
				wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))
				run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
				run.Comment(maintainer, source, "/omnigrex dispatch")
				run.Step()
				settle(run)
			}
			created := wantOneIssueCreatedAndLinked(t, run)
			if admissions := issueAdmissions(run); admissions[len(admissions)-1] != fmt.Sprintf("implement DEVELOPER #%d", created.Number) {
				t.Errorf("admissions = %q, want the slice on #%d last", admissions, created.Number)
			}
		})
	}
}

// Integrity nit A: S1 exists; the Dispatcher's call of S1 with another
// title is cut off when it reads the key's link, so it stays UNKNOWN, and
// reconciliation compares the call's own content with the link's: it is
// DEFINITELY_FAILED with the refusal of changed content, never FOUND.
func TestPostgresReconcilesAChangedContentCallAsTheRefusal(t *testing.T) {
	t.Parallel()
	run, maintainer, source, probe := probedM7Run(t)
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
