package configurabletarget_test

// M8 slice S9 "Integration setting" (M8 plan sections 2.3 and 2.8; design
// record UI-Q13, Q14, Q42, Q49, Q52; decision 0106). The scenarios run on every
// target (memory, and postgres in the integration tier). They are written from
// the plan and the record before the implementation.
//
// Expected behaviour of the targets:
//
//   - OMNIGREX_GITHUB_COLLABORATION turns the GitHub collaboration integration
//     off for the whole deployment. It is on by default (UI-Q13, Q49).
//   - Off, Omnigrex treats every Work Item as one without a Linked Issue: it
//     reads and writes no Issue, label, or Issue comment, and what happens there
//     changes nothing. The stored link stays. Asking for an Issue or linking one
//     is refused, and a binding label starts nothing.
//   - The Code Host goes on: pull requests, pushes, Reviews, checks, and merges
//     count, and a person's Review in Omnigrex is posted on the pull request
//     (UI-Q26, Q52).
//   - Collaboration kinds are skipped and logged, and the Workflow goes on
//     (UI-Q14).
//   - On again, what happens from then on syncs in both directions. What
//     happened, or still waited, while it was off is not caught up (UI-Q42).
//
// People act in Omnigrex through configurabletarget.Operations, and an operator
// changes the setting with Intake.Restart.

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// settingRun is a creatingRun whose operator can turn the GitHub collaboration
// integration off and on.
type settingRun struct {
	*creatingRun
	reviewed *reviewedRun
}

// settingScenario runs play as the scenario name on every target, each on a new
// Run of files, with the integration on.
func settingScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *settingRun)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		names := slices.Sorted(maps.Keys(conversationTargets))
		if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
			t.Fatalf("M8 S9 targets = %q, want every target", names)
		}
		for _, target := range names {
			t.Run(target, func(t *testing.T) {
				all := map[string]string{".omnigrex/team/planner.md": plannerProfile}
				maps.Copy(all, files)
				reviewed := newReviewedRun(t, conversationTargets[target], all)
				mirror := &mirrorRun{conversationRun: reviewed.conversationRun, core: reviewed.observed.Operations()}
				play(t, &settingRun{creatingRun: &creatingRun{&lifecycleRun{mirror}}, reviewed: reviewed})
			})
		}
	})
}

// turned restarts Omnigrex with the integration on or off.
func (run *settingRun) turned(on bool) {
	run.t.Helper()
	run.must(run.reviewed.observed.Restart(func(deployment *scenario.Deployment) { deployment.GitHubCollaborationOff = !on }))
}

// collaborationCalls are the calls to GitHub after the first since ones that
// read or write an Issue, a label, or an Issue comment. GitHub serves the
// comments of a pull request under its Issues API too: listing and posting
// those of the pull request pull, 0 for none, is how a person's Review gets
// there (UI-Q26), so these are no such calls.
func (run *settingRun) collaborationCalls(since, pull int) []string {
	var calls []string
	for _, request := range run.GitHub().Requests()[since:] {
		onPull := pull != 0 && request.Path == issuePathOf(pull)+"/comments" && (request.Method == http.MethodGet || request.Method == http.MethodPost)
		if !onPull && (strings.HasPrefix(request.Path, issuesPath) || strings.Contains(request.Path, "/labels")) {
			calls = append(calls, request.Method+" "+request.Path)
		}
	}
	return calls
}

// logged counts the coordinator's log records on W-1 whose message matches
// message, and one of whose attributes contains value.
func (run *settingRun) logged(message *regexp.Regexp, value string) int {
	run.t.Helper()
	id, count := run.item(1).ID, 0
	for _, record := range run.reviewed.observed.CoordinatorLogs() {
		if record.Attrs["work_item"] == id && message.MatchString(record.Message) &&
			slices.ContainsFunc(slices.Collect(maps.Values(record.Attrs)), func(attr string) bool { return strings.Contains(attr, value) }) {
			count++
		}
	}
	return count
}

// The messages of what is not done for want of the collaboration on GitHub.
var (
	ignoredMessage   = regexp.MustCompile(`(?i)ignored|skipped`)
	skippedMessage   = regexp.MustCompile(`(?i)skipped`)
	indicatorMessage = regexp.MustCompile(`(?i)skipped.*indicator`)
)

