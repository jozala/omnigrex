package configurabletarget_test

// M8 slice S9, scenarios beside the acceptance ones: what was missed while
// GitHub collaboration was off, and what waits when it is turned off or on.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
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

// endingWorkflow is talkingWorkflow whose Attempt ends with its Stage, and whose
// command starts it again.
var endingWorkflow = strings.NewReplacer(
	"        kind: done\n", "        kind: done\n        ends_attempt: true\n",
	"        description: Talk once more.\n", "        description: Talk once more.\n        reactivates: [completed]\n",
).Replace(talkingWorkflow)

// leftApart leaves W-1, whose Stage ended, and its Linked Issue in different
// states: closed is closed while the collaboration is off, the other is open,
// and then the collaboration is on again. The one Turn does first before it
// ends. It returns the number of the Issue.
func (run *settingRun) leftApart(closed string, first ...scriptedagent.Intent) int {
	run.t.Helper()
	number := run.create(true)
	run.Script(baseline.Developer, append(first, scriptedagent.Finish("talked", "Talked."))...)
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

// asks has bob add the label ask on the Issue or Pull Request number, or give
// the command ask there.
func (run *settingRun) asks(number int, ask string) {
	run.t.Helper()
	if strings.HasPrefix(ask, "/") {
		run.Comment(run.bob, number, ask)
	} else {
		run.AddLabel(run.bob, number, ask)
	}
	run.settled()
}

// talkCommand is the command that runs the action of talkingWorkflow.
const talkCommand = "/omnigrex talk"

// A Work Item and its Linked Issue were left in different states while the
// collaboration was off. What bob does on the Issue once it is on again is new
// and counts by the state that the Issue has then, and nothing writes the state
// that the Work Item got meanwhile to the Issue (UI-Q42).
func TestAnActOnAnIssueThatWasLeftApartCounts(t *testing.T) {
	t.Parallel()
	const name = "integration-back-on-syncs-new-activity/left apart/"
	for _, ask := range []string{bindingLabelX, legacyStartLabel, talkCommand} {
		settingScenario(t, name+ask+" on the open Issue of the closed W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart("W-1")
			run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
			run.asks(number, ask)
			run.wantStates("after bob's "+ask, number, false, false)
			run.inState("x", 2, repository.AttemptCompleted)
			if run.item(1).Mirror.LeftApart {
				t.Error("W-1 and its Issue still count as left apart after bob's start, want that ended")
			}
			wantComments(t, run.mirrored(number), didBy(ann, "started"), holds(talkedText), holds(talkedText))
		})
		settingScenario(t, name+ask+" on the closed Issue of the open W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart("the Issue")
			run.asks(number, ask)
			run.wantStates("after bob's "+ask, number, false, true)
			run.inState("x", 1, repository.AttemptCompleted)
			// The label of its own Workflow belongs to an open Work Item, so it is
			// no request that is refused.
			comments := []func(string) string{didBy(ann, "started"), holds(talkedText)}
			if ask != bindingLabelX {
				comments = append(comments, holds("the Issue is closed"))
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

// reviewedEndingWorkflow is endingWorkflow, which a person's Review that
// requests changes starts again too.
var reviewedEndingWorkflow = strings.Replace(endingWorkflow,
	"    triggers:\n", "    triggers:\n      - review: changes_requested\n        reactivates: [completed]\n", 1)

// On the Pull Request of a Work Item that was left apart from its Issue, a label
// or a command that starts an Attempt goes by the state of the Issue too. A
// review there and a start in Omnigrex go by the Work Item alone.
func TestAStartElsewhereThanOnAnIssueThatWasLeftApart(t *testing.T) {
	t.Parallel()
	const name = "integration-back-on-syncs-new-activity/left apart/"
	proposal := scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked.")
	for _, ask := range []string{legacyStartLabel, talkCommand} {
		settingScenario(t, name+ask+" on the Pull Request of the closed W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart("W-1", proposal)
			run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
			run.asks(run.proposal(), ask)
			run.wantStates("after bob's "+ask, number, false, false)
			run.inState("x", 2, repository.AttemptCompleted)
			if run.item(1).Mirror.LeftApart {
				t.Error("W-1 and its Issue still count as left apart after bob's start, want that ended")
			}
		})
		settingScenario(t, name+ask+" on the Pull Request of the open W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
			number := run.leftApart("the Issue", proposal)
			before := len(run.mirrored(number))
			run.asks(run.proposal(), ask)
			run.wantStates("after bob's "+ask, number, false, true)
			run.inState("x", 1, repository.AttemptCompleted)
			wantComments(t, run.mirrored(number)[before:], holds("the Issue is closed"))
		})
	}
	settingScenario(t, name+"bob's review of the open W-1", workflowFile(reviewedEndingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("the Issue", proposal)
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
		run.SubmitReview(run.bob, run.proposal(), githubapi.ReviewRequestChanges, "Greet them twice.")
		run.settled()
		run.wantStates("after bob's review", number, false, true)
		run.inState("x", 2, repository.AttemptCompleted)
	})
	settingScenario(t, name+"bob's review of the closed W-1", workflowFile(reviewedEndingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1", proposal)
		run.SubmitReview(run.bob, run.proposal(), githubapi.ReviewRequestChanges, "Greet them twice.")
		run.settled()
		run.wantStates("after bob's review", number, true, false)
		run.inState("x", 1, repository.AttemptCompleted)
		if !run.item(1).Mirror.LeftApart {
			t.Error("W-1 and its Issue no longer count as left apart after bob's review, want that unchanged")
		}
	})
	resume := configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann}
	settingScenario(t, name+"Ann resumes the open W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("the Issue")
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
		run.acts(resume)
		run.settled()
		run.wantStates("after Ann's resume", number, false, true)
		run.inState("x", 2, repository.AttemptCompleted)
	})
	settingScenario(t, name+"Ann resumes the closed W-1", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1")
		refused := resume
		refused.Key = "resume-1"
		if result, err := run.core.Act(t.Context(), "W-1", refused); err != nil || result.Accepted || !strings.Contains(result.Reason, "the Work Item is closed") {
			t.Errorf("resuming the closed W-1 = %+v, %v, want it refused because W-1 is closed", result, err)
		}
		run.settled()
		run.wantStates("after Ann's resume", number, true, false)
		run.inState("x", 1, repository.AttemptCompleted)
	})
}

