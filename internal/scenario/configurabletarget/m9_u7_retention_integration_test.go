//go:build integration

package configurabletarget_test

import (
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The usage of a Work Item outlives the state of its Agent Sessions, which the
// collector removes (UI-Q46).
func TestUsageOutlivesTheCollectionOfTheAgentSession(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	scriptProposal(run.Run, finished("call-1", solModel, "0.25", tokens{Input: 1200, Output: 340}))
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	settle(run.Run)
	closeAndReopen(run.Run, run.maintainer, run.issue)
	run.AdvanceClock(pastTheRetention)
	job, targets := authorizeCollection(t, run)
	if err := job.Finalize(t.Context(), targets); err != nil {
		t.Fatalf("finalize the collection: %v", err)
	}
	wantGenerations(t, run.generations(t), "COLLECTED")
	item := run.workItem(t)
	used, err := run.probe.Database().CoordinatorRepositories().ModelCalls.Sum(t.Context(), []int64{item.Number})
	want := []repository.ModelUsage{{
		WorkItem: item.Number, Stage: item.Attempts[0].Activations[0].Stage, Model: solModel,
		Usage: repository.Usage{InputTokens: 1200, OutputTokens: 340, CostUSD: "0.25"},
	}}
	if err != nil || !reflect.DeepEqual(used, want) {
		t.Errorf("Sum() after the collection = (%+v, %v), want %+v", used, err, want)
	}
}
