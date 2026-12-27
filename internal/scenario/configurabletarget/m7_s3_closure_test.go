package configurabletarget_test

// M7 slice S3 (M7-Q78; design section 3.5): work_item.closed reaches the
// source from every way a Started Work Item ends, beside the human closures
// of closed-started-item-wakes-source (m7_s3_test.go). A merged Change
// Proposal, merged by the coordinator's github_merge Stage (S5), closes the
// Work Item and its Issue, and the event reaches the source too.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The slice Workflow is the change loop of S5 (mergeWorkflow): the
// Developer opens a Change Proposal that references the Started Work
// Item's Issue, the Reviewer approves it, and the github_merge Stage
// merges it, which closes the Issue on GitHub. The closure that the merge
// caused still wakes the source with work_item.closed.
func TestMergedStartedItemWakesSource(t *testing.T) {
	t.Parallel()
	mergingSlice := strings.Replace(mergeWorkflow, "version: 1\n", "version: 1\n"+startedBy(byMilestone), 1)
	if mergingSlice == mergeWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, workItemClosed), mergingSlice, nil))
		started := source + 1
		dispatchOne(run, "dispatched", 1)
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		startMilestone(t, run, maintainer, source)
		settle(run)

		for _, issue := range run.GitHub().Projection().Issues {
			if issue.Number == started && issue.State != "closed" {
				t.Fatalf("the Started Work Item's Issue #%d is %s, want it closed by the merge; Omnigrex reported %q", started, issue.State, omnigrexCommentBodies(t, run))
			}
		}
		wantIssueAdmissions(t, run,
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("development DEVELOPER #%d", started),
			fmt.Sprintf("review REVIEWER #%d", started),
			fmt.Sprintf("dispatch DISPATCHER #%d", source))
		wantSourceWoken(t, run, source, workItemClosed, started, "slice")
	})
}
