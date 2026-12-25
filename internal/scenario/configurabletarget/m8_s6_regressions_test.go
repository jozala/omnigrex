package configurabletarget_test

// Regression scenarios of M8 slice S6 "Lifecycle" that its implementation
// needed besides the acceptance scenarios (m8_s6_test.go): crashes, races, and
// GitHub acting first.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// commentsPathOf is where a comment on the Issue number is posted.
func commentsPathOf(number int) string { return issuePathOf(number) + "/comments" }

// The comment of merged fails for good, and W-1 is closed all the same: the
// Attempt completed with the merge, so nothing is handed off (UI-Q30).
func TestAFailedActionOfAMergeClosesTheWorkItemAllTheSame(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "failed-action-closes", true, func(t *testing.T, run *lifecycleRun) {
		run.GitHub().KeepReferencedIssuesOpen()
		run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPost, Path: commentsPathOf(linkedIssue), Body: mergedComment, Status: http.StatusUnprocessableEntity})
		run.proposes("published")
		run.approves()
		number := run.opened(deliveryFlow)
		settleForADay(run.Run)
		run.wantMergedRecorded()
		run.wantClosed(deliveryFlow, number, repository.AttemptCompleted)
		if handoff := run.item(1).Attempts[0].Handoff; handoff != nil {
			t.Errorf("Handoff = %+v, want none: the Attempt had completed", handoff)
		}
	})
}

// GitHub closes the Issue with the merge (Closes #N) before Omnigrex closes W-1.
// That cuts off neither the outcome nor its actions, W-1 is closed only after
// them, and Omnigrex leaves the state of the Issue alone (UI-Q30): whether the
// event tells of the closed Issue while the actions run, or the poll that finds
// the merge, whose response was lost, reads it.
func TestGitHubClosingTheIssueFirstCutsNothingOff(t *testing.T) {
	t.Parallel()
	for workflow, state := range map[string]repository.AttemptState{
		deliveryFlow: repository.AttemptCompleted, lingeringFlow: repository.AttemptCancelled,
	} {
		for told, lost := range map[string]bool{"by the event": false, "by the poll": true} {
			lifecycleScenario(t, "github-closes-first/"+workflow+"/"+told, true, func(t *testing.T, run *lifecycleRun) {
				// The events of the merge are handled before the first try of its
				// comment.
				closed := false
				run.GitHub().BeforeCall(http.MethodPost, commentsPathOf(linkedIssue), func() {
					run.must(run.StepOthers(t.Context()))
					closed = run.issue(linkedIssue).State == "closed"
					if item := run.item(1); item.Closed || item.Attempts[0].State != state {
						t.Errorf("W-1 is closed: %t, with %s, want it open with its Attempt %s while the actions run", item.Closed, described(item.Attempts), state)
					}
				})
				missed := func() int { return 1 }
				run.proposes("published")
				run.approves(scriptedagent.Hook(func(context.Context) error {
					if lost {
						missed = run.GitHub().InjectFault(fakegithub.Fault{
							Method: http.MethodPut, Path: fmt.Sprintf("%s/%d/merge", pullsAPI, run.proposal()), Status: http.StatusBadGateway, AfterApply: true, Times: 1,
						})
					}
					return nil
				}))
				number := run.opened(workflow)
				run.settled()
				if !closed || missed() != 1 {
					t.Errorf("the Issue was closed when Omnigrex commented on the merge: %t, after %d lost responses, want GitHub to have closed it", closed, missed())
				}
				run.wantMergedRecorded()
				run.wantClosed(workflow, number, state)
				comments := slices.DeleteFunc(run.mirrored(number), func(comment string) bool { return !strings.Contains(comment, mergedComment) })
				if len(comments) != 1 {
					t.Errorf("comments of merged = %q, want one", comments)
				}
				if states := run.setStates(number); len(states) != 0 {
					t.Errorf("Omnigrex set the Issue to the states %q, want none", states)
				}
			})
		}
	}
}

// Bob closes the Issue himself while the actions of the merge run: the
// conversation says so, and W-1 is still closed only after them. When he then
// reopens it before they ran, W-1 and the Issue are closed all the same. Ann,
// who closes W-1 in Omnigrex, closes it at once, and the actions still run.
func TestClosingWhileTheActionsOfAMergeRun(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		act     func(run *lifecycleRun)
		closed  bool
		actions []string
		states  []string
	}{
		"bob closes the Issue": {func(run *lifecycleRun) { run.CloseIssue(run.bob, linkedIssue) }, false, []string{"bob: Closed the Linked Issue."}, nil},
		"bob closes and reopens the Issue": {func(run *lifecycleRun) {
			run.CloseIssue(run.bob, linkedIssue)
			run.must(run.StepOthers(run.t.Context()))
			run.ReopenIssue(run.bob, linkedIssue)
		}, false, []string{"bob: Closed the Linked Issue."}, []string{"closed"}},
		"Ann closes W-1": {func(run *lifecycleRun) { run.must(run.core.Close(run.t.Context(), ann, "W-1")) }, true, []string{"Ann Nowak: Closed the Work Item."}, []string{"closed"}},
	} {
		lifecycleScenario(t, "closing-while-the-actions-run/"+name, true, func(t *testing.T, run *lifecycleRun) {
			run.GitHub().KeepReferencedIssuesOpen()
			before := 0
			run.GitHub().BeforeCall(http.MethodPost, commentsPathOf(linkedIssue), func() {
				before = len(run.actions())
				test.act(run)
				run.must(run.StepOthers(t.Context()))
				if run.item(1).Closed != test.closed {
					t.Errorf("W-1 is closed while the actions run: %t, want %t", !test.closed, test.closed)
				}
			})
			run.proposes("published")
			run.approves()
			number := run.opened(deliveryFlow)
			run.settled()
			run.wantMergedRecorded()
			run.wantClosed(deliveryFlow, number, repository.AttemptCompleted)
			if actions := run.actions()[before:]; !slices.Equal(actions, test.actions) {
				t.Errorf("human actions since the merge = %q, want %q", actions, test.actions)
			}
			if states := run.setStates(number); !slices.Equal(states, test.states) {
				t.Errorf("Omnigrex set the Issue to the states %q, want %q", states, test.states)
			}
		})
	}
}

// Between the merged outcome and the closing after its actions, nothing starts
// on W-1, for every way to act, and the reason is the merge: the Issue is still
// open, so nobody can reopen it.
func TestNothingStartsWhileAMergeCloses(t *testing.T) {
	t.Parallel()
	closed := regexp.MustCompile(`^the Change Proposal of the Work Item was merged, so no Stage works on it again\. Further work needs a new Work Item\.$`)
	lifecycleScenario(t, "nothing-starts-while-closing", true, func(t *testing.T, run *lifecycleRun) {
		run.GitHub().KeepReferencedIssuesOpen()
		looked := false
		run.GitHub().BeforeCall(http.MethodPost, commentsPathOf(linkedIssue), func() {
			looked = true
			if item := run.item(1); item.Closed || item.Attempts[0].State != repository.AttemptCompleted {
				t.Errorf("W-1 is closed: %t, with %s, want it open with its Attempt COMPLETED while the actions run", item.Closed, described(item.Attempts))
			}
			run.wantRefused(planningFlow, closed)
			resume, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann, Key: "resume-while-closing"})
			run.AddLabel(run.bob, linkedIssue, legacyStartLabel)
			run.must(run.StepOthers(t.Context()))
			if run.must(err); resume.Accepted || !closed.MatchString(resume.Reason) {
				t.Errorf("resume = %+v, want it refused because of the merge", resume)
			}
		})
		run.proposes("published")
		run.approves()
		number := run.opened(deliveryFlow)
		run.settled()
		if comments := omnigrexCommentsOn(t, run.Run, number); !slices.ContainsFunc(comments, func(comment string) bool {
			return strings.HasPrefix(visible(comment), "Omnigrex did not start a new Attempt of Workflow `delivery`: its Change Proposal was merged, so no Stage works on it again. Open a new Issue for further work.")
		}) {
			t.Errorf("Omnigrex answered the label with %q, want the merge as the reason", comments)
		}
		if !looked {
			t.Fatal("Omnigrex posted no comment of merged")
		}
		run.wantClosed(deliveryFlow, number, repository.AttemptCompleted)
	})
}