// held is everything of W-1 that an event of the collaboration could change. It
// leaves out times, since advancing the clock ages the ones that postgres stores.
func (run *settingRun) held() string {
	run.t.Helper()
	item := run.item(1)
	held := []string{run.state(), fmt.Sprintf("Issue #%d, %d Turns", item.Issue.Number, len(run.AgentTurns()))}
	for _, text := range item.Texts {
		held = append(held, fmt.Sprintf("text %q %q by %s", text.Title, text.Description, text.Author.Name))
	}
	for _, wait := range item.Waits {
		held = append(held, fmt.Sprintf("wait open: %t", wait.Open()))
	}
	for _, entry := range run.conversation() {
		held = append(held, fmt.Sprintf("entry %d, %s by %s, comment %d, edited %t, deleted %t: %q", entry.Position, entry.Kind, entry.Author.Name, entry.CommentID, entry.Edited, entry.Deleted, entry.Text))
	}
	return strings.Join(held, "\n")
}

// changesNothing checks that act, which is what, changes nothing of W-1.
func (run *settingRun) changesNothing(what string, act func()) {
	run.t.Helper()
	before := run.held()
	act()
	if err := run.StepOthers(run.t.Context()); err != nil {
		run.t.Errorf("after %s: %v", what, err)
	}
	if after := run.held(); after != before {
		run.t.Fatalf("%s changed W-1 while the integration is off (UI-Q42):\n%s\nwant:\n%s", what, after, before)
	}
}

// acts runs action on W-1, under a key of its own, which must be accepted.
func (run *settingRun) acts(action configurabletarget.HumanAction) {
	run.t.Helper()
	action.Key = uuid.NewString()
	result, err := run.core.Act(run.t.Context(), "W-1", action)
	if run.must(err); !result.Accepted {
		run.t.Fatalf("%s %s = %+v, want it accepted", action.Kind, action.Name, result)
	}
}

// wholeWorkflow takes a Work Item from a question to the merge. A label, a
// command, an action, a Review, and a push start rework.
const wholeWorkflow = `version: 1
` + startedByHuman + `states:
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
  idle: {github_label: omnigrex:idle}
stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      needs_input:
        kind: needs_human_input
      opened:
        kind: change_proposal_published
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
  finish:
    profile: developer
    instructions: Finish the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_action: ship
        description: Check, review, and merge the Change Proposal.
    outcomes:
      finished:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.finished
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.finished
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        ends_attempt: true
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: ci.passed
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_event: review.approved
    outcomes:
      conflicted:
        ends_attempt: true
      merged:
        ends_attempt: true
        actions:
          - github_comment: It is merged.
`

