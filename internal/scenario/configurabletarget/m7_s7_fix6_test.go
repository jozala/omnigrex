package configurabletarget_test

// M7 slice S7, fix round 6: the no-merge publish Stage reads its Side Pull
// Request before it decides published (openAtHead): it waits while GitHub
// still reports the head it wrote onto, and a human merge at the head it
// pushed publishes (M7-Q54).

import (
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A no-merge Stage adds P2's commit to its open Side Pull Request, which
// GitHub still reports at P1's head for one read. The Stage waits for the
// reported head rather than hand off as a moved head, and then decides P2
// published (M7-Q54).
func TestANoMergePublishWaitsForGitHubToReportThePushedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		if err := run.GitHub().LagPullRequestHead(side.Number, 1); err != nil {
			t.Fatal(err)
		}
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, []string{"published", "published"}) {
			t.Fatalf("%s outcomes = %q, want P1 and P2 published", publishStage, outcomes)
		}
		head := pushedHead(t, run)
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
		wantPublishedFile(t, run, "the Side Pull Request", head, milestonePlanTwo)
	})
}

// A human merges the Side Pull Request at the head that a no-merge Stage
// just pushed, before the Stage's read of it. The default branch then
// holds the plan, so the Stage decides P2 published rather than hand off
// (M7-Q54, Q68).
func TestANoMergePublishMergedAtThePushedHeadIsPublished(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		run.GitHub().BeforeCall(http.MethodGet, pullsAPI+"/"+strconv.Itoa(side.Number), func() { run.MergePullRequest(maintainer, side.Number) })
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		attempt := wantActive(t, run, read)
		publish := activationsOf(attempt, publishStage)
		if len(publish) != 2 || publish[1].Outcome != "published" || publish[1].PublishedRevision != 2 {
			t.Fatalf("%s activations = %+v, want P2 published", publishStage, publish)
		}
		wantPublishedFile(t, run, "main after the human merge", run.GitHub().DefaultBranchHead(), milestonePlanTwo)
	})
}