// Bob pushes to the Change Proposal and merges it while the merge Stage waits:
// the Stage never approved that head, but the merge closes W-1 without a Human
// Handoff (UI-Q30).
func TestAMergeAtAnotherHeadCloses(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]bool{"linked": true, "unlinked": false} {
		lifecycleScenario(t, "merge-at-another-head/"+name, linked, func(t *testing.T, run *lifecycleRun) {
			run.GitHub().KeepReferencedIssuesOpen()
			run.proposes("published")
			run.approves(meanwhile(run.Run, func() { run.must(run.GitHub().SetMergeability(run.proposal(), "unknown")) }))
			number := run.begin(deliveryFlow, linked)
			run.inState(deliveryFlow, 1, repository.AttemptActive)
			run.PushBranch(run.bob, changeProposalBranch, map[string]string{"bob.txt": "Greetings from bob.\n"})
			run.MergePullRequest(run.bob, run.proposal())
			run.settled()
			run.wantClosed(deliveryFlow, number, repository.AttemptCancelled)
			if outcomes := outcomesOf(run.item(1).Attempts[0], "merge"); slices.Contains(outcomes, "merged") {
				t.Errorf("merge outcomes = %q, want no merged for a head that nobody approved", outcomes)
			}
		})
	}
}

// Bob merges the Change Proposal while a github_checks Stage waits for its
// checks: W-1 is closed and its Attempt cancelled, not handed off, whether the
// event of the merge comes before the next poll or both are due at once, when
// the memory platform polls first and PostgreSQL applies the event first.
func TestAMergeWhileChecksAreAwaitedCloses(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]bool{"event-before-the-poll": true, "both-due-at-once": false} {
		mirrorScenario(t, "merge-while-checks-are-awaited/"+name, v3Files(v4Workflow), "", func(t *testing.T, mirror *mirrorRun) {
			run := &lifecycleRun{mirror}
			scriptProposal(run.Run)
			number := run.openIssueAfter(run.GitHub(), 0, unlinkedTitle, unlinkedDescription)
			run.bind(run.GitHub(), number, bindingLabelX)
			run.SetCheckRun(proposalHead(t, run.Run), baseline.CheckName, "in_progress", "")
			run.inState("x", 1, repository.AttemptActive)
			run.GitHub().KeepReferencedIssuesOpen()
			run.MergePullRequest(run.bob, run.proposal())
			if before {
				run.Step()
			}
			run.AdvanceClock(baseline.CIPollInterval)
			run.settled()
			run.wantClosed("x", number, repository.AttemptCancelled)
		})
	}
}

// Bob merges the Change Proposal, and GitHub leaves the Issue that it references
// open, as after a merge into another branch: Omnigrex closes both W-1 and the
// Issue. TestMergeByPersonClosesWorkItem has GitHub close the Issue itself.
func TestAPersonsMergeThatLeavesTheIssueOpenClosesIt(t *testing.T) {
	t.Parallel()
	for outcome, state := range map[string]repository.AttemptState{"published": repository.AttemptCompleted, "opened": repository.AttemptCancelled} {
		lifecycleScenario(t, "persons-merge-leaves-the-issue-open/"+outcome, true, func(t *testing.T, run *lifecycleRun) {
			run.GitHub().KeepReferencedIssuesOpen()
			run.proposes(outcome)
			number := run.opened(developmentFlow)
			run.MergePullRequest(run.bob, run.proposal())
			run.settled()
			run.wantClosed(developmentFlow, number, state)
			if states := run.setStates(number); !slices.Equal(states, []string{"closed"}) {
				t.Errorf("Omnigrex set the Issue to the states %q, want closed once", states)
			}
		})
	}
}

// Bob merges the Change Proposal of an Attempt in Human Handoff: W-1 is closed,
// the conversation says who merged, and the Handoff stays recorded. A merge
// that is delivered again after Carl reopened W-1 closes nothing.
func TestAMergeInHumanHandoffCloses(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "merge-in-human-handoff", true, func(t *testing.T, run *lifecycleRun) {
		run.proposes("published")
		run.Script(baseline.Reviewer, scriptedagent.ExhaustStepBudget(1))
		number := run.opened(deliveryFlow)
		run.inState(deliveryFlow, 1, repository.AttemptHumanHandoff)
		run.GitHub().KeepReferencedIssuesOpen()
		run.MergePullRequest(run.bob, run.proposal())
		deliveries := run.GitHub().Deliveries()
		merge := deliveries[len(deliveries)-1]
		run.settled()
		run.wantClosed(deliveryFlow, number, repository.AttemptHumanHandoff)
		if actions := run.actions(); actions[len(actions)-1] != "bob: Merged the Change Proposal." {
			t.Errorf("human actions = %q, want bob's merge last", actions)
		}

		run.must(run.core.Reopen(t.Context(), carl, "W-1"))
		run.settled()
		if merge.Event != "pull_request" || merge.Action != "closed" {
			t.Fatalf("the last delivery of the merge is %s.%s, want pull_request.closed", merge.Event, merge.Action)
		}
		run.Redeliver(merge.ID)
		run.settled()
		if run.item(1).Closed || run.issue(number).State != "open" {
			t.Error("the merge delivered again closed W-1, want it open since Carl reopened it")
		}
		run.wantRefused(planningFlow, regexp.MustCompile(`merged`))
	})
}

// Two people start planning at the same time: one start is accepted, and the
// other one learns that the Attempt is active or ran.
func TestTwoStartsAtTheSameTimeStartOneAttempt(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "two-starts-at-once", false, func(t *testing.T, run *lifecycleRun) {
		run.create(false)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", "# Plan\n\nGreet."))
		var results [2]configurabletarget.ActionResult
		var failures [2]error
		var both sync.WaitGroup
		for index, person := range []configurabletarget.Person{ann, carl} {
			both.Go(func() {
				results[index], failures[index] = run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{
					Kind: configurabletarget.ActionStart, Name: planningFlow, By: person, Key: "start-by-" + person.Name,
				})
			})
		}
		both.Wait()
		run.settled()
		for index := range results {
			run.must(failures[index])
		}
		if results[0].Accepted == results[1].Accepted {
			t.Errorf("results = %+v, want one accepted", results)
		}
		run.inState(planningFlow, 1, repository.AttemptCompleted)
		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"plan"}) {
			t.Errorf("admitted Stages = %q, want plan once", stages)
		}
	})
}

// A Work Item without a Linked Issue runs a Workflow that comments on it: the
// comment is skipped, and the merge closes W-1 (UI-Q14).
func TestAnActionOnTheIssueIsSkippedWithoutOne(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "skipped-without-an-issue", true, func(t *testing.T, run *lifecycleRun) {
		run.proposes("published")
		run.approves()
		run.begin(deliveryFlow, false)
		run.wantMergedRecorded()
		run.wantClosed(deliveryFlow, 0, repository.AttemptCompleted)
		if issues := run.GitHub().Projection().Issues; len(issues) != 0 {
			t.Errorf("Issues = %+v, want none", issues)
		}
		for _, mutation := range run.GitHub().Mutations() {
			if strings.Contains(mutation.Path, "/comments") {
				t.Errorf("Omnigrex posted %+v, want no comment", mutation)
			}
		}
	})
}