// A Review of the closed W-1 leaves it closed, also one that is refused for
// its unknown verdict, whether W-1 was left apart from its Issue or not.
func TestAReviewLeavesTheClosedWorkItemClosed(t *testing.T) {
	t.Parallel()
	settingScenario(t, "a Review of a closed Work Item", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1")
		for _, apart := range []bool{true, false} {
			if !apart {
				run.CloseIssue(run.bob, number)
				run.settled()
			}
			for verdict, want := range map[configurabletarget.Verdict]error{"unknown": repository.ErrInvalid, configurabletarget.VerdictNone: nil} {
				_, err := run.reviewed.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
					Person: carol, Key: fmt.Sprintf("%s-%t", verdict, apart), Verdict: verdict, Text: "Just a Review.",
				})
				if !errors.Is(err, want) {
					t.Errorf("a Review with the verdict %s = %v, want %v", verdict, err, want)
				}
				if item := run.item(1); !item.Closed || item.Dormant || item.Mirror.LeftApart != apart {
					t.Errorf("after a Review with the verdict %s, W-1 is closed: %t, dormant: %t, left apart: %t, want it closed, and left apart: %t", verdict, item.Closed, item.Dormant, item.Mirror.LeftApart, apart)
				}
			}
		}
		run.settled()
		run.wantStates("after the Reviews", number, true, true)
		run.inState("x", 1, repository.AttemptCompleted)
	})
}

// The binding label of any Workflow starts the closed W-1 that was left apart
// from its open Issue: that of another one than it ran, and the first one ever.
func TestAnyWorkflowStartsOnAnIssueThatWasLeftApart(t *testing.T) {
	t.Parallel()
	const name = "integration-back-on-syncs-new-activity/left apart/"
	files := workflowFile(endingWorkflow)
	files[".omnigrex/workflows/y.yaml"] = endingWorkflow
	settingScenario(t, name+"another Workflow", files, func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1")
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
		run.bind(run.GitHub(), number, bindingLabelY)
		run.settled()
		run.wantStates("after bob's label", number, false, false)
		run.inState("y", 2, repository.AttemptCompleted)
	})
	settingScenario(t, name+"the first start", files, func(t *testing.T, run *settingRun) {
		number := run.create(true)
		run.turned(false)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()
		run.turnedOnQuietly(number)
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked."))
		run.bind(run.GitHub(), number, bindingLabelX)
		run.settled()
		run.wantStates("after bob's label", number, false, false)
		run.inState("x", 1, repository.AttemptCompleted)
	})
}

