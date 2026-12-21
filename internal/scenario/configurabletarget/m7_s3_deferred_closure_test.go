package configurabletarget_test

// M7 slice S3 (M7-Q78, Q12, Q25): the closure of an Issue that a merge
// Stage's poll defers ends the Work Item even when that poll never runs,
// because a Human Handoff ended the merge activation first.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// approvalComment is the comment that the approved outcome of
// commentingApprovalWorkflow posts.
const approvalComment = "Approved for the merge."

// commentingApprovalWorkflow is mergeWorkflow whose approved outcome
// comments before it starts the merge Stage.
var commentingApprovalWorkflow = strings.Replace(mergeWorkflow,
	"          - omnigrex_event: review.approved\n",
	"          - github_comment: "+approvalComment+"\n          - omnigrex_event: review.approved\n", 1)

// The comment of approved fails while the merge Stage polls an unknown
// mergeability. A human closes the Issue while the merge Stage polls, so
// the closure waits for that poll; the comment's last try, due by then,
// fails for good in the drain that takes the closure in, which runs the
// effects before the poll, and its Human Handoff ends the merge activation.
// The closure still ends the Work Item. The clock passes the merge Stage's
// deadline before the closure without a poll, so only the comment's
// failure ends the merge activation.
func TestADeferredClosureEndsTheWorkItemWhenAHandoffEndsTheMergeFirst(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(commentingApprovalWorkflow))
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Body: approvalComment, Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		// The comment's second to seventh tries fail, the last 63 minutes
		// after the first.
		for retry := range 6 {
			run.AdvanceClock(time.Minute << retry)
			run.Step()
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive || len(activationsOf(item.Attempts[0], "merge")) != 1 {
			t.Fatalf("Attempts = %s before the closure, want the Attempt ACTIVE, its merge Stage polling", described(item.Attempts))
		}
		// The comment's eighth and last try is due 127 minutes after the
		// first.
		run.AdvanceClock(time.Minute << 6)
		if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		run.Step()
		settle(run)

		item = mustRead(t, read)
		wantHandoff(t, item, repository.HandoffEffectFailed)
		if !item.Closed {
			t.Error("Work Item is open, want the closure that waited for the merge Stage's poll to end it after the Handoff ended that Stage")
		}
		wantNotMerged(t, run)
	})
}