// The state indicators of a Work Item without a Linked Issue are skipped and
// logged, and shown once an Issue is linked (UI-Q14).
func TestStateIndicatorsAreSkippedWithoutALinkedIssue(t *testing.T) {
	t.Parallel()
	const waiting = "omnigrex:waiting-for-input"
	document := strings.Replace(askingDefinition, "stages:\n", "states:\n  waiting_for_input: {github_label: "+waiting+"}\nstages:\n", 1)
	reviewScenario(t, "indicators-without-an-issue", document, func(t *testing.T, reviewed *reviewedRun) {
		run := &lifecycleRun{&mirrorRun{conversationRun: reviewed.conversationRun, core: reviewed.observed.Operations()}}
		skipped := func() int {
			count := 0
			for _, record := range reviewed.observed.CoordinatorLogs() {
				if record.Message == "skipped the state indicators: the Work Item has no Linked Issue" && record.Attrs["work_item"] == run.item(1).ID && record.Attrs["attempt"] == "1" {
					count++
				}
			}
			return count
		}
		run.create(false)
		run.Script(baseline.Developer, scriptedagent.Finish("needs_input", "Which language?"))
		run.start("x", ann)
		before := skipped()
		if before == 0 {
			t.Errorf("logs = %+v, want the skipped indicators", reviewed.observed.CoordinatorLogs())
		}
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.settled()
		if labels := labelsOn(run.Run, number); !slices.Contains(labels, waiting) || skipped() != before {
			t.Errorf("labels of the linked Issue = %q after %d more skips, want %s and none", labels, skipped()-before, waiting)
		}
	})
}

// askingDefinition is one Stage that asks a question and then waits, and an
// action on the open Change Proposal.
const askingDefinition = `version: 1
close_on_merge: false
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      opened:
        kind: change_proposal_published
      needs_input:
        kind: needs_human_input
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_action: polish
        description: Polish the Change Proposal.
    outcomes:
      polished:
        kind: change_proposal_published
`

// The agent of a Work Item without a Linked Issue asks a question. Ann then
// links an Issue, on which bob answers, and the work goes on: the collaboration
// moved to the Issue (UI-Q15).
func TestAnIssueLinkedWhileAQuestionIsOpenTakesTheAnswer(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "issue-linked-later-takes-the-answer", workflowFile(askingDefinition), "", func(t *testing.T, mirror *mirrorRun) {
		run := &lifecycleRun{mirror}
		run.create(false)
		run.Script(baseline.Developer, scriptedagent.Finish("needs_input", "Which language?"))
		run.start("x", ann)
		if waits := run.item(1).Waits; len(waits) != 1 || !waits[0].Open() {
			t.Fatalf("waits = %+v, want the Stage to wait for the answer", waits)
		}
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.settled()
		run.Script(baseline.Developer, scriptedagent.AssessInput("English it is."),
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Published it."))
		run.Comment(run.bob, number, baseline.Answer)
		run.settled()
		run.inState("x", 1, repository.AttemptActive)
		if run.proposal() == 0 {
			t.Error("the answer on the linked Issue did not continue the Stage")
		}
	})
}

// Bob merges the Change Proposal of a Workflow with close_on_merge: false while
// its Attempt is idle: an action that needs an open one is refused, and the
// reason says that it was merged (UI-Q55).
func TestAnActionOnAMergedChangeProposalSaysMerged(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "action-on-merged-says-merged", workflowFile(askingDefinition), "", func(t *testing.T, mirror *mirrorRun) {
		run := &lifecycleRun{mirror}
		run.create(false)
		run.proposes("opened")
		run.start("x", ann)
		run.MergePullRequest(run.bob, run.proposal())
		run.settled()
		run.inState("x", 1, repository.AttemptActive)
		result, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "polish", By: ann, Key: "polish-merged"})
		if run.must(err); result.Accepted || result.Reason != "the Change Proposal #1 of the Work Item was merged, so no Stage works on it again. Further work needs a new Work Item." {
			t.Errorf("polish = %+v, want it refused because the Change Proposal was merged", result)
		}
	})
}

// publishingDefinition plans the Work Item, publishes the plan through a Side
// Pull Request, and has the Dispatcher start the slice S1.
const publishingDefinition = `version: 1
` + startedByHuman + `stages:
  plan:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - omnigrex_event: plan.ready
  publish:
    kind: repository_publish
    document: plan
    path: docs/plans/{work_item}.md
    message: "Publish the plan of {work_item}"
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        actions:
          - omnigrex_event: plan.published
  dispatch:
    profile: dispatcher
    instructions: Start the slices.
    inputs: [work_item]
    triggers:
      - omnigrex_event: plan.published
    outcomes:
      dispatched:
        kind: done
`

// Ann's Work Item without a Linked Issue publishes its plan and starts another
// one, which gets no Issue either. The texts on GitHub name it W-1, and what Omnigrex would comment on its
// Issue, also when Ann closes it, stands in its conversation alone.
func TestAWorkItemWithoutAnIssuePublishesAndStarts(t *testing.T) {
	t.Parallel()
	files := s3Files(publishingDefinition, s3Slice("started_by:\n  - workflow: milestone\n    max_per_source: 5\n"), nil)
	mirrorScenario(t, "publishes-and-starts-without-an-issue", files, "", func(t *testing.T, mirror *mirrorRun) {
		run := &lifecycleRun{mirror}
		run.create(false)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", "# Plan\n\nGreet."))
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", "Started S1."))
		run.Script(baseline.Developer, scriptedagent.Finish("asks", "Which language?"))
		run.start("milestone", ann)
		run.inState("milestone", 1, repository.AttemptActive)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()

		projection := run.GitHub().Projection()
		if len(projection.PullRequests) != 1 || len(projection.Issues) != 0 {
			t.Fatalf("Pull Requests = %+v and Issues = %+v, want the Side Pull Request alone", projection.PullRequests, projection.Issues)
		}
		side := projection.PullRequests[0].Number
		if body := visible(run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Body); body != "Omnigrex publishes revision P1 of the plan of W-1 to `docs/plans/w-1.md` from the Stage `publish`.\n\n"+
			"This Side Pull Request is not the Change Proposal of W-1: merging it publishes the plan and does not close W-1." {
			t.Errorf("body of the Side Pull Request = %q", body)
		}
		for _, text := range []string{
			fmt.Sprintf("Omnigrex opened the Side Pull Request #%d, which publishes the plan of this Work Item to `docs/plans/w-1.md` from the Stage `publish`. It is not this Work Item's Change Proposal.", side),
			"Started W-2 in the Workflow slice.",
		} {
			if entries := run.conversation(); !slices.ContainsFunc(entries, func(entry configurabletarget.ConversationEntry) bool {
				return entry.Text == text && entry.Author.Kind == configurabletarget.PersonOmnigrex && entry.CommentID == 0
			}) {
				t.Errorf("conversation = %+v, want the message %q by Omnigrex that is of no comment", entries, text)
			}
		}
		reported := func(entry configurabletarget.ConversationEntry) bool {
			return strings.HasPrefix(entry.Text, "This Work Item was closed, but closing it closes none of the Work Items that Omnigrex started from it.") &&
				strings.Contains(entry.Text, "W-2")
		}
		if entries := run.conversation(); !slices.ContainsFunc(entries, reported) {
			t.Errorf("conversation = %+v, want the report of the slice that stays open", entries)
		}
	})
}