// integration-off-runs-development-to-merge (UI-Q13, Q14, Q26, Q42, Q52; M8 plan
// sections 2.3 and 2.8): the integration is turned off, and then W-1 runs from a
// question to the merge through Omnigrex alone, without a Linked Issue and with
// one that was linked before. bob goes on using the Linked Issue, and labels and
// commands on the pull request, which changes nothing. His push and his Review
// count, and Ann's Review is posted on the pull request. In the end W-1 is
// closed, and Omnigrex made no call about an Issue or a label.
func TestDevelopmentRunsToTheMergeWithTheIntegrationOff(t *testing.T) {
	t.Parallel()
	const answer, byAnn, plain = "English it is.", "Please greet them by name.", "I like the greeting."
	for _, linked := range []bool{false, true} {
		settingScenario(t, fmt.Sprintf("integration-off-runs-development-to-merge/linked %t", linked), workflowFile(wholeWorkflow), func(t *testing.T, run *settingRun) {
			number := run.create(linked)
			comments := 0
			if linked {
				comments = len(run.commentsOn(number))
			}
			run.turned(false)
			since := len(run.GitHub().Requests())

			run.Script(baseline.Developer, scriptedagent.Finish("needs_input", "Which language?"))
			run.start("x", ann)
			if waits := run.item(1).Waits; len(waits) != 1 || !waits[0].Open() {
				t.Fatalf("waits = %+v, want the Stage to wait for the answer", waits)
			}
			if calls := run.collaborationCalls(since, 0); len(calls) != 0 {
				t.Fatalf("Omnigrex called %q for the question, want no call about an Issue or a label while the integration is off (UI-Q42)", calls)
			}
			if linked {
				for _, event := range []struct {
					what string
					act  func()
				}{
					{"a comment on the Issue", func() { run.Comment(run.bob, number, "I would greet nobody.") }},
					{"an answer on the Issue", func() { run.Comment(run.bob, number, baseline.Answer) }},
					{"a steer on the Issue", func() { run.Comment(run.bob, number, "/omnigrex steer\nGreet in Latin.") }},
					{"an edit of the title of the Issue", func() { run.must(run.GitHub().EditIssueTitle(run.bob, number, "Greet nobody")) }},
					{"an edit of the body of the Issue", func() { run.EditIssueBody(run.bob, number, "Do not greet anybody.") }},
					{"a label on the Issue", func() { run.AddLabel(run.bob, number, legacyStartLabel) }},
					{"closing the Issue", func() { run.CloseIssue(run.bob, number) }},
					{"reopening the Issue", func() { run.ReopenIssue(run.bob, number) }},
				} {
					run.changesNothing(event.what, event.act)
				}
			}

			run.Script(baseline.Developer, scriptedagent.AssessInput("Ann chose English."),
				scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Published it."))
			run.acts(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: answer, By: ann})
			run.settled()
			run.inState("x", 1, repository.AttemptActive)
			pull := run.proposal()
			if pull == 0 {
				t.Fatal("Ann's answer in Omnigrex did not lead to the Change Proposal")
			}
			run.wantProposal()

			for _, event := range []struct {
				what, trigger string
				act           func()
			}{
				{"a label on the pull request", "work:rework", func() { run.AddLabel(run.bob, pull, "work:rework") }},
				{"a command on the pull request", "rework", func() { run.Comment(run.bob, pull, "/omnigrex rework") }},
				{"omnigrex:run on the pull request", "", func() { run.AddLabel(run.bob, pull, legacyStartLabel) }},
			} {
				turns, logs := len(run.AgentTurns()), run.logged(ignoredMessage, event.trigger)
				event.act()
				run.settled()
				if started := len(run.AgentTurns()) - turns; started != 0 {
					t.Errorf("%s started %d Turns, want none (UI-Q14)", event.what, started)
				}
				if run.logged(ignoredMessage, event.trigger) == logs {
					t.Errorf("%s is not logged as ignored (UI-Q14)", event.what)
				}
			}
			if labels := run.GitHub().Projection().PullRequests[0].Labels; !slices.Equal(labels, []string{legacyStartLabel, "work:rework"}) {
				t.Errorf("labels of the pull request = %q, want both of bob's as he left them", labels)
			}
			turns := len(run.AgentTurns())
			run.Comment(run.bob, pull, plain)
			run.settled()
			if started, entries := len(run.AgentTurns())-turns, countEntries(run.conversation(), plain); started != 0 || entries != 1 {
				t.Errorf("a plain comment on the pull request started %d Turns and became %d entries, want none and one, as without a Linked Issue", started, entries)
			}

			reworks := func(what string, step func()) {
				t.Helper()
				turns := len(run.AgentTurns())
				run.Script(baseline.Developer, scriptedagent.Finish("reworked", "Improved it."))
				step()
				run.settled()
				if started := len(run.AgentTurns()) - turns; started != 1 {
					t.Fatalf("%s started %d Turns, want one: it belongs to the Code Host (UI-Q52)", what, started)
				}
			}
			reworks("bob's push", func() {
				run.PushBranch(run.bob, changeProposalBranch, map[string]string{"bob.txt": "Greetings from bob.\n"})
			})
			reworks("bob's Review", func() { run.SubmitReview(run.bob, pull, githubapi.ReviewRequestChanges, "Greet louder.") })
			posted := len(run.GitHub().Projection().PullRequests[0].Comments)
			reworks("Ann's Review", func() {
				_, err := run.reviewed.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
					Person: ann, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: byAnn,
				})
				run.must(err)
			})
			if comments := run.GitHub().Projection().PullRequests[0].Comments[posted:]; len(comments) != 1 || comments[0].Author != developerBot {
				t.Errorf("comments on the pull request since Ann's Review = %+v, want her Review once (UI-Q26)", comments)
			}

			run.Script(baseline.Developer, scriptedagent.PublishChanges("Finishes the greeting."), scriptedagent.Finish("finished", "Finished it."))
			run.acts(configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "ship", By: ann})
			run.Step()
			run.approves()
			run.SetCheckRun(run.GitHub().Projection().PullRequests[0].HeadSHA, "ci", "completed", "success")
			run.settled()

			if calls := run.collaborationCalls(since, pull); len(calls) != 0 {
				t.Errorf("Omnigrex called %q, want no call about an Issue or a label while the integration is off (UI-Q42)", calls)
			}
			if merged := run.GitHub().Projection().PullRequests[0]; !merged.Merged {
				t.Fatalf("Pull Request = %+v, want it merged; Attempts %s", merged, described(run.item(1).Attempts))
			}
			run.wantClosed("x", 0, repository.AttemptCompleted)
			if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"develop", "develop", "rework", "rework", "rework", "finish", "review"}) {
				t.Errorf("admitted Stages = %q, want develop before and after the answer, three times rework, finish, and review", stages)
			}
			if stored := run.item(1); int(stored.Issue.Number) != number {
				t.Errorf("W-1 is linked to #%d, want still #%d (UI-Q42)", stored.Issue.Number, number)
			}
			if !linked {
				return
			}
			if labels := labelsOn(run.Run, number); run.issue(number).State != "open" || !slices.Equal(labels, []string{legacyStartLabel}) || len(run.commentsOn(number)) != comments+3 {
				t.Errorf("the Linked Issue is %s with the labels %q and %d new comments, want it as bob left it: open, with %s, and his 3 comments",
					run.issue(number).State, labels, len(run.commentsOn(number))-comments, legacyStartLabel)
			}
		})
	}
}