// Omnigrex stops between the save that reopens W-1 and the one that starts it.
// The label is handled again and starts the Workflow once. Only the composed
// memory target can stop and start again.
func TestACrashBetweenTheReopeningAndTheStartStartsOnce(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	stored := repositories
	crash := &crashes{after: 1}
	repositories.WorkItems = crashingItems{repositories.WorkItems, crash}
	composed := &composition{repositories: repositories}
	files := workflowFile(endingWorkflow)
	files[".omnigrex/workflows/y.yaml"] = endingWorkflow
	run, maintainer, number := composedRun(t, composed, files)
	run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked."))
	run.AddLabel(maintainer, number, bindingLabelX)
	run.Step()
	settle(run)

	read := func() repository.WorkItem {
		id, err := stored.WorkItems.Numbered(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		item, err := stored.WorkItems.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	item := read()
	item.Closed, item.Mirror.LeftApart = true, true
	if _, err := stored.WorkItems.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	crash.counting = func() bool { return true }
	run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
	run.AddLabel(maintainer, number, bindingLabelY)
	if err := run.StepOthers(t.Context()); !errors.Is(err, errStopped) {
		t.Fatalf("handling the label = %v, want Omnigrex stopped at its second write", err)
	}
	if item := read(); item.Closed || item.Mirror.LeftApart || !item.Dormant || item.Workflow != "x" || len(item.Attempts) != 1 {
		t.Fatalf("after the crash, W-1 is closed: %t, of the Workflow %s, with the Attempts %s, want it reopened and not started", item.Closed, item.Workflow, described(item.Attempts))
	}
	if err := composed.restart(composed.configure); err != nil {
		t.Fatal(err)
	}
	settleForADay(run)
	if item := read(); item.Closed || item.Workflow != "y" || len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Errorf("W-1 is closed: %t, of the Workflow %s, with the Attempts %s, want the second one of y completed", item.Closed, item.Workflow, described(item.Attempts))
	}
}

// A start on the open Issue that is refused, or that its person may not make,
// leaves the closed W-1 as it is. For the latter, Omnigrex does not even read
// the Issue.
func TestARefusedStartLeavesTheWorkItemClosed(t *testing.T) {
	t.Parallel()
	const name = "integration-back-on-syncs-new-activity/left apart/"
	settingScenario(t, name+"a Workflow that does not exist", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1")
		run.AddLabel(run.bob, number, bindingLabelY)
		run.settled()
		run.wantStates("after the refused label", number, true, false)
		run.inState("x", 1, repository.AttemptCompleted)
		wantComments(t, run.mirrored(number), didBy(ann, "started"), holds(talkedText), holds("Workflow"))
	})
	settingScenario(t, name+"a person who may only read", workflowFile(endingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("W-1")
		since := len(run.GitHub().Requests())
		run.AddLabel(run.User("eve", fakegithub.Read), number, legacyStartLabel)
		run.settled()
		reads := slices.DeleteFunc(run.GitHub().Requests()[since:], func(request fakegithub.Request) bool { return request.Path != issuePathOf(number) })
		if len(reads) != 0 {
			t.Errorf("Omnigrex called %+v for a person who may not start work, want no read of the Issue", reads)
		}
		run.wantStates("after eve's label", number, true, false)
		run.inState("x", 1, repository.AttemptCompleted)
	})
}

// The Issue was closed while the collaboration was off, and the Attempt of the
// open W-1 is still active. What bob asks of that Attempt on the closed Issue
// counts, since it starts no Attempt.
func TestAnActiveAttemptGoesOnWhateverTheIssueShows(t *testing.T) {
	t.Parallel()
	settingScenario(t, "integration-back-on-syncs-new-activity/left apart/an active Attempt", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.leftApart("the Issue")
		turns := len(run.AgentTurns())
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked again."))
		run.Comment(run.bob, number, "/omnigrex talk")
		run.settled()
		if started := len(run.AgentTurns()) - turns; started != 1 {
			t.Errorf("bob's command on the closed Issue started %d Turns, want one in the active Attempt", started)
		}
		run.wantStates("after the command", number, false, true)
		run.inState("x", 1, repository.AttemptActive)

		// Another Workflow is refused because of that Attempt, and not as on a
		// closed Issue.
		run.AddLabel(run.bob, number, bindingLabelY)
		run.settled()
		run.wantStates("after the label of another Workflow", number, false, true)
		run.inState("x", 1, repository.AttemptActive)
		comments := run.mirrored(number)
		if refusal := comments[len(comments)-1]; !strings.Contains(refusal, "is active") {
			t.Errorf("the refusal of another Workflow = %q, want it to name the active Attempt", refusal)
		}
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