// pullRequestFlow comments on and labels its open Change Proposal, and starts
// one Stage by a label on it, by an action, by a Review, and by a push.
const pullRequestFlow = `version: 1
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      opened:
        kind: change_proposal_published
        actions:
          - github_comment: Look at this.
            on: change_proposal
          - github_label_add: work:open
            on: change_proposal
  rework:
    profile: developer
    instructions: Improve the Change Proposal.
    inputs: [work_item, change_proposal]
    max_activations_per_attempt: 10
    triggers:
      - github_label: work:rework
        on: change_proposal
      - omnigrex_action: rework
        description: Improve the Change Proposal.
      - review: changes_requested
      - github_push: change_proposal
    outcomes:
      reworked:
        kind: done
`

// The collaboration of a Work Item without a Linked Issue does not reach its
// Pull Request either (UI-Q14): a comment and a label on it are skipped, and a
// label, a command, and omnigrex:run made on it start nothing, stay, and get no
// answer. A push and a Review still count, because they belong to the Code Host.
// With a Linked Issue all of them take effect.
func TestAPullRequestWithoutALinkedIssueTakesNoCollaboration(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]bool{"linked": true, "unlinked": false} {
		mirrorScenario(t, "collaboration-on-the-pull-request/"+name, workflowFile(pullRequestFlow), "", func(t *testing.T, mirror *mirrorRun) {
			run := &lifecycleRun{mirror}
			run.proposes("opened")
			run.begin("x", linked)
			run.inState("x", 1, repository.AttemptActive)
			pull := run.proposal()
			labels := func() []string { return run.GitHub().Projection().PullRequests[0].Labels }
			said := func() []string {
				var texts []string
				for _, comment := range run.commentsOn(pull) {
					if omnigrexApp.MatchString(comment.User.Login) {
						texts = append(texts, visible(comment.Body))
					}
				}
				return texts
			}
			if said := said(); slices.Contains(labels(), "work:open") != linked || slices.Equal(said, []string{"Look at this."}) != linked || !linked && len(said) != 0 {
				t.Errorf("the Pull Request has the labels %q and the comments %q, want the ones of the Workflow: %t", labels(), said, linked)
			}

			// does runs step, which starts one Turn that ends with ending, or
			// none.
			does := func(what string, starts bool, ending scriptedagent.Intent, step func()) {
				t.Helper()
				turns, comments := len(run.AgentTurns()), len(said())
				if starts {
					run.Script(baseline.Developer, ending)
				}
				step()
				run.settled()
				if started := len(run.AgentTurns()) - turns; started == 1 != starts || !starts && started != 0 {
					t.Errorf("%s started %d Turns, want one: %t", what, started, starts)
				}
				if said := said(); !starts && len(said) != comments {
					t.Errorf("Omnigrex answered %s with %q, want no answer", what, said[comments:])
				}
			}
			reworked, exhausted := scriptedagent.Finish("reworked", "Improved it."), scriptedagent.ExhaustStepBudget(1)
			does("the label", linked, reworked, func() { run.AddLabel(run.bob, pull, "work:rework") })
			does("the command", linked, reworked, func() { run.Comment(run.bob, pull, "/omnigrex rework") })
			does("the Review", true, reworked, func() { run.SubmitReview(run.bob, pull, githubapi.ReviewRequestChanges, "Greet louder.") })
			does("the push", true, exhausted, func() {
				run.PushBranch(run.bob, changeProposalBranch, map[string]string{"bob.txt": "Greetings from bob.\n"})
			})
			run.inState("x", 1, repository.AttemptHumanHandoff)
			does("omnigrex:run", linked, reworked, func() { run.AddLabel(run.bob, pull, legacyStartLabel) })
			if attempts := len(run.item(1).Attempts); attempts == 2 != linked {
				t.Errorf("Attempts = %d, want a second one: %t", attempts, linked)
			}
			for _, label := range []string{"work:rework", legacyStartLabel} {
				if slices.Contains(labels(), label) == linked {
					t.Errorf("labels = %q, want %s consumed: %t", labels(), label, linked)
				}
			}
		})
	}
}