// integration-off-runs-development-to-merge, the Issues of others (UI-Q13, Q42;
// M8 plan section 2.8): while the integration is off, Ann cannot have an Issue
// for W-1 nor link one, and learns why. bob's binding label on an Issue starts
// nothing, stays, and gets no answer.
func TestNoIssueIsTakenUpWithTheIntegrationOff(t *testing.T) {
	t.Parallel()
	for name, kind := range map[string]configurabletarget.ActionKind{"create an Issue": configurabletarget.ActionCreateIssue, "link an Issue": configurabletarget.ActionLinkIssue} {
		settingScenario(t, "integration-off-takes-up-no-issue/"+name, workflowFile(wholeWorkflow), func(t *testing.T, run *settingRun) {
			run.create(false)
			number := run.openIssueAfter(run.GitHub(), 1, "Greeting?", "We never greet anyone.")
			run.turned(false)
			since := len(run.GitHub().Requests())
			before := run.held()
			result, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: kind, Target: fmt.Sprint(number), By: ann, Key: "issue-1"})
			if run.must(err); result.Accepted || result.Reason == "" {
				t.Errorf("%s = %+v, want it refused with the reason while the integration is off (UI-Q13)", kind, result)
			}
			run.settled()
			if after := run.held(); after != before {
				t.Errorf("the refused %s changed W-1:\n%s\nwant:\n%s", kind, after, before)
			}
			if calls := run.collaborationCalls(since, 0); len(calls) != 0 {
				t.Errorf("Omnigrex called %q, want no call about an Issue (UI-Q42)", calls)
			}
		})
	}
	settingScenario(t, "integration-off-takes-up-no-issue/bind an Issue", workflowFile(wholeWorkflow), func(t *testing.T, run *settingRun) {
		run.turned(false)
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.bindsNothing(number)
	})
}

// bindsNothing checks that the binding label that bob adds to the Issue number
// creates no Work Item, stays, and makes Omnigrex call nothing about an Issue.
func (run *settingRun) bindsNothing(number int) {
	run.t.Helper()
	since := len(run.GitHub().Requests())
	run.AddLabel(run.bob, number, bindingLabelX)
	failed := run.StepOthers(run.t.Context())
	if items := run.storedWorkItems(); len(items) != 0 {
		run.t.Fatalf("Work Items = %q after the binding label, want none while the integration is off (UI-Q42)", describedItems(items))
	}
	run.must(failed)
	run.settled()
	if calls := run.collaborationCalls(since, 0); len(calls) != 0 {
		run.t.Errorf("Omnigrex called %q for the binding label, want no call about an Issue (UI-Q42)", calls)
	}
	if labels := labelsOn(run.Run, number); !slices.Equal(labels, []string{bindingLabelX}) {
		run.t.Errorf("labels of the Issue = %q, want bob's %s as he left it", labels, bindingLabelX)
	}
}

