package configurabletarget_test

// M8 slice S9, scenarios beside the acceptance ones: what was missed while
// GitHub collaboration was off, and what waits when it is turned off or on.

import (
	"regexp"
	"strings"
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

// wantStates checks whether W-1 and its Linked Issue number are closed.
func (run *settingRun) wantStates(when string, number int, workItem, issue bool) {
	run.t.Helper()
	if closed, state := run.item(1).Closed, run.issue(number).State; closed != workItem || (state == "closed") != issue {
		run.t.Fatalf("%s, W-1 is closed: %t, and the Issue is %s, want W-1 closed: %t, and the Issue closed: %t", when, closed, state, workItem, issue)
	}
}

// endingWorkflow is talkingWorkflow whose Attempt ends with its Stage.
var endingWorkflow = strings.Replace(talkingWorkflow, "        kind: done\n", "        kind: done\n        ends_attempt: true\n", 1)

// leftApart leaves W-1, whose Attempt completed, and its Linked Issue in
// different states: closed is closed while the collaboration is off, the other
// is open, and then the collaboration is on again. It returns the number of the
// Issue.
func (run *settingRun) leftApart(closed string) int {
	run.t.Helper()
	number := run.create(true)
	run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked."))
	run.start("x", ann)
	run.turned(false)
	if closed == "W-1" {
		run.must(run.core.Close(run.t.Context(), ann, "W-1"))
		run.settled()
	} else {
		run.changesNothing("closing the Issue", func() { run.CloseIssue(run.bob, number) })
	}
	run.turnedOnQuietly(number)
	run.wantStates("with the collaboration on again", number, closed == "W-1", closed != "W-1")
	return number
}

// A Work Item and its Linked Issue were left in different states while the
// collaboration was off. What bob does on the Issue once it is on again is new
// and counts by the state that the Issue has then, and nothing writes the state
// that the Work Item got meanwhile to the Issue (UI-Q42).
func TestAnActOnAnIssueThatWasLeftApartCounts(t *testing.T) {
	t.Parallel()
	const name = "integration-back-on-syncs-new-activity/left apart/"
	for _, label := range []string{bindingLabelX, legacyStartLabel} {
		settingScenario(t, name+label+" on the open Issue of the closed W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart("W-1")
			run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
			run.bind(run.GitHub(), number, label)
			run.settled()
			run.wantStates("after bob's "+label, number, false, false)
			run.inState("x", 2, repository.AttemptCompleted)
			wantComments(t, run.mirrored(number), didBy(ann, "started"), holds(talkedText), holds(talkedText))
		})
		settingScenario(t, name+label+" on the closed Issue of the open W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart("the Issue")
			run.AddLabel(run.bob, number, label)
			run.settled()
			run.wantStates("after bob's "+label, number, false, true)
			run.inState("x", 1, repository.AttemptCompleted)
			// The label of its own Workflow belongs to an open Work Item, so it is
			// no request that is refused.
			comments := []func(string) string{didBy(ann, "started"), holds(talkedText)}
			if label == legacyStartLabel {
				comments = append(comments, holds("closed"))
			}
			wantComments(t, run.mirrored(number), comments...)
		})
	}
	settingScenario(t, name+"bob reopens and closes the Issue of the open W-1 at once", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("the Issue")
		run.ReopenIssue(run.bob, number)
		run.CloseIssue(run.bob, number)
		run.settled()
		run.wantStates("after bob's acts", number, true, true)
	})
	settingScenario(t, name+"bob reopens an Issue whose closing was missed", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1")
		run.CloseIssue(run.bob, number)
		run.settled()
		// As if the webhook of the closing had been lost while it was off.
		item := run.item(1)
		item.Mirror.LeftApart = true
		_, err := run.repositories().WorkItems.Save(t.Context(), item)
		run.must(err)
		run.ReopenIssue(run.bob, number)
		run.settled()
		run.wantStates("after bob's reopening", number, false, false)
	})
}

// An edit of a title on either side leaves the states of the two apart, and so
// does a day after it. Ann's next closing or reopening in Omnigrex writes the
// state to the Issue (UI-Q42).
func TestAnEditLeavesTheStatesApart(t *testing.T) {
	t.Parallel()
	for _, closed := range []string{"W-1", "the Issue"} {
		settingScenario(t, "integration-back-on-syncs-new-activity/an edit after only "+closed+" was closed", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart(closed)
			for _, title := range []string{"Greet all", "Greet everybody"} {
				if title == "Greet all" {
					run.must(run.core.EditTexts(t.Context(), ann, "W-1", title, unlinkedDescription))
				} else {
					run.must(run.GitHub().EditIssueTitle(run.bob, number, title))
				}
				run.settled()
				settleForADay(run.Run)
				run.wantStates("after an edit of the title", number, closed == "W-1", closed != "W-1")
				run.wantCurrentTexts(title, unlinkedDescription)
				if shown := run.issue(number).Title; shown != title {
					t.Errorf("the title of the Issue = %q, want %q", shown, title)
				}
			}
			if closed == "W-1" {
				run.must(run.core.Reopen(t.Context(), ann, "W-1"))
			}
			run.must(run.core.Close(t.Context(), ann, "W-1"))
			run.settled()
			run.wantStates("after Ann closed W-1", number, true, true)
		})
	}
}

// The log says why an action on a linked Work Item was skipped.
func TestASkippedActionSaysThatTheCollaborationIsOff(t *testing.T) {
	t.Parallel()
	settingScenario(t, "integration-off-skips-kinds/the reason", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		run.create(true)
		run.turned(false)
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked."))
		run.start("x", ann)
		if skipped := run.logged(regexp.MustCompile("^skipped an action: GitHub collaboration is off$"), ""); skipped != 1 {
			t.Errorf("the log says %d times that an action was skipped because GitHub collaboration is off, want once", skipped)
		}
	})
}