// earlyDefinition acts on its Change Proposal before there is one: with the
// outcome that starts development, and when it hands off.
const earlyDefinition = `version: 1
` + startedByHuman + `on_handoff:
  - github_comment: Help is needed.
    on: change_proposal
  - github_label_add: work:stuck
    on: change_proposal
    ignore_failure: true
stages:
  plan:
    profile: planner
    instructions: Plan the Work Item.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - github_comment: Planned.
            on: change_proposal
          - github_label_add: work:planned
            on: change_proposal
            ignore_failure: true
          - omnigrex_event: plan.ready
      blocked:
        kind: blocked
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// An action on the Change Proposal that comes next while there is none is
// skipped, and what follows it runs. Without a Linked Issue it is skipped
// whether there is one or not (UI-Q14), so Omnigrex does not look for it: the
// Attempt that hands off and the one after it go on.
func TestAnActionOnAMissingChangeProposalIsSkippedWithoutALinkedIssue(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]bool{"linked": true, "unlinked": false} {
		mirrorScenario(t, "acts-before-the-change-proposal/"+name, workflowFile(earlyDefinition), "", func(t *testing.T, mirror *mirrorRun) {
			run := &lifecycleRun{mirror}
			searches := func() int {
				count := 0
				for _, request := range run.GitHub().Requests() {
					if request.Method == http.MethodGet && request.Path == pullsAPI {
						count++
					}
				}
				return count
			}
			// skipped are the kinds of the skipped effects of the Attempt.
			skipped := func(attempt int) []string {
				var kinds []string
				for _, effect := range run.item(1).Effects {
					if effect.Attempt == attempt && effect.OnChangeProposal && effect.State == repository.EffectSkipped && effect.Tries == 0 {
						kinds = append(kinds, effect.Kind)
					}
				}
				return kinds
			}
			both := []string{"github_comment", "github_label_add"}

			before := 0
			run.Script(planner, meanwhile(run.Run, func() { before = searches() }), scriptedagent.Finish("blocked", "Which language?"))
			run.begin("x", linked)
			settleForADay(run.Run)
			run.inState("x", 1, repository.AttemptHumanHandoff)
			if !slices.Equal(skipped(1), both) {
				t.Errorf("the skipped actions of on_handoff are %q, want %q", skipped(1), both)
			}
			if searched := searches() != before; searched != linked {
				t.Errorf("Omnigrex looked for the Change Proposal: %t, want %t", searched, linked)
			}

			run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan))
			run.proposes("published")
			run.resume()
			settleForADay(run.Run)
			run.inState("x", 2, repository.AttemptCompleted)
			if !slices.Equal(skipped(2), both) {
				t.Errorf("the skipped actions of the outcome are %q, want %q", skipped(2), both)
			}
		})
	}
}

// proposalText is the text of the one Pull Request.
func (run *lifecycleRun) proposalText() string {
	run.t.Helper()
	pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
	if len(pulls) != 1 {
		run.t.Fatalf("Pull Requests = %q, want the one Change Proposal", describedPulls(pulls))
	}
	return pulls[0].Body
}

// proposalWrites counts the times that Omnigrex changed the text of the Pull
// Request.
func (run *lifecycleRun) proposalWrites() int {
	run.t.Helper()
	writes := 0
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Method == http.MethodPatch && mutation.Path == issuePathOf(run.proposal()) && omnigrexApp.MatchString(mutation.Actor) {
			writes++
		}
	}
	return writes
}

// resume resumes W-1 through the core as Ann, and runs to quiescence.
func (run *lifecycleRun) resume() {
	run.t.Helper()
	result, err := run.core.Act(run.t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann, Key: uuid.NewString()})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("resuming W-1 = %+v, want it accepted", result)
	}
	run.settled()
}

// An Attempt whose Workflow keeps the Work Item open takes the line that closes
// the Linked Issue out of the text of the open Change Proposal, which an
// earlier Attempt opened to close it: the merge then closes neither the Issue
// nor W-1 (UI-Q30, Q50). Everything else in the text stays, with what Bob wrote
// into it.
func TestAWorkflowThatKeepsTheWorkItemOpenTakesTheClosingLineOut(t *testing.T) {
	t.Parallel()
	const written = "Merge this after lunch.\r\n\r\nCloses the discussion of #2.\r\n\r\n"
	for name, play := range map[string]struct {
		// workflow follows development. starts starts it.
		workflow string
		starts   func(run *lifecycleRun, number int)
	}{
		"another Workflow in Omnigrex": {keptFlow, func(run *lifecycleRun, _ int) { run.start(keptFlow, ann) }},
		"another Workflow by label": {handmergedFlow, func(run *lifecycleRun, number int) {
			run.AddLabel(run.bob, number, bindingLabelOf(handmergedFlow))
			run.settled()
		}},
		"the same Workflow with a new Definition": {developmentFlow, func(run *lifecycleRun, _ int) {
			run.CommitDefaultBranch(run.bob, map[string]string{".omnigrex/workflows/" + developmentFlow + ".yaml": developmentDefinition(staysOpen, "develop")})
			run.resume()
		}},
	} {
		lifecycleScenario(t, "takes-the-closing-line-out/"+name, true, func(t *testing.T, run *lifecycleRun) {
			run.proposes("published")
			number := run.opened(developmentFlow)
			run.inState(developmentFlow, 1, repository.AttemptCompleted)
			before := run.proposalText()
			run.must(run.GitHub().EditPullRequestBody(run.bob, run.proposal(), written+before))

			run.Script(baseline.Developer, scriptedagent.PublishChanges("Shortened the greeting."), scriptedagent.Finish("published", "Shortened it."))
			if play.workflow == keptFlow {
				run.approves()
			}
			play.starts(run, number)
			run.inState(play.workflow, 2, repository.AttemptCompleted)
			if want := written + strings.Replace(before, fmt.Sprintf("Closes #%d\n\n", number), "", 1); before == want || run.proposalText() != want {
				t.Errorf("the text of the Change Proposal is\n%q\nwant\n%q", run.proposalText(), want)
			}
			if writes := run.proposalWrites(); writes != 1 {
				t.Errorf("Omnigrex wrote the text %d times, want once", writes)
			}

			if play.workflow != keptFlow {
				run.MergePullRequest(run.bob, run.proposal())
				run.settled()
			}
			if pull := run.GitHub().Projection().PullRequests[0]; !pull.Merged {
				t.Fatalf("Pull Request = %+v, want it merged", pull)
			}
			if run.item(1).Closed || run.issue(number).State != "open" {
				t.Errorf("after the merge W-1 is closed: %t, and Issue #%d is %s; want both open (UI-Q30)", run.item(1).Closed, number, run.issue(number).State)
			}
		})
	}
}

// Taking the line out is tried again after a lost response, which then finds it
// gone and writes nothing, and hands nothing off while GitHub refuses it: the
// Workflow goes on without it.
func TestAFailureToTakeTheClosingLineOutStopsNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fault  fakegithub.Fault
		writes int
		closes []int
	}{
		"a lost response": {fakegithub.Fault{Status: http.StatusBadGateway, AfterApply: true, Times: 1}, 1, nil},
		"every try fails": {fakegithub.Fault{Status: http.StatusBadGateway, Times: -1}, 0, []int{linkedIssue}},
	} {
		lifecycleScenario(t, "fails-to-take-the-closing-line-out/"+name, true, func(t *testing.T, run *lifecycleRun) {
			run.proposes("published")
			run.opened(developmentFlow)
			tc.fault.Method, tc.fault.Path = http.MethodPatch, issuePathOf(run.proposal())
			hits := run.GitHub().InjectFault(tc.fault)
			run.Script(baseline.Developer, scriptedagent.PublishChanges("Shortened the greeting."), scriptedagent.Finish("published", "Shortened it."))
			run.start(handmergedFlow, ann)
			settleForADay(run.Run)
			run.inState(handmergedFlow, 2, repository.AttemptCompleted)
			if hits() == 0 || run.proposalWrites() != tc.writes {
				t.Errorf("the change of the text failed %d times and was written %d times, want at least one failure and %d writes", hits(), run.proposalWrites(), tc.writes)
			}
			run.wantProposal(tc.closes...)
		})
	}
}

// A merge Stage that starts the Attempt waits for the closing line to be taken
// out, too, as a first Turn does: a merge that came first would close the Linked
// Issue, and with it W-1 (UI-Q30, Q50). When every try fails, the work goes on,
// and the merge closes them.
func TestAMergeWaitsUntilTheClosingLineIsTakenOut(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		// fails is how many tries fail.
		fails  int
		closes bool
	}{
		"one try fails":   {1, false},
		"every try fails": {8, true},
	} {
		lifecycleScenario(t, "merge-waits-for-the-closing-line/"+name, true, func(t *testing.T, run *lifecycleRun) {
			run.proposes("published")
			run.approves(meanwhile(run.Run, func() {
				run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: fmt.Sprintf("%s/%d/merge", pullsAPI, run.proposal()), Status: http.StatusForbidden, Times: 1})
			}))
			number := run.opened(deliveryFlow)
			run.inState(deliveryFlow, 1, repository.AttemptHumanHandoff)

			run.CommitDefaultBranch(run.bob, map[string]string{".omnigrex/workflows/" + deliveryFlow + ".yaml": mergingDefinition(staysOpen, mergedEnds+mergedActions)})
			hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(run.proposal()), Status: http.StatusBadGateway, Times: tc.fails})
			run.resume()
			settleForADay(run.Run)
			run.inState(deliveryFlow, 2, repository.AttemptCompleted)
			if stages := run.item(1).Attempts[1].Activations; len(stages) != 1 || stages[0].Stage != "merge" {
				t.Errorf("the second Attempt ran %+v, want the merge Stage alone", stages)
			}
			if pull := run.GitHub().Projection().PullRequests[0]; !pull.Merged || hits() != tc.fails {
				t.Errorf("Pull Request = %+v after %d failed tries, want it merged after %d", pull, hits(), tc.fails)
			}
			if closed := run.issue(number).State == "closed"; closed != tc.closes || run.item(1).Closed != tc.closes {
				t.Errorf("after the merge Issue #%d is closed: %t, and W-1: %t; want both %t", number, closed, run.item(1).Closed, tc.closes)
			}
		})
	}
}

// A Change Proposal without the line costs no write, and a Workflow that closes
// the Work Item adds none: Omnigrex then closes the Work Item and its Issue
// itself.
func TestAWorkflowThatClosesTheWorkItemLeavesTheTextOfTheChangeProposal(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "leaves-the-text-without-the-closing-line", true, func(t *testing.T, run *lifecycleRun) {
		run.proposes("published")
		number := run.opened(handmergedFlow)
		again := func() {
			run.Script(baseline.Developer, scriptedagent.PublishChanges("Shortened the greeting."), scriptedagent.Finish("published", "Shortened it."))
		}
		again()
		run.resume()
		run.inState(handmergedFlow, 2, repository.AttemptCompleted)
		again()
		run.start(developmentFlow, ann)
		run.inState(developmentFlow, 3, repository.AttemptCompleted)
		run.wantProposal()
		if writes := run.proposalWrites(); writes != 0 {
			t.Errorf("Omnigrex wrote the text of the Change Proposal %d times, want never", writes)
		}
		run.MergePullRequest(run.bob, run.proposal())
		run.settled()
		if !run.item(1).Closed || run.issue(number).State != "closed" {
			t.Errorf("after the merge W-1 is closed: %t, and Issue #%d is %s; want both closed", run.item(1).Closed, number, run.issue(number).State)
		}
	})
}

// While the Workflow keeps the Work Item open, open_pr refuses a text that would
// close the Linked Issue by its merge, tells the agent what to write instead,
// and posts nothing; a text that names the Issue without closing it is accepted
// (UI-Q50). A Workflow that closes the Work Item takes any text.
func TestOpenPRRefusesToCloseAnIssueThatStaysOpen(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		workflow, title, body string
		refused               bool
	}{
		"a keyword in the text":       {handmergedFlow, "Add the greeting", "Adds what was asked.\n\nFixes #2.", true},
		"a keyword in the title":      {handmergedFlow, "Closes acme/widgets#2: add the greeting", "Adds what was asked.", true},
		"across title and text":       {handmergedFlow, "Bug fixes", "#2 asked for a greeting.", false},
		"another Issue":               {handmergedFlow, "Add the greeting", "Fixes #1. Part of #2.", false},
		"a Workflow that closes both": {developmentFlow, "Add the greeting", "Fixes #2.", false},
	} {
		lifecycleScenario(t, "open-pr-closes-an-issue-that-stays-open/"+name, true, func(t *testing.T, run *lifecycleRun) {
			open := func(title, body string) scriptedagent.Intent {
				return scriptedagent.Invoke(mcp.ToolOpenPR, map[string]any{"title": title, "body": body})
			}
			intents := []scriptedagent.Intent{scriptedagent.PublishChanges("Added the greeting."), open(tc.title, tc.body)}
			opened := 0
			if tc.refused {
				intents = append(intents, scriptedagent.Hook(func(context.Context) error {
					opened = len(run.GitHub().Projection().PullRequests)
					return nil
				}), open("Add the greeting", "Adds what was asked. Part of #2."))
			}
			run.Script(baseline.Developer, append(intents, scriptedagent.Finish("published", "Published it."))...)
			run.opened(tc.workflow)
			run.inState(tc.workflow, 1, repository.AttemptCompleted)
			if opened != 0 {
				t.Errorf("the refused open_pr opened %d Pull Requests, want none", opened)
			}
			var answers []string
			for index, call := range run.AgentCalls() {
				if call.Tool == mcp.ToolOpenPR {
					answers = append(answers, run.AgentResults()[index])
				}
			}
			const instead = "names Issue #2 without closing it, such as Part of #2"
			if refused := strings.Contains(answers[0], instead); refused != tc.refused {
				t.Errorf("open_pr answered %q, want it refused: %t", answers[0], tc.refused)
			}
			if tc.refused {
				run.wantProposal()
			}
		})
	}
}

// A merge that ends an Attempt whose merged outcome does not reaches the Source
// Work Item in the order in which it happened: merged, then the end of the
// Attempt, whose reason is the merge, then the closing (UI-Q30, M7-Q37, Q78).
// While merged wakes the Dispatcher, a later event replaces the one that waits.
func TestTheSourceHearsOfTheMergeBeforeWhatFollowsIt(t *testing.T) {
	t.Parallel()
	const merged = "slice.merged"
	slice := strings.Replace(mergingDefinition("on_cancel:\n  - omnigrex_event: "+sliceCancelled+"\n    to: source\n",
		"        actions:\n          - omnigrex_event: "+merged+"\n            to: source\n"), startedByHuman, startedBy(byMilestone), 1)
	for name, tc := range map[string]struct {
		// events are what the Dispatcher subscribes to, and last its last one,
		// with its reason.
		events []string
		last   string
	}{
		"the end of the Attempt": {[]string{merged, sliceCancelled}, sliceCancelled + " from Stage merge of W-2, a Started Work Item in Workflow slice, because its Change Proposal was merged, which ended its Attempt."},
		"the closing":            {[]string{merged, sliceCancelled, definition.EventWorkItemClosed}, definition.EventWorkItemClosed + " from W-2, a Started Work Item in Workflow slice, because it was closed."},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(10, tc.events...), slice, nil))
				dispatchOne(run, "dispatched", 2)
				scriptProposal(run)
				approveWith(run)
				startMilestone(t, run, maintainer, source)
				settle(run)

				prompts := profilePrompts(run, dispatcher)
				if len(prompts) != 3 {
					t.Fatalf("the Dispatcher ran %d Turns, want 3: for the start, for %s, and for what follows", len(prompts), merged)
				}
				if eventSection(prompts[1], merged) == "" || !strings.Contains(prompts[2], "Event "+tc.last) {
					t.Errorf("the Dispatcher's prompts end with\n%s\n---\n%s\nwant %s and then: Event %s", prompts[1], prompts[2], merged, tc.last)
				}
			})
		})
	}
}

// A person who merges the Change Proposal of a Started Work Item ends its
// Attempt, and the Source Work Item hears that the merge did, whether the event
// of the merge ends the Attempt or the poll of a merge Stage does, which finds
// a merge at a head that nobody approved.
func TestTheSourceHearsThatAPersonsMergeEndedTheAttempt(t *testing.T) {
	t.Parallel()
	slice := strings.Replace(mergingDefinition("on_cancel:\n  - omnigrex_event: "+sliceCancelled+"\n    to: source\n", mergedEnds), startedByHuman, startedBy(byMilestone), 1)
	for name, test := range map[string]struct{ polled, closes bool }{
		"by the event": {}, "by the poll of the merge Stage": {polled: true},
		"by the event, and GitHub closes the Issue": {closes: true}, "by the poll, and GitHub closes the Issue": {polled: true, closes: true},
	} {
		polled := test.polled
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(10, sliceCancelled), slice, nil))
				if !test.closes {
					run.GitHub().KeepReferencedIssuesOpen()
				}
				dispatchOne(run, "dispatched", 1)
				scriptProposal(run)
				proposal := func() fakegithub.ProjectedPullRequest { return run.GitHub().Projection().PullRequests[0] }
				approveWith(run, meanwhile(run, func() {
					if polled {
						if err := run.GitHub().SetMergeability(proposal().Number, "unknown"); err != nil {
							t.Error(err)
						}
						return
					}
					run.MergePullRequest(maintainer, proposal().Number)
				}))
				startMilestone(t, run, maintainer, source)
				if polled {
					run.PushBranch(maintainer, proposal().Head, map[string]string{"alice.txt": "Greetings from alice.\n"})
					run.MergePullRequest(maintainer, proposal().Number)
				}
				run.Step()
				settle(run)

				prompts := profilePrompts(run, dispatcher)
				const want = "Event " + sliceCancelled + " from Stage "
				const reason = " of W-2, a Started Work Item in Workflow slice, because its Change Proposal was merged, which ended its Attempt."
				if last := prompts[len(prompts)-1]; len(prompts) != 2 || !strings.Contains(last, want) || !strings.Contains(last, reason) {
					t.Errorf("the Dispatcher ran %d Turns, and its last prompt ends with\n%s\nwant 2 Turns and: %s...%s", len(prompts), last, want, reason)
				}
			})
		})
	}
}

// checkedDefinition waits for the checks of its Change Proposal, and then for
// those of the default branch.
const checkedDefinition = `version: 1
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      opened:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
          - omnigrex_event: main.requested
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 1h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed: {}
      failed: {}
  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 1h
    triggers:
      - omnigrex_event: main.requested
    outcomes:
      passed:
        ends_attempt: true
      failed: {}