// kindsWithoutIssue uses every collaboration kind of UI-Q14: the three actions
// on the Work Item and on its Change Proposal, a Stage indicator, a state
// indicator, and a label trigger on both.
const kindsWithoutIssue = `version: 1
` + startedByHuman + `states:
  idle: {github_label: omnigrex:idle}
stages:
  develop:
    profile: developer
    status: {github_label: work:developing}
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      opened:
        kind: change_proposal_published
        actions:
          - github_comment: Look at the greeting.
          - github_label_add: work:opened
          - github_label_remove: work:planned
          - github_comment: Look at this.
            on: change_proposal
          - github_label_add: work:open
            on: change_proposal
          - github_label_remove: work:draft
            on: change_proposal
          - omnigrex_event: proposal.opened
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item, {change_proposal: {optional: true}}]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: proposal.opened
      - github_label: work:polish
      - github_label: work:polish
        on: change_proposal
    outcomes:
      polished:
        kind: done
`

// collaboration-kinds-skipped-without-issue (UI-Q14, Q42; M8 plan section 2.8):
// W-1 has no Linked Issue and the integration is on, or it has one and the
// integration is off. Every collaboration action is skipped and logged with its
// kind, the label indicators are skipped and logged, a label
// starts nothing and stays, and the Workflow goes on to its next Stage.
//
// S6 covers with the integration on that github_comment on the Issue is skipped
// (TestAnActionOnTheIssueIsSkippedWithoutOne), and the state indicators
// (TestStateIndicatorsAreSkippedWithoutALinkedIssue).
func TestCollaborationKindsAreSkippedWithoutAnIssue(t *testing.T) {
	t.Parallel()
	for name, off := range map[string]bool{"integration on, no Linked Issue": false, "integration off, a Linked Issue": true} {
		settingScenario(t, "collaboration-kinds-skipped-without-issue/"+name, workflowFile(kindsWithoutIssue), func(t *testing.T, run *settingRun) {
			number := run.create(off)
			if off {
				run.AddLabel(run.bob, number, "work:planned")
				run.settled()
				run.turned(false)
			}
			since := len(run.GitHub().Requests())
			run.proposes("opened")
			run.Script(baseline.Developer, scriptedagent.Finish("polished", "Polished it."))
			run.start("x", ann)

			if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"develop", "polish"}) {
				t.Errorf("admitted Stages = %q, want develop and polish: the Workflow goes on (UI-Q14)", stages)
			}
			run.inState("x", 1, repository.AttemptActive)
			for _, action := range [][2]string{
				{"github_comment", "Look at the greeting."}, {"github_label_add", "work:opened"}, {"github_label_remove", "work:planned"},
				{"github_comment", "Look at this."}, {"github_label_add", "work:open"}, {"github_label_remove", "work:draft"},
			} {
				if _, effect := effectOf(t, run.item(1), action[0], action[1]); effect.State == repository.EffectPending || effect.State == repository.EffectFailed {
					t.Errorf("the action %s %q is %s, want it over: a skipped action holds nothing back (UI-Q14)", action[0], action[1], effect.State)
				}
			}
			for _, kind := range []string{"github_comment", "github_label_add", "github_label_remove"} {
				if logs := run.logged(skippedMessage, kind); logs != 2 {
					t.Errorf("%d log records say that a %s was skipped, want one for each of the two (UI-Q14)", logs, kind)
				}
			}
			if run.logged(indicatorMessage, "") == 0 {
				t.Error("no log record says that the label indicators were skipped (UI-Q14)")
			}

			pull, turns := run.proposal(), len(admittedStages(run.Run))
			if pull == 0 {
				t.Fatal("there is no Change Proposal")
			}
			on := []int{pull}
			if off {
				on = append(on, number)
			}
			for _, labelled := range on {
				run.AddLabel(run.bob, labelled, "work:polish")
				failed := run.StepOthers(t.Context())
				if stages := admittedStages(run.Run); len(stages) != turns {
					t.Fatalf("admitted Stages after the label on #%d = %q, want no further one (UI-Q14)", labelled, stages)
				}
				run.must(failed)
				run.settled()
			}
			if run.logged(ignoredMessage, "work:polish") == 0 {
				t.Error("no log record says that the label on the pull request was ignored (UI-Q14)")
			}
			if calls := run.collaborationCalls(since, 0); len(calls) != 0 {
				t.Errorf("Omnigrex called %q, want no call about an Issue, a label, or a comment (UI-Q14)", calls)
			}
			if labels := run.GitHub().Projection().PullRequests[0].Labels; !slices.Equal(labels, []string{"work:polish"}) {
				t.Errorf("labels of the pull request = %q, want bob's alone", labels)
			}
			if labels := labelsOn(run.Run, number); off && !slices.Equal(labels, []string{"work:planned", "work:polish"}) {
				t.Errorf("labels of the Linked Issue = %q, want bob's two alone", labels)
			}
		})
	}
}

