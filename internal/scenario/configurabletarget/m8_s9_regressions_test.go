package configurabletarget_test

// M8 slice S9, scenarios beside the acceptance ones: what was missed while the
// collaboration on GitHub was off, and what waits when it is turned off or on.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// bob closes the Linked Issue while the collaboration is off and the checks of
// the Change Proposal are awaited. Once it is on again, the merge Stage, which
// reads the Issue, merges all the same: the closing is not caught up (UI-Q42).
func TestAMissedClosingDoesNotEndTheMergeStage(t *testing.T) {
	t.Parallel()
	settingScenario(t, "integration-back-on-syncs-new-activity/a missed closing before the merge", workflowFile(wholeWorkflow), func(t *testing.T, run *settingRun) {
		number := run.create(true)
		run.proposes("opened")
		run.start("x", ann)
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Finishes the greeting."), scriptedagent.Finish("finished", "Finished it."))
		run.acts(configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "ship", By: ann})
		run.Step()
		run.turned(false)
		run.changesNothing("closing the Issue", func() { run.CloseIssue(run.bob, number) })
		run.turned(true)

		run.approves()
		run.SetCheckRun(run.GitHub().Projection().PullRequests[0].HeadSHA, "ci", "completed", "success")
		run.settled()
		if merged := run.GitHub().Projection().PullRequests[0]; !merged.Merged {
			t.Fatalf("Pull Request = %+v, want it merged; Attempts %s", merged, described(run.item(1).Attempts))
		}
		run.wantClosed("x", number, repository.AttemptCompleted)
	})
}

// A comment on the Linked Issue that Omnigrex holds is edited and another one
// deleted while the collaboration is off, which changes neither entry, also not
// later. An edit after it is on again counts (UI-Q42).
func TestAMissedChangeOfACommentIsNotCaughtUp(t *testing.T) {
	t.Parallel()
	settingScenario(t, "integration-back-on-syncs-new-activity/a missed change of a comment", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.create(true)
		edited, deleted := run.commented(run.bob, number, "Greet them."), run.commented(run.bob, number, "Greet nobody.")
		run.settled()
		run.turned(false)
		run.changesNothing("an edit of a comment", func() { run.must(run.GitHub().EditComment(run.bob, edited.ID, "Greet them twice.")) })
		run.changesNothing("a deletion of a comment", func() { run.must(run.GitHub().DeleteComment(run.bob, deleted.ID)) })
		run.turnedOnQuietly(number)

		run.must(run.GitHub().EditComment(run.bob, edited.ID, "Greet them once."))
		run.settled()
		if entries := countEntries(run.conversation(), "Greet them once."); entries != 1 {
			t.Errorf("%d entries say what the comment was edited to with the collaboration on, want one", entries)
		}
	})
}