`

// The checks belong to the Code Host, so a github_checks Stage reads those of
// the Change Proposal and of the default branch without a Linked Issue too.
func TestChecksAreReadWithoutALinkedIssue(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "checks-without-an-issue", workflowFile(checkedDefinition), "", func(t *testing.T, mirror *mirrorRun) {
		run := &lifecycleRun{mirror}
		pass := func(head string) {
			run.SetCheckSuite(head, "CI", "completed", "success")
			run.SetCheckRun(head, baseline.CheckName, "completed", "success")
		}
		pass(run.GitHub().DefaultBranchHead())
		run.proposes("opened", meanwhile(run.Run, func() { pass(run.GitHub().Projection().PullRequests[0].HeadSHA) }))
		run.begin("x", false)
		run.inState("x", 1, repository.AttemptCompleted)
		attempt := run.item(1).Attempts[0]
		for _, stage := range []string{"ci", "main_checks"} {
			if outcomes := outcomesOf(attempt, stage); !slices.Equal(outcomes, []string{"passed"}) {
				t.Errorf("the outcomes of %s are %q, want passed", stage, outcomes)
			}
		}
	})
}

// Ann starts rework in Omnigrex on a Work Item that Bob's label started
// development on: the label of development goes from the Issue, as it does when
// another label starts the next Workflow.
func TestAStartInOmnigrexRemovesTheEarlierBindingLabel(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "start-removes-the-earlier-label", true, func(t *testing.T, run *lifecycleRun) {
		run.proposes("published")
		number := run.opened(developmentFlow)
		labels := func() []string {
			var names []string
			for _, label := range run.issue(number).Labels {
				names = append(names, label.Name)
			}
			return names
		}
		if !slices.Contains(labels(), bindingLabelOf(developmentFlow)) {
			t.Fatalf("labels = %q, want the binding label of development", labels())
		}
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Shortened the greeting."), scriptedagent.Finish("published", "Shortened it."))
		run.start(reworkFlow, ann)
		run.inState(reworkFlow, 2, repository.AttemptCompleted)
		if slices.ContainsFunc(labels(), func(label string) bool { return strings.HasPrefix(label, bindingLabelOf("")) }) {
			t.Errorf("labels = %q, want no binding label", labels())
		}
	})
}

// The Workflow of the Work Item starts again only by a resume while the Work
// Item is open.
func TestTheWorkflowThatRanStartsAgainOnlyByAResume(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "own-workflow-needs-a-resume", true, func(t *testing.T, run *lifecycleRun) {
		run.proposes("published")
		run.opened(developmentFlow)
		run.inState(developmentFlow, 1, repository.AttemptCompleted)
		run.wantRefused(developmentFlow, regexp.MustCompile("^the Workflow `development` ran on the Work Item already\\. Resume the work to start it again\\.$"))
	})
}

// While GitHub does not answer, the query of the actions of a Work Item whose
// Attempt runs has what that Attempt offers, since it does not need the default
// branch. Without an ACTIVE Attempt, the Definitions of the default branch decide
// what a person may do, so of that the query has what needs none of them. It drops
// nothing in silence (UI-Q41): in place of the actions that only the default branch
// knows it has one without a name, with why they are missing. Those are the starts
// in every state, and without an ACTIVE Attempt also the declared actions.
func TestTheActionsOfARunningAttemptNeedNoDefaultBranch(t *testing.T) {
	t.Parallel()
	for outcome, state := range map[string]repository.AttemptState{"drafted": repository.AttemptActive, "planned": repository.AttemptCompleted} {
		lifecycleScenario(t, "actions-while-github-is-down/"+outcome, true, func(t *testing.T, run *lifecycleRun) {
			run.Script(planner, scriptedagent.FinishWithOutput(outcome, "Planned the greeting.", plan))
			run.opened(planningFlow)
			run.inState(planningFlow, 1, state)
			var down []fakegithub.Fault
			read := map[string]bool{}
			for _, request := range run.GitHub().Requests() {
				if request.Method == http.MethodGet && !read[request.Path] {
					read[request.Path] = true
					down = append(down, fakegithub.Fault{Method: http.MethodGet, Path: request.Path, Status: http.StatusServiceUnavailable})
				}
			}
			end := run.GitHub().InjectOutage(down...)
			defer end()
			actions, err := run.core.Available(t.Context(), "W-1")
			if err != nil {
				t.Fatalf("the actions of W-1: %v, want what is possible without the default branch", err)
			}
			wantOnly := func(kind configurabletarget.ActionKind, name string, admissible bool) {
				t.Helper()
				var found []configurabletarget.AvailableAction
				for _, action := range actions {
					if action.Kind == kind {
						found = append(found, action)
					}
				}
				if len(found) != 1 || found[0].Name != name || found[0].Admissible != admissible || !admissible && !outageReason.MatchString(found[0].Reason) {
					t.Errorf("the actions %s of W-1 are %+v, want only the one with the name %q, admissible: %t, or that the Code Host cannot be reached now", kind, found, name, admissible)
				}
			}
			wantOnly(configurabletarget.ActionStart, "", false)
			wantOnly("close", "", true)
			if state == repository.AttemptActive {
				wantOnly(configurabletarget.ActionDeclared, "replan", true)
				return
			}
			wantOnly(configurabletarget.ActionDeclared, "", false)
			wantOnly(configurabletarget.ActionResume, "", false)
		})
	}
}

// A person's Review in Omnigrex is posted on the pull request that it judged
// also when the Work Item has no Linked Issue, once and in their order, also
// after a lost response, a refused try, and a repeated key (UI-Q26, Q33).
// Everything else has no place to be posted at, and neither has a Review from
// before the pull request. An Issue that is linked later gets none of that
// (UI-Q16), and the next Review is on the pull request and not on the Issue.
func TestAReviewWithoutALinkedIssueIsPostedOnItsPullRequest(t *testing.T) {
	t.Parallel()
	const early, message = "Go on like this.", "Greet them soon."
	const first, second, third = "Greet them by name.", "Now it reads well.", "Greet them once more."
	reviewScenario(t, "core-review-without-a-linked-issue", pullRequestFlow, func(t *testing.T, reviewed *reviewedRun) {
		run := &lifecycleRun{&mirrorRun{conversationRun: reviewed.conversationRun, core: reviewed.observed.Operations()}}
		give := func(person configurabletarget.Person, key string, verdict configurabletarget.Verdict, text string, comments ...configurabletarget.InlineComment) {
			t.Helper()
			_, err := reviewed.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{Person: person, Key: key, Verdict: verdict, Text: text, Comments: comments})
			run.must(err)
		}
		run.create(false)
		give(carol, "review-0", configurabletarget.VerdictNone, early)
		run.proposes("opened")
		run.start("x", ann)
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", message))
		run.settled()
		pull := run.proposal()
		if posted := run.commentsOn(pull); len(posted) != 0 {
			t.Fatalf("comments on the pull request = %+v, want none before a Review of it", posted)
		}

		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: commentsPathOf(pull), Body: first, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		down := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: commentsPathOf(pull), Body: second, Status: http.StatusServiceUnavailable, Times: 2})
		run.Script(baseline.Developer, scriptedagent.Finish("reworked", "Improved it."))
		give(carol, "review-1", configurabletarget.VerdictChangesRequested, first, inlineRecorded...)
		give(carol, "review-2", configurabletarget.VerdictApproved, second)
		run.settled()
		give(dan, "review-1", configurabletarget.VerdictApproved, "Not mine.")
		run.settled()
		if lost() != 1 || down() != 2 {
			t.Errorf("lost responses = %d and refused comments = %d, want 1 and 2", lost(), down())
		}
		wantPosted := func(what string, count int) []githubapi.IssueComment {
			t.Helper()
			posted := run.commentsOn(pull)
			if len(posted) != count {
				t.Fatalf("comments on the pull request %s = %+v, want one for each of the %d Reviews of it", what, posted, count)
			}
			return posted
		}
		posted := wantPosted("without a Linked Issue", 2)
		wantPostedReview(t, posted[0], carol, regexp.MustCompile(`requested changes`), first, inlineRecorded)
		wantPostedReview(t, posted[1], carol, regexp.MustCompile(`approved`), second, nil)
		if issues := run.GitHub().Projection().Issues; len(issues) != 0 {
			t.Errorf("Issues = %+v, want none: nobody asked for one", issues)
		}

		number := run.openIssueAfter(run.GitHub(), 0, unlinkedTitle, unlinkedDescription)
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.settled()
		wantPosted("after the link", 2)
		if texts := run.mirrored(number); len(texts) != 0 {
			t.Errorf("comments on the Issue after the link = %q, want nothing replayed (UI-Q16)", texts)
		}
		give(carol, "review-3", configurabletarget.VerdictApproved, third)
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", message))
		run.settled()
		wantPostedReview(t, wantPosted("with the Linked Issue", 3)[2], carol, regexp.MustCompile(`approved`), third, nil)
		if texts := run.mirrored(number); len(texts) != 1 || !strings.Contains(texts[0], message) {
			t.Errorf("comments on the Issue = %q, want the message %q alone (UI-Q33)", texts, message)
		}
		if failure, err := run.core.MirroringFailure(t.Context(), "W-1"); err != nil || failure != "" {
			t.Errorf("MirroringFailure() = (%q, %v), want none", failure, err)
		}
	})
}

// The Review waits for no Issue that was asked for either: while GitHub creates
// none, the Review is on its pull request all the same, and the messages before
// it wait for the Issue.
func TestAReviewDoesNotWaitForTheIssueThatWasAskedFor(t *testing.T) {
	t.Parallel()
	const message, text = "Greet them soon.", "Now it reads well."
	reviewScenario(t, "core-review-before-the-issue", pullRequestFlow, func(t *testing.T, reviewed *reviewedRun) {
		run := &lifecycleRun{&mirrorRun{conversationRun: reviewed.conversationRun, core: reviewed.observed.Operations()}}
		run.create(false)
		run.proposes("opened")
		run.start("x", ann)
		pull := run.proposal()
		down := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusForbidden, Times: -1})
		run.must(run.core.CreateIssue(t.Context(), ann, "W-1"))
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", message))
		_, err := reviewed.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictApproved, Text: text})
		run.must(err)
		run.settled()
		if posted := run.commentsOn(pull); down() == 0 || len(run.GitHub().Projection().Issues) != 0 || len(posted) != 1 || !strings.Contains(posted[0].Body, text) {
			t.Errorf("comments on the pull request = %+v after %d refused Issues, want carol's Review alone", posted, down())
		}
	})
}

// A Review that GitHub refuses for now holds up nothing but later Reviews: a
// message that Ann writes after it is on the Issue before the Review is tried
// again (decision 0109).
func TestAReviewThatGitHubRefusesHoldsUpNoMessage(t *testing.T) {
	t.Parallel()
	const message, text = "Greet them soon.", "Now it reads well."
	reviewScenario(t, "refused-review-holds-up-no-message", pullRequestFlow, func(t *testing.T, reviewed *reviewedRun) {
		run := &lifecycleRun{&mirrorRun{conversationRun: reviewed.conversationRun, core: reviewed.observed.Operations()}}
		reviewed.propose()
		number, pull := reviewedPull-1, run.proposal()
		down := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: commentsPathOf(pull), Status: http.StatusServiceUnavailable, Times: 1})
		_, err := reviewed.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictApproved, Text: text})
		run.must(err)
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", message))
		run.Step()
		holds := func(number int, text string) bool {
			return slices.ContainsFunc(run.commentsOn(number), func(comment githubapi.IssueComment) bool { return strings.Contains(comment.Body, text) })
		}
		if down() != 1 || holds(pull, text) || !holds(number, message) {
			t.Errorf("after %d refused Reviews the pull request has the comments %+v and the Issue %+v, want no Review and Ann's message", down(), run.commentsOn(pull), run.commentsOn(number))
		}
		run.settled()
		if !holds(pull, text) {
			t.Errorf("comments on the pull request = %+v, want carol's Review", run.commentsOn(pull))
		}
	})
}

// A backup that was restored lost the Attempts of W-1, but the pull request that
// its work opened is still there. A Review of it in Omnigrex is recorded and
// posted and starts nothing, and the first start continues it, or is refused
// once it was merged, as every later one.
func TestTheFirstStartFindsTheChangeProposalThatIsThere(t *testing.T) {
	t.Parallel()
	const text = "Greet them by name."
	for name, merged := range map[string]bool{"open": false, "merged": true} {
		reviewScenario(t, "first-start-with-a-change-proposal/"+name, pullRequestFlow, func(t *testing.T, reviewed *reviewedRun) {
			run := &lifecycleRun{&mirrorRun{conversationRun: reviewed.conversationRun, core: reviewed.observed.Operations()}}
			run.create(false)
			run.PushBranch(run.bob, changeProposalBranch, map[string]string{"greeting.txt": "Hello!\n"})
			marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: run.item(1).ID, OperationID: "open-pr"})
			run.must(err)
			client, token := developerClient(t, run.Run)
			_, err = client.OpenPullRequest(t.Context(), token, scenario.Owner, scenario.Repository, githubapi.OpenPullRequestRequest{
				Title: "Add the greeting", Body: "Adds what was asked.", Head: changeProposalBranch, Base: "main", Marker: marker,
			})
			run.must(err)
			run.settled()

			_, err = reviewed.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: text})
			run.must(err)
			run.settled()
			pull := run.proposal()
			reviewed.wantReviews(recorded(carol, configurabletarget.VerdictChangesRequested, run.GitHub().Projection().PullRequests[0].HeadSHA, text))
			if posted := run.commentsOn(pull); len(posted) != 1 || !strings.Contains(posted[0].Body, text) || len(run.item(1).Attempts) != 0 {
				t.Errorf("comments on the pull request = %+v with %s, want carol's Review and no Attempt", posted, described(run.item(1).Attempts))
			}

			if merged {
				run.MergePullRequest(run.bob, pull)
				run.settled()
				run.wantRefused("x", regexp.MustCompile(`merged`))
				return
			}
			run.Script(baseline.Developer, scriptedagent.ExhaustStepBudget(1))
			run.start("x", ann)
			item := run.item(1)
			adopted, err := githubprovider.DecodePullRequest(item.ChangeProposal)
			if run.must(err); len(item.Attempts) != 1 || adopted.Number != int64(pull) {
				t.Errorf("the Change Proposal after the start = %+v with %s, want #%d adopted", adopted, described(item.Attempts), pull)
			}
		})
	}
}