// talkedText is what the talked outcome of talkingWorkflow comments.
const talkedText = "The talk is over."

// talkingWorkflow is one Stage that comments on the Issue when it ends, and
// that a person runs again.
const talkingWorkflow = `version: 1
` + startedByHuman + `stages:
  talk:
    profile: developer
    instructions: Talk about the Work Item.
    inputs: [work_item]
    max_activations_per_attempt: 10
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: talk
        description: Talk once more.
    outcomes:
      talked:
        kind: done
        actions:
          - github_comment: ` + talkedText + `
`

// talks runs the action talk as person, whose Turn says text, if any, and
// checks that the Turn ran.
func (run *settingRun) talks(person configurabletarget.Person, text string) {
	run.t.Helper()
	intents := []scriptedagent.Intent{scriptedagent.Finish("talked", "Talked.")}
	if text != "" {
		intents = append([]scriptedagent.Intent{scriptedagent.Invoke(postMessage, map[string]any{"body": text})}, intents...)
	}
	run.Script(baseline.Developer, intents...)
	turns := len(run.AgentTurns())
	run.acts(configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "talk", By: person})
	run.Step()
	if started := len(run.AgentTurns()) - turns; started != 1 {
		run.t.Fatalf("the action talk started %d Turns, want one", started)
	}
}

// says posts text as person in Omnigrex and runs to quiescence.
func (run *settingRun) says(person configurabletarget.Person, text string) {
	run.t.Helper()
	run.must(run.core.PostMessage(run.t.Context(), person, "W-1", text))
	run.settled()
}

// shownOnIssue is what the Issue number shows.
type shownOnIssue struct {
	title, body, state string
	labels, comments   []string
}

func (run *settingRun) shown(number int) shownOnIssue {
	run.t.Helper()
	issue := run.issue(number)
	shown := shownOnIssue{title: issue.Title, body: issue.Body, state: issue.State, labels: labelNames(issue)}
	for _, comment := range run.commentsOn(number) {
		shown.comments = append(shown.comments, comment.User.Login+": "+comment.Body)
	}
	return shown
}

// turnedOnQuietly turns the integration on again, and checks that a day later
// neither W-1 nor the Issue number changed: nothing is caught up.
func (run *settingRun) turnedOnQuietly(number int) {
	run.t.Helper()
	held, shown := run.held(), run.shown(number)
	run.turned(true)
	settleForADay(run.Run)
	if after := run.shown(number); !reflect.DeepEqual(after, shown) {
		run.t.Fatalf("turning the integration on changed the Issue #%d to\n%+v\nwant what it showed before, since what was missed is not caught up (UI-Q42)\n%+v", number, after, shown)
	}
	if after := run.held(); after != held {
		run.t.Fatalf("turning the integration on changed W-1 to\n%s\nwant what it was before, since what was missed is not caught up (UI-Q42)\n%s", after, held)
	}
}

// integration-back-on-syncs-new-activity (UI-Q42; M8 plan sections 2.3 and 2.8):
// GitHub fails while Ann writes and runs an action, so her message, the action,
// and the comment of its outcome still wait when the integration is turned off.
// Then both sides go on: Ann and an agent write in Omnigrex, Ann edits the texts,
// and bob comments on the Issue and edits it. Nothing crosses, and nothing of it
// does once the integration is on again. What is written from then on does, once
// and in order, and an edit makes the other side show its texts.
func TestTheIntegrationTurnedOnSyncsNewActivity(t *testing.T) {
	t.Parallel()
	const (
		early, byBobEarly         = "Let us start.", "I follow on GitHub."
		waiting                   = "This waits for GitHub."
		offByAnn, offByAgent      = "GitHub does not see this.", "I noted it in Omnigrex alone."
		offByBob                  = "Omnigrex does not see this."
		offTitle, offText         = "Greet in Omnigrex", "Greet everybody in Omnigrex."
		offBobTitle, offBobText   = "Greet on GitHub", "Greet everybody on GitHub."
		newByAnn, newByCarl       = "GitHub sees this again.", "And this one too."
		newByBob                  = "Omnigrex sees this again."
		newTitle, newText         = "Greet them all", "Greet everybody everywhere."
		lastByBobTitle, lastByBob = "Greet them warmly", "Greet everybody warmly."
	)
	settingScenario(t, "integration-back-on-syncs-new-activity/conversation and texts", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked."))
		number := run.opened("x")
		run.says(ann, early)
		first := run.commented(run.bob, number, byBobEarly)
		run.settled()
		before := []func(string) string{holds(talkedText), saidBy(ann, early, "")}
		wantComments(t, run.mirrored(number), before...)
		run.wantCommentEntries(wantedComment{first, configurabletarget.PersonGitHubUser, unchanged})

		end := run.GitHub().InjectOutage(
			fakegithub.Fault{Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Status: http.StatusServiceUnavailable},
			fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", waiting))
		run.talks(ann, "")
		if effect := run.item(1).Effects[len(run.item(1).Effects)-1]; effect.Kind != "github_comment" || effect.State != repository.EffectPending {
			t.Fatalf("the last effect during the outage = %+v, want the pending comment of the outcome", effect)
		}
		run.turned(false)
		end()
		since := len(run.GitHub().Requests())

		run.says(ann, offByAnn)
		run.talks(ann, offByAgent)
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", offTitle, offText))
		run.settled()
		run.changesNothing("a comment on the Issue", func() { run.Comment(run.bob, number, offByBob) })
		run.changesNothing("an edit of the title of the Issue", func() { run.must(run.GitHub().EditIssueTitle(run.bob, number, offBobTitle)) })
		run.changesNothing("an edit of the body of the Issue", func() { run.EditIssueBody(run.bob, number, offBobText) })
		settleForADay(run.Run)
		if calls := run.collaborationCalls(since, 0); len(calls) != 0 {
			t.Fatalf("Omnigrex called %q, want no call about an Issue while the integration is off (UI-Q42)", calls)
		}
		run.wantEntry(offByAnn, configurabletarget.EntryHumanMessage, ann)
		run.wantEntry(offByAgent, configurabletarget.EntryAgentMessage, agentPerson)
		run.wantTexts(number, offBobTitle, offBobText)
		wantComments(t, run.mirrored(number), before...)

		run.turnedOnQuietly(number)

		run.says(ann, newByAnn)
		second := run.commented(run.bob, number, newByBob)
		run.settled()
		run.says(carl, newByCarl)
		run.talks(carl, "")
		run.settled()
		wantComments(t, run.mirrored(number), append(before,
			saidBy(ann, newByAnn, ""), saidBy(carl, newByCarl, ""), didBy(carl, "talk"), holds(talkedText))...)
		run.wantCommentEntries(wantedComment{first, configurabletarget.PersonGitHubUser, unchanged}, wantedComment{second, configurabletarget.PersonGitHubUser, unchanged})

		run.must(run.core.EditTexts(t.Context(), ann, "W-1", newTitle, newText))
		run.settled()
		run.wantTexts(number, newTitle, newText)
		run.wantCurrentTexts(newTitle, newText)
		run.must(run.GitHub().EditIssueTitle(run.bob, number, lastByBobTitle))
		run.EditIssueBody(run.bob, number, lastByBob)
		run.settled()
		run.wantTexts(number, lastByBobTitle, lastByBob)
		run.wantCurrentTexts(lastByBobTitle, lastByBob)
		if failure := run.mirroringFailure(); failure != "" {
			t.Errorf("W-1 shows the mirroring failure %q, want none", failure)
		}
	})
}

// wantCurrentTexts checks the title and the description that W-1 has now.
func (run *settingRun) wantCurrentTexts(title, description string) {
	run.t.Helper()
	texts := run.item(1).Texts
	if current := texts[len(texts)-1]; current.Title != title || current.Description != description {
		run.t.Errorf("W-1 is %q with the description\n%s\nwant %q with\n%s\n(UI-Q5, Q42)", current.Title, current.Description, title, description)
	}
}

// integration-back-on-syncs-new-activity, the states (UI-Q5, Q42): one side is
// closed while the integration is off. The other one stays open, also when the
// integration is on again. Closing and reopening W-1 after that counts for both.
func TestAStateChangedWithTheIntegrationOffIsNotCaughtUp(t *testing.T) {
	t.Parallel()
	settingScenario(t, "integration-back-on-syncs-new-activity/Ann closes W-1 while it is off", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.create(true)
		run.turned(false)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()
		if closed, state := run.item(1).Closed, run.issue(number).State; !closed || state != "open" {
			t.Fatalf("W-1 is closed: %t, and the Issue is %s, want W-1 alone closed (UI-Q42)", closed, state)
		}
		run.turnedOnQuietly(number)
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.settled()
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()
		if closed, state := run.item(1).Closed, run.issue(number).State; !closed || state != "closed" {
			t.Errorf("W-1 is closed: %t, and the Issue is %s, want both closed by Ann's new closing (UI-Q42)", closed, state)
		}
		wantComments(t, run.mirrored(number), didBy(ann, "reopened"), didBy(ann, "closed"))
	})
	settingScenario(t, "integration-back-on-syncs-new-activity/bob closes the Issue while it is off", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		number := run.create(true)
		run.turned(false)
		run.changesNothing("closing the Issue", func() { run.CloseIssue(run.bob, number) })
		run.turnedOnQuietly(number)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.settled()
		if closed, state := run.item(1).Closed, run.issue(number).State; closed || state != "open" {
			t.Errorf("W-1 is closed: %t, and the Issue is %s, want both opened by Ann's new reopening (UI-Q42)", closed, state)
		}
	})
}

// integration-back-on-syncs-new-activity, the Issues (UI-Q31, Q42, Q51; M8 plan
// section 2.8): a Workflow on W-1, which has a Linked Issue, creates W-2 while
// the integration is off. W-2 gets no Issue, also not when it is on again, until
// Ann asks for one. A binding label that bob added while it was off starts
// nothing then either, and one that he adds from then on does.
func TestAnIssueMissedWithTheIntegrationOffIsNotCaughtUp(t *testing.T) {
	t.Parallel()
	for _, way := range creationWays {
		settingScenario(t, "integration-back-on-syncs-new-activity/a Work Item created while it is off/"+way.name, creatingFiles(t), func(t *testing.T, run *settingRun) {
			number := run.create(true)
			run.turned(false)
			since := len(run.GitHub().Requests())
			way.script(run.Run)
			run.startOn("W-1", way.workflow)
			run.settled()
			settleForADay(run.Run)
			run.wantStages(way.stages...)
			if created := run.created(1)[0]; created.LinkedIssue != 0 {
				t.Fatalf("%s is linked to #%d, want no Issue while the integration is off (UI-Q42)", created.Reference, created.LinkedIssue)
			}
			if calls := run.collaborationCalls(since, 0); len(calls) != 0 {
				t.Errorf("Omnigrex called %q, want no call about an Issue while the integration is off (UI-Q42)", calls)
			}

			run.turnedOnQuietly(number)
			if created, issues := run.created(1)[0], createdOnGitHub(t, run.Run); created.LinkedIssue != 0 || len(issues) != 0 {
				t.Fatalf("%s is linked to #%d and Omnigrex created the Issues %v, want none caught up (UI-Q42)", created.Reference, created.LinkedIssue, issues)
			}
			run.must(run.core.CreateIssue(t.Context(), ann, "W-2"))
			run.settled()
			if created, issues := run.created(1)[0], createdOnGitHub(t, run.Run); len(issues) != 1 || created.LinkedIssue != issues[0] {
				t.Errorf("%s is linked to #%d and Omnigrex created the Issues %v, want the one that Ann asked for (UI-Q15)", created.Reference, created.LinkedIssue, issues)
			}
		})
	}
	settingScenario(t, "integration-back-on-syncs-new-activity/a binding label added while it is off", workflowFile(talkingWorkflow), func(t *testing.T, run *settingRun) {
		run.turned(false)
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.bindsNothing(number)
		run.turned(true)
		settleForADay(run.Run)
		if items := run.storedWorkItems(); len(items) != 0 {
			t.Fatalf("Work Items = %q, want none for the label that was missed (UI-Q42)", describedItems(items))
		}
		run.Script(baseline.Developer, scriptedagent.Finish("talked", "Talked."))
		run.RemoveLabel(run.bob, number, bindingLabelX)
		run.bind(run.GitHub(), number, bindingLabelX)
		run.settled()
		wantComments(t, run.mirrored(number), holds(talkedText))
	})
}
