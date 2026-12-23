package configurabletarget_test

// M8 slice S2, scenarios of what its reviews found: what a conversation holds
// when an event and the work of Omnigrex cross, and behavior that no scenario
// guarded.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// beforeCreate runs before the Work Item numbered nth is stored.
type beforeCreate struct {
	repository.WorkItems
	nth, created int
	run          func(ctx context.Context) error
}

func (items *beforeCreate) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.created++; items.created == items.nth {
		if err := items.run(ctx); err != nil {
			return repository.WorkItem{}, err
		}
	}
	return items.WorkItems.Create(ctx, item)
}

// polishedSlice is s2Slice with an outcome that leaves the Attempt idle and a
// Stage that a command starts.
var polishedSlice = strings.Replace(s2Slice, "      blocked:\n", "      idle:\n        kind: done\n      blocked:\n", 1) + `  polish:
    profile: developer
    instructions: Polish the Work Item.
    inputs: [work_item]
    triggers:
      - github_command: polish
    outcomes:
      implemented:
        kind: done
        ends_attempt: true
`

// started-item-misses-nothing-of-its-binding (UI-Q5, Q16): while
// create_work_item binds a Started Work Item, after it read the Issue and
// before the Work Item exists, bob comments on the Issue and edits its
// description, and Omnigrex handles both webhooks, which concern no Work Item
// yet. Both are in the conversation nevertheless. A command that he writes
// then, and whose webhook comes once the Work Item exists, starts its Stage.
func TestAStartedWorkItemMissesNothingOfItsBinding(t *testing.T) {
	t.Parallel()
	const (
		comment = "Mention the licence."
		edited  = "Write the greeting file in Polish."
		polish  = "/omnigrex polish\nMake it shine."
	)
	run := startSlice(t, nil, func(run *startedRun, ctx context.Context) error {
		run.Comment(run.bob, run.started, comment)
		run.EditIssueBody(run.bob, run.started, edited)
		if err := run.StepOthers(ctx); err != nil {
			return err
		}
		run.Comment(run.bob, run.started, polish)
		return nil
	})

	entries := run.conversation()
	for _, text := range []string{comment, polish} {
		if count := countEntries(entries, text); count != 1 {
			t.Errorf("entries of %q = %d, want one: %+v", text, count, entries)
		}
	}
	descriptions := run.descriptions()
	if last := descriptions[len(descriptions)-1]; last.Text != edited || last.Author.Kind != configurabletarget.PersonGitHubUser {
		t.Errorf("the current description = %+v, want %q by a human", last, edited)
	}
	if stages := admittedStages(run.Run); !slices.Contains(stages, "polish") {
		t.Errorf("admitted Stages = %q, want polish, which the command asked for after the binding", stages)
	}
}

// startedRun is a Run whose Dispatcher started the slice of the Issue started.
type startedRun struct {
	*scenario.Run
	t            *testing.T
	bob          fakegithub.User
	started      int
	repositories repository.Repositories
}

// startSlice has a Dispatcher Turn start the slice of polishedSlice: before
// runs, if any, just before the binding reads the comments of the slice's
// Issue, and during once it read the whole Issue and before the Work Item is
// stored.
func startSlice(t *testing.T, before func(run *startedRun), during func(run *startedRun, ctx context.Context) error) *startedRun {
	t.Helper()
	repositories := repositorymemory.New()
	files := s2Files()
	files[".omnigrex/workflows/slice.yaml"] = polishedSlice
	items := &beforeCreate{WorkItems: repositories.WorkItems, nth: 2}
	repositories.WorkItems = items
	var intake *configurabletarget.Intake
	m7, maintainer, source := m7Run(t, observingMemory(repositories, &intake), files)
	run := &startedRun{Run: m7, t: t, bob: m7.User("bob", fakegithub.Write), started: source + 1, repositories: repositories}
	if before != nil {
		run.GitHub().BeforeCall(http.MethodGet, fmt.Sprintf("%s/%d/comments", issuesPath, run.started), func() { before(run) })
	}
	items.run = func(ctx context.Context) error {
		if during == nil {
			return nil
		}
		return during(run, ctx)
	}
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("idle", "Implemented the slice."))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Polished the slice."))
	startMilestone(t, m7, maintainer, source)
	return run
}

func (run *startedRun) conversation() []configurabletarget.ConversationEntry {
	run.t.Helper()
	entries, err := configurabletarget.Conversation(run.t.Context(), run.repositories, "W-2")
	if err != nil {
		run.t.Fatal(err)
	}
	return entries
}

func (run *startedRun) descriptions() []configurabletarget.Revision {
	run.t.Helper()
	stored, err := configurabletarget.NativeWorkItems(run.t.Context(), run.repositories)
	if err != nil {
		run.t.Fatal(err)
	}
	return stored[1].Descriptions
}

// polishPrompt is the prompt of the Turn that the command polish starts now.
func (run *startedRun) polishPrompt() string {
	run.t.Helper()
	run.Comment(run.bob, run.started, "/omnigrex polish\nMake it shine.")
	run.Step()
	settle(run.Run)
	return onlyPrompt(run.t, profilePrompts(run.Run, baseline.Developer), 1, "Developer")
}

// started-item-renamed-while-bound (UI-Q5): bob only renames the Issue while
// Omnigrex binds it, and the event comes before or after the Work Item exists.
// The description stays Omnigrex's.
func TestAStartedWorkItemRenamedWhileBoundKeepsItsAuthor(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]bool{"event before": true, "event after": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := startSlice(t, nil, func(run *startedRun, ctx context.Context) error {
				if err := run.GitHub().EditIssueTitle(run.bob, run.started, "Say hello"); err != nil || !before {
					return err
				}
				return run.StepOthers(ctx)
			})
			prompt := run.polishPrompt()
			wantInOrder(t, "the prompt", prompt, `"Say hello", opened by omnigrex-developer[bot] (Omnigrex)`)
			wantAbsent(t, "the prompt", prompt, "wrote this description")
		})
	}
}

// Reading the Issue again after the binding adds no revision when nobody
// changed it (UI-Q5).
func TestAnUntouchedStartedWorkItemHasOneRevision(t *testing.T) {
	t.Parallel()
	run := startSlice(t, nil, nil)
	id, err := run.repositories.WorkItems.Numbered(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if item, err := run.repositories.WorkItems.Get(t.Context(), id); err != nil || len(item.Texts) != 1 {
		t.Errorf("revisions = %+v, %v, want the one of the binding", item.Texts, err)
	}
}

// started-item-edited-while-bound (UI-Q5): bob replaces the description while
// Omnigrex binds the Issue. His event comes after and tells that it was him.
func TestAnEditWhileAStartedWorkItemIsBoundGetsItsAuthor(t *testing.T) {
	t.Parallel()
	run := startSlice(t, nil, func(run *startedRun, _ context.Context) error {
		run.EditIssueBody(run.bob, run.started, "Bob's text.")
		return nil
	})
	wantInOrder(t, "the prompt", run.polishPrompt(), `with the description "Bob's text."`, "bob (human), not the Work Item's opener, last wrote this description")
}

// started-item-comment-deleted-while-bound (UI-Q6, Q16): the binding of a
// Started Work Item reads bob's comments, and he deletes one before the Work
// Item exists, whose event concerns no Work Item. Its text is gone, and the
// other comment stays.
func TestACommentDeletedWhileAStartedWorkItemIsBoundIsGone(t *testing.T) {
	t.Parallel()
	const kept, withdrawn = "Mention the licence.", "The password is hunter2."
	run := startSlice(t, func(run *startedRun) {
		run.Comment(run.bob, run.started, kept)
		run.Comment(run.bob, run.started, withdrawn)
	}, func(run *startedRun, ctx context.Context) error {
		comments, err := sliceComments(ctx, run)
		if err != nil {
			return err
		}
		if err := run.GitHub().DeleteComment(run.bob, comments[withdrawn]); err != nil {
			return err
		}
		return run.StepOthers(ctx)
	})
	var read []string
	deleted := 0
	for _, entry := range run.conversation() {
		if entry.CommentID != 0 {
			read = append(read, entry.Text)
		}
		if entry.Deleted {
			deleted++
		}
	}
	if !slices.Equal(read, []string{kept, ""}) || deleted != 1 {
		t.Errorf("the comments of the conversation = %q with %d deleted, want %q and a deleted one", read, deleted, kept)
	}
	wantAbsent(t, "the next prompt", run.polishPrompt(), withdrawn)
}

// sliceComments are the IDs of the comments on the slice's Issue
// by their text.
func sliceComments(ctx context.Context, run *startedRun) (map[string]int64, error) {
	client, token := developerClient(run.t, run.Run)
	comments, err := client.ListIssueComments(ctx, token, scenario.Owner, scenario.Repository, run.started)
	ids := map[string]int64{}
	for _, comment := range comments {
		ids[comment.Body] = comment.ID
	}
	return ids, err
}

// started-item-text-restored-while-bound (UI-Q5): bob replaces the
// description while Omnigrex binds the Issue, and alice restores it. The
// event of bob's edit comes again long after: the restored text stays.
func TestATextRestoredWhileAStartedWorkItemIsBoundStaysCurrent(t *testing.T) {
	t.Parallel()
	original := ""
	run := startSlice(t, nil, func(run *startedRun, ctx context.Context) error {
		client, token := developerClient(run.t, run.Run)
		issue, err := client.GetIssue(ctx, token, scenario.Owner, scenario.Repository, run.started)
		if err != nil {
			return err
		}
		original = issue.Body
		run.AdvanceClock(time.Second)
		run.EditIssueBody(run.bob, run.started, "Bob's text.")
		run.AdvanceClock(time.Second)
		run.EditIssueBody(run.bob, run.started, original)
		return run.StepOthers(ctx)
	})
	deliveries := run.GitHub().Deliveries()
	late := slices.IndexFunc(deliveries, func(delivery fakegithub.Delivery) bool {
		return delivery.Event == "issues" && delivery.Action == "edited" && strings.Contains(string(delivery.Payload), "Bob's text.")
	})
	if late < 0 {
		t.Fatal("the fake emitted no event of bob's edit")
	}
	again := deliveries[late]
	again.ID = "d0000000-0000-4000-8000-00000000ffff"
	if status := run.Deliver(again); status != http.StatusAccepted {
		t.Fatalf("the delivery of bob's edit was answered with %d", status)
	}
	run.Step()
	descriptions := run.descriptions()
	if last := descriptions[len(descriptions)-1]; last.Text == "Bob's text." || !strings.Contains(original, last.Text) {
		t.Errorf("the current description = %+v, want the restored one", last)
	}
}

// started-item-backfilled-command (UI-Q16): bob writes a command on the Issue
// of a Started Work Item before Omnigrex bound it, and its event comes after.
// The command starts nothing.
func TestACommandFromBeforeTheBindingOfAStartedWorkItemDoesNothing(t *testing.T) {
	t.Parallel()
	const polish = "/omnigrex polish\nMake it shine."
	run := startSlice(t, func(run *startedRun) { run.Comment(run.bob, run.started, polish) }, nil)
	if count := countEntries(run.conversation(), polish); count != 1 {
		t.Errorf("entries of the command = %d, want one", count)
	}
	if stages := admittedStages(run.Run); slices.Contains(stages, "polish") {
		t.Errorf("admitted Stages = %q, want no polish", stages)
	}
}

func countEntries(entries []configurabletarget.ConversationEntry, text string) int {
	count := 0
	for _, entry := range entries {
		if entry.Text == text {
			count++
		}
	}
	return count
}

// The configured texts of publishingWorkflow's comments.
const (
	plannedText = "The plan is ready."
	handoffText = "A human decides now."
)

// publishingWorkflow comments with the agent's output and with the cause of
// its Human Handoff.
const publishingWorkflow = `version: 1
on_handoff:
  - github_comment: {text: ` + handoffText + `, include_handoff_cause: true, include_agent_output: true}
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_label: work:again
    outcomes:
      planned:
        kind: plan_published
        actions:
          - github_comment: {text: ` + plannedText + `, include_agent_output: true}
      blocked:
        kind: blocked
`

func publishingFiles() map[string]string {
	files := workflowFile(publishingWorkflow)
	files[".omnigrex/team/planner.md"] = plannerProfile
	return files
}

// a-workflow-comment-says-its-own-text (UI-Q7; M8 plan section 2.3): a
// github_comment that shows the agent's plan, and one that shows the cause of
// a Human Handoff, are Omnigrex's messages with their configured text alone,
// each once, although GitHub lost the response to the first and it was tried
// again. The plan and the detail stay in the records that their own entries
// reference, and no entry is of a comment that Omnigrex posted.
func TestAWorkflowCommentIsRecordedWithoutTheTextItIncludes(t *testing.T) {
	t.Parallel()
	const (
		plan   = "# Plan one\n\nWrite the greeting.\n"
		reason = "The licence needs a decision."
	)
	conversationScenario(t, "a-workflow-comment-says-its-own-text", publishingFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		lost := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Body: plannedText, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.Script(planner, scriptedagent.Finish("blocked", reason))
		run.again(number, againLabel)
		settle(run.Run)

		if comments, notices := omnigrexCommentsOn(t, run.Run, number), len(mirroredEntries(t, omnigrexCommentsOn(t, run.Run, number))); lost() != 1 || len(comments) != 3 || notices != 1 {
			t.Fatalf("lost responses = %d and comments = %q, want one, and the two of the Workflow and the mirrored Human Handoff notice", lost(), comments)
		}
		entries := run.conversation()
		for _, text := range []string{plannedText, handoffText} {
			if count := countEntries(entries, text); count != 1 {
				t.Errorf("entries of %q = %d, want one", text, count)
			}
		}
		for _, entry := range entries {
			if strings.Contains(entry.Text, "Write the greeting.") || strings.Contains(entry.Text, reason) || entry.CommentID != 0 {
				t.Errorf("the entry %+v copies what another record holds, or is of a comment that Omnigrex posted", entry)
			}
			if (entry.Text == plannedText || entry.Text == handoffText) && (entry.Kind != "Omnigrex message" || entry.Author.Name != "Omnigrex") {
				t.Errorf("the entry of the Workflow's comment = %+v, want a message of Omnigrex's", entry)
			}
		}
	})
}

// comments-follow-the-change-proposal (UI-Q7; M8 plan section 2.3): alice
// replaces the whole description of the Change Proposal, and with it the
// marker of Omnigrex. Comments on it still reach the conversation, and a
// comment on another Pull Request, whose description copies that marker, does
// not.
func TestCommentsOnAChangeProposalWithoutItsMarkerAreKept(t *testing.T) {
	t.Parallel()
	const (
		onProposal = "Rename the file to welcome.txt."
		elsewhere  = "This one is not Omnigrex's."
	)
	conversationScenario(t, "comments-follow-the-change-proposal", workflowFile(kindsWorkflow), func(t *testing.T, run *conversationRun) {
		run.develop(run.GitHub(), run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors."), "Add the greeting")
		settle(run.Run)
		proposal := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0]
		run.must(run.GitHub().EditPullRequestBody(run.alice, proposal.Number, "Alice explains it herself."))
		run.PushBranch(run.bob, "bobs-greeting", map[string]string{"bob.txt": "Hello.\n"})
		other, err := run.GitHub().OpenPullRequest(run.bob, "bobs-greeting", "main", "Another greeting", proposal.Body)
		run.must(err)
		run.Step()

		run.Comment(run.bob, proposal.Number, onProposal)
		run.Comment(run.bob, other, elsewhere)
		run.Step()

		entries := run.conversation()
		if countEntries(entries, onProposal) != 1 || countEntries(entries, elsewhere) != 0 {
			t.Errorf("entries = %+v, want bob's comment on the Change Proposal once, and none of the other Pull Request", entries)
		}
	})
}

// describingWorkflow publishes the plan in the description.
const describingWorkflow = `version: 1
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - github_issue_description_update: {include_agent_output: true}
`

// a-human-edit-is-never-omnigrex's (UI-Q5): Omnigrex writes a plan into the
// description and GitHub loses the response and the webhook is late. Before
// Omnigrex tries again, bob corrects the plan, or nobody does. Omnigrex
// records as its own only what it wrote: bob's text is a revision by bob.
func TestAHumanEditOfAPublishedPlanIsTheHumans(t *testing.T) {
	t.Parallel()
	const (
		original = "Greet new contributors."
		plan     = "# Plan\n\nWrite the greeting."
	)
	files := workflowFile(describingWorkflow)
	files[".omnigrex/team/planner.md"] = plannerProfile
	for name, corrected := range map[string]bool{"corrected by bob": true, "left as it is": false} {
		conversationScenario(t, name, files, func(t *testing.T, run *conversationRun) {
			number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", original)
			lost := run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodPatch, Path: issuePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
			})
			run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned it.", plan))
			run.bind(run.GitHub(), number, bindingLabelX)
			if lost() != 1 {
				t.Fatalf("lost responses = %d, want one before the retry", lost())
			}
			want := []string{"alice: " + original, "Omnigrex: " + plan}
			if corrected {
				inPolish := strings.NewReplacer("Write the greeting.", "Write it in Polish.")
				body := issueBody(t, run.Run)
				// Bob's edit comes just before the retry reads the Issue, and
				// its webhook after.
				run.GitHub().BeforeCall(http.MethodGet, issuePath, func() { run.EditIssueBody(run.bob, number, inPolish.Replace(body)) })
				want = append(want, "bob: "+inPolish.Replace(plan))
			}
			settle(run.Run)

			descriptions := run.storedWorkItems()[0].Descriptions
			for index := range descriptions {
				if descriptions[index].Author.Kind == configurabletarget.PersonOmnigrex {
					descriptions[index].Author.Name = "Omnigrex"
				}
			}
			wantRevisions(t, "description", descriptions, want...)
		})
	}
}

// the-description-keeps-its-author (UI-Q5, Q8): bob renames alice's Work
// Item. get_work_item still says that alice wrote the description.
func TestARenamedWorkItemKeepsTheAuthorOfItsDescription(t *testing.T) {
	t.Parallel()
	conversationScenario(t, "the-description-keeps-its-author", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		clock, written := run.Now(), run.Now()
		if run.ShiftsStoredTimes() {
			// Its stored times are real ones, which AdvanceClock moves back.
			written = time.Now()
		}
		run.AdvanceClock(time.Hour)
		run.must(run.GitHub().EditIssueTitle(run.bob, number, "Add a Polish greeting"))
		run.Step()
		run.look(scriptedagent.Read(getWorkItem, nil))
		run.again(number, againLabel)

		wantToolShows(t, getWorkItem, run.succeeded(baseline.Developer, getWorkItem, 0), []string{"Add a Polish greeting"}, []string{"bob"})
		wantToolShows(t, getWorkItem, run.succeeded(baseline.Developer, getWorkItem, 0), []string{baseline.Maintainer}, nil)
		var shown struct {
			WrittenAt time.Time `json:"written_at"`
		}
		run.must(json.Unmarshal([]byte(run.succeeded(baseline.Developer, getWorkItem, 0)), &shown))
		if run.ShiftsStoredTimes() {
			shown.WrittenAt = shown.WrittenAt.Add(run.Now().Sub(clock))
		}
		if shown.WrittenAt.IsZero() || shown.WrittenAt.After(written.Add(time.Minute)) {
			t.Errorf("written_at = %s, want the description's time, %s or before, and not that of the rename an hour later", shown.WrittenAt, written)
		}
		if prompt := profilePrompts(run.Run, baseline.Developer)[1]; changeNotice.MatchString(prompt) {
			t.Errorf("the prompt says that the description changed after an edit of the title alone:\n%s", prompt)
		}
	})
}

// a-command-from-before-the-binding-does-nothing (UI-Q16): alice's polish
// command comes after bob's binding label and before Omnigrex handles the
// label, so intake finds the comment, and its own webhook reports it again.
// Only the first Stage starts.
func TestACommandThatIntakeFindsDoesNothing(t *testing.T) {
	t.Parallel()
	conversationScenario(t, "a-command-from-before-the-binding-does-nothing", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.look()
		run.look()
		run.must(run.GitHub().AddLabel(run.bob, number, bindingLabelX))
		run.Comment(run.alice, number, "/omnigrex polish\nMake it shine.")
		run.Step()
		settle(run.Run)

		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"look"}) {
			t.Errorf("admitted Stages = %q, want look alone", stages)
		}
	})
}

// an-input-shows-its-current-text (UI-Q6, Q8): alice edits her accepted
// answer and steering message, and deletes her amendment. The next Turn reads
// the current text of the first two, marked as edited, and nothing of the
// third, in its prompt and through list_conversation. What it reads that
// humans wrote since the Human Handoff leaves out what bob deleted again.
func TestAnEditedInputShowsItsCurrentText(t *testing.T) {
	t.Parallel()
	conversationScenario(t, "an-input-shows-its-current-text", workflowFile(kindsWorkflow), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer,
			scriptedagent.Ask("language", baseline.Question),
			commentLive(run.Run, run.alice, number, "/omnigrex answer R1\nUse English."),
			commentLive(run.Run, run.alice, number, "/omnigrex amend A1\nUse Polish."),
			commentLive(run.Run, run.alice, number, "/omnigrex steer\nKeep it short."),
			scriptedagent.Finish("waiting", "Reading the answers."))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("Read it all."),
			scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		commands := map[string]int64{}
		for _, comment := range run.commentsOn(number) {
			for _, command := range []string{"answer", "amend", "steer"} {
				if strings.HasPrefix(comment.Body, "/omnigrex "+command) {
					commands[command] = comment.ID
				}
			}
		}
		run.must(run.GitHub().EditComment(run.alice, commands["answer"], "/omnigrex answer R1\nUse German."))
		run.must(run.GitHub().EditComment(run.alice, commands["steer"], "/omnigrex steer\nKeep it long."))
		run.must(run.GitHub().DeleteComment(run.alice, commands["amend"]))
		run.AdvanceClock(time.Minute)
		withdrawn := run.commented(run.bob, number, "Add a joke.")
		run.commented(run.bob, number, "One line is enough.")
		run.Step()
		run.must(run.GitHub().DeleteComment(run.bob, withdrawn.ID))
		run.Step()
		run.Script(baseline.Developer, scriptedagent.Read(listConversation, nil), scriptedagent.Finish(baseline.OutcomeBlocked, "Again."))
		run.again(number, legacyStartLabel)

		current, former := []string{"Use German.", "Keep it long."}, []string{"Use English.", "Use Polish.", "Keep it short."}
		prompt := profilePrompts(run.Run, baseline.Developer)[2]
		conversation := prompt[strings.Index(prompt, "Its conversation"):]
		if end := strings.Index(conversation, "\n\n"); end >= 0 {
			conversation = conversation[:end]
		}
		wantInOrder(t, "the conversation in the prompt", conversation, "as edited since: "+reported("/omnigrex answer R1\n"+current[0]),
			"as edited since: "+reported("/omnigrex steer\n"+current[1]))
		wantAbsent(t, "the conversation in the prompt", conversation, former...)
		wantInOrder(t, "what humans wrote since the Human Handoff", prompt,
			"humans wrote in the Work Item's conversation, oldest first:\n  - bob (human) wrote: "+reported("One line is enough.")+"\n\n")
		wantAbsent(t, "the prompt", prompt, withdrawn.Body, `""`)
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 0), current, former)
	})
}

// list-conversation-is-redacted (UI-Q8; decision 0080): the agent's summary,
// its Stage output, and the detail of its Human Handoff name the credential
// of the model provider. list_conversation shows each without it.
func TestTheConversationIsRedacted(t *testing.T) {
	t.Parallel()
	const leaky = `version: 1
stages:
  report:
    profile: developer
    instructions: Report.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_label: work:again
    outcomes:
      reported:
        kind: done
      blocked:
        kind: blocked
`
	conversationScenario(t, "list-conversation-is-redacted", workflowFile(leaky), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", "Summary with "+scenario.ProviderAPIKey+" read.", secretOutput))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.Script(baseline.Developer, scriptedagent.Finish("blocked", "Detail with "+scenario.ProviderAPIKey+" refused."))
		run.again(number, againLabel)
		settle(run.Run)
		run.Script(baseline.Developer, scriptedagent.Read(listConversation, nil), scriptedagent.Finish("reported", "Done."))
		run.again(number, legacyStartLabel)

		shown := run.succeeded(baseline.Developer, listConversation, 0)
		wantToolShows(t, listConversation, shown, []string{"Summary with", "Rotate it.", "Attempt 1, BLOCKED: Stage report declared blocked: Detail with "}, []string{scenario.ProviderAPIKey})
	})
}

// a-refusal-is-an-entry (UI-Q7): Omnigrex refuses to bind a Work Item to a
// second Workflow, and later to start a new Attempt, because the Workflow
// Definition is invalid by then. Each refusal is one entry of the
// conversation with the text of its comment.
func TestRefusedStartsAreEntries(t *testing.T) {
	t.Parallel()
	conversationScenario(t, "a-refusal-is-an-entry", workflowFile(kindsWorkflow), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.CommitDefaultBranch(run.alice, map[string]string{".omnigrex/workflows/x.yaml": "version: 2\n"})
		run.AddLabel(run.bob, number, legacyStartLabel)
		run.Step()
		run.AddLabel(run.bob, number, strings.TrimSuffix(bindingLabelX, "x")+"y")
		run.Step()
		settle(run.Run)

		for _, start := range []string{refusedAttempt, "did not bind"} {
			var posted, recorded int
			for _, comment := range run.commentsOn(number) {
				if strings.Contains(comment.Body, start) {
					posted++
				}
			}
			for _, entry := range run.conversation() {
				if strings.Contains(entry.Text, start) {
					recorded++
					if entry.Kind != "refusal" || strings.Contains(entry.Text, "omnigrex:v1") {
						t.Errorf("the entry of the refusal = %+v, want its text as a refusal", entry)
					}
				}
			}
			if posted != 1 || recorded != 1 {
				t.Errorf("the refusal that %q is posted %d times and recorded %d times, want once each", start, posted, recorded)
			}
		}

		run.CommitDefaultBranch(run.alice, workflowFile(kindsWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Again."))
		run.again(number, legacyStartLabel)
		wantInOrder(t, "the prompt", profilePrompts(run.Run, baseline.Developer)[1], `Omnigrex refused: "Omnigrex did not start`, `Omnigrex refused: "Omnigrex did not bind`)
	})
}

// the-newest-comment-is-cut (decision 0094): the one comment is over the
// bound of the conversation, and the entry of the binding comes after it. The
// first prompt holds the start of the comment and says that it was cut.
func TestTheNewestCommentOverTheBoundIsCut(t *testing.T) {
	t.Parallel()
	const filler = "щ"
	conversationScenario(t, "the-newest-comment-is-cut", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.Comment(run.alice, number, "An older one.")
		run.Comment(run.alice, number, sizedWith("LONG-START ", " LONG-END", filler, 17000))
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer")
		wantInOrder(t, "the conversation", prompt, "LONG-START", "Started the Workflow x.")
		wantAbsent(t, "the conversation", prompt, "LONG-END", "An older one.")
		// The entry of the binding takes its text's 23 characters of the bound,
		// and LONG-START and its space 11 of the comment's.
		if got := strings.Count(prompt, filler); got != 16000-23-11 {
			t.Errorf("the prompt holds %d characters of the comment's middle, want %d", got, 16000-23-11)
		}
		wantInOrder(t, "the note of the cut", prompt, "was truncated to its first 15977 characters; read it whole with list_conversation.")
	})
}

// a-comment-on-the-proposal-says-so (UI-Q7, Q8): bob comments on the Change
// Proposal. The next prompt says where he wrote it.
func TestThePromptSaysWhichCommentsAreOnTheChangeProposal(t *testing.T) {
	t.Parallel()
	const comment = "Rename the file to welcome.txt."
	conversationScenario(t, "a-comment-on-the-proposal-says-so", workflowFile(kindsWorkflow), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
			scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.Comment(run.bob, 2, comment)
		run.Step()
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Again."))
		run.again(number, legacyStartLabel)

		wantInOrder(t, "bob's comment", profilePrompts(run.Run, baseline.Developer)[1], "bob (human) wrote on Change Proposal #2: "+reported(comment))
	})
}

// a-retried-turn-is-told-again (UI-Q5): bob edits the description between two
// Turns, and the second Turn crashes. The Turn that Omnigrex runs in its place
// is told of the edit like the crashed one, and the Turn after it is not.
func TestARetriedTurnLearnsThatTheDescriptionChanged(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, number, _ := deployedRun(t, target, conversationFiles(), 1)
		look := func(label string, crashes bool) {
			if crashes {
				run.Script(baseline.Developer, scriptedagent.Crash())
			}
			run.Script(baseline.Developer, scriptedagent.Finish(outcomeRun, "Looked at the Work Item."))
			run.AddLabel(maintainer, number, label)
			run.Step()
			settle(run)
		}
		look(bindingLabelX, false)
		run.EditIssueBody(maintainer, number, "Greet them in Polish.")
		run.Step()
		look(againLabel, true)
		look(againLabel, false)

		var told []bool
		for _, prompt := range profilePrompts(run, baseline.Developer) {
			told = append(told, strings.Contains(prompt, "The description of the Work Item was changed since the Turn before this one"))
		}
		if !slices.Equal(told, []bool{false, true, true, false}) {
			t.Errorf("Turns told of the edit = %t, want the crashed one and its retry", told)
		}
	})
}

// Every comment that Omnigrex posts on the Issue is in the conversation of
// its Work Item once, as Omnigrex's message, by what posted it and not by its
// webhook (UI-Q7; M8 plan section 2.3): the comments of actions, the link to a
// Started Work Item, the report of the ones that stay open, the link to a Side
// Pull Request, the link to an Issue that an action created, and the refusals
// of a binding and of an Attempt. So it is when the store fails the first
// record of each, or stores it and loses the response: the step is tried
// again, finds its comment, and records it under the same key.
func TestEveryCommentOfOmnigrexIsAnEntry(t *testing.T) {
	t.Parallel()
	observed := func(repositories repository.Repositories) readableTarget {
		return func(_ *testing.T, intake *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
			return configurabletarget.MemoryObserved(repositories, intake), nil
		}
	}
	// A failed step is tried again later, and the Step it fails in goes on.
	through := func(t *testing.T, run *scenario.Run) {
		t.Helper()
		for range 12 {
			if err := run.StepOthers(t.Context()); err != nil && !strings.Contains(err.Error(), errRecord.Error()) {
				t.Fatal(err)
			}
			run.AdvanceClock(5 * time.Minute)
		}
	}
	for name, test := range map[string]struct {
		play func(t *testing.T, repositories repository.Repositories) *scenario.Run
		want int
		// own is what the entry holds of a comment that includes, after its
		// own text, what another entry holds; nil for the whole comment.
		own func(comment string) string
	}{
		"comments of actions": {func(t *testing.T, repositories repository.Repositories) *scenario.Run {
			run, maintainer, issue, _ := readableRun(t, observed(repositories), publishingFiles())
			run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", "# Plan"))
			run.AddLabel(maintainer, issue, bindingLabelX)
			through(t, run)
			run.Script(planner, scriptedagent.Finish("blocked", "The licence needs a decision."))
			run.AddLabel(maintainer, issue, againLabel)
			through(t, run)
			return run
		}, 2, func(comment string) string {
			own, _, _ := strings.Cut(comment, "\n\n")
			return own
		}},
		"refusals": {func(t *testing.T, repositories repository.Repositories) *scenario.Run {
			run, maintainer, issue, _ := readableRun(t, observed(repositories), workflowFile(kindsWorkflow))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			through(t, run)
			run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": "version: 2\n"})
			run.AddLabel(maintainer, issue, legacyStartLabel)
			through(t, run)
			run.AddLabel(maintainer, issue, strings.TrimSuffix(bindingLabelX, "x")+"y")
			through(t, run)
			return run
		}, 2, nil},
		"a refusal with several lines": {func(t *testing.T, repositories repository.Repositories) *scenario.Run {
			run, maintainer, issue, _ := readableRun(t, observed(repositories), workflowFile(kindsWorkflow))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			through(t, run)
			run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": "version: 1\n\"first line\\nsecond line\\n\\nlast line\": 1\n"})
			run.AddLabel(maintainer, issue, legacyStartLabel)
			through(t, run)
			if comments := slices.DeleteFunc(omnigrexCommentsOn(t, run, issue), mirroredComment.MatchString); len(comments) != 1 || !strings.Contains(comments[0], "first line\nsecond line\n\nlast line") {
				t.Fatalf("Omnigrex's comments = %q, want one refusal with several lines", comments)
			}
			return run
		}, 1, nil},
		"links and reports of Started Work Items": {func(t *testing.T, repositories repository.Repositories) *scenario.Run {
			var intake *configurabletarget.Intake
			run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), s2Files())
			s2Closing(t, run, maintainer, source, "S1")
			run.CloseIssue(maintainer, source)
			through(t, run)
			return run
		}, 2, nil},
		"a link to a Side Pull Request": {func(t *testing.T, repositories repository.Repositories) *scenario.Run {
			run, maintainer, _ := s7Run(t, observed(repositories), s7Milestone(""), milestonePlanOne)
			run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
			run.Comment(maintainer, workItem, "/omnigrex publish")
			through(t, run)
			return run
		}, 1, nil},
		"a link to a created Issue": {func(t *testing.T, repositories repository.Repositories) *scenario.Run {
			run, maintainer, issue, _ := m6Run(t, observed(repositories), newIssueWorkflow())
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
			bind(run, maintainer, issue)
			return run
		}, 1, nil},
	} {
		for record, fail := range map[string]*failingRecord{
			"recorded at once": nil, "the record fails": {}, "the response of the record is lost": {stores: true},
		} {
			t.Run(name+"/"+record, func(t *testing.T) {
				t.Parallel()
				repositories := repositorymemory.New()
				conversation := repositories.Conversation
				if fail != nil {
					repositories.Conversation = &failingRecord{Conversation: conversation, stores: fail.stores, failed: map[string]bool{}}
				}
				comments := omnigrexCommentsOn(t, test.play(t, repositories), workItem)
				entries, err := configurabletarget.Conversation(t.Context(), repositories, "W-1")
				if err != nil {
					t.Fatal(err)
				}
				// What Omnigrex mirrors is an entry before it is a comment, which
				// names the entry: here the one notice of a Human Handoff.
				for _, position := range mirroredEntries(t, comments) {
					if position > len(entries) || entries[position-1].Kind != "Human Handoff notice" {
						t.Errorf("a mirrored comment names the entry %d of %+v, want the Human Handoff notice", position, entries)
					}
				}
				if notices := len(mirroredEntries(t, comments)); notices != countKind(entries, "Human Handoff notice") {
					t.Errorf("mirrored comments = %d, want one for each Human Handoff notice of %+v", notices, entries)
				}
				comments = slices.DeleteFunc(comments, mirroredComment.MatchString)
				if len(comments) != test.want {
					t.Errorf("Omnigrex's comments = %q, want %d", comments, test.want)
				}
				for _, comment := range comments {
					text := published(comment)
					if test.own != nil {
						text = test.own(text)
					}
					if count := countEntries(entries, text); count != 1 {
						t.Errorf("entries of %q = %d, want one in %+v", text, count, entries)
					}
				}
				if failing, ok := repositories.Conversation.(*failingRecord); ok && len(failing.failed) < test.want {
					t.Errorf("records that failed = %v, want one for each of the %d comments", failing.failed, test.want)
				}
				if slices.ContainsFunc(entries, func(entry configurabletarget.ConversationEntry) bool {
					return entry.CommentID != 0 && entry.Author.Kind == configurabletarget.PersonOmnigrex
				}) {
					t.Errorf("entries = %+v, want none that ingested a comment of Omnigrex's", entries)
				}
			})
		}
	}
}

// mirroredComment matches the marker of a mirrored entry, which holds the
// entry's position.
var mirroredComment = regexp.MustCompile(`operation=entry-(\d+) -->`)

// mirroredEntries are the positions of the entries that comments mirror, each
// of which may be mirrored once.
func mirroredEntries(t *testing.T, comments []string) []int {
	t.Helper()
	var positions []int
	for _, comment := range comments {
		if match := mirroredComment.FindStringSubmatch(comment); match != nil {
			position, err := strconv.Atoi(match[1])
			if err != nil || slices.Contains(positions, position) {
				t.Errorf("the entry %s is mirrored more than once in %q", match[1], comments)
			}
			positions = append(positions, position)
		}
	}
	return positions
}

func countKind(entries []configurabletarget.ConversationEntry, kind configurabletarget.EntryKind) int {
	count := 0
	for _, entry := range entries {
		if entry.Kind == kind {
			count++
		}
	}
	return count
}

// errRecord is the failure of a failingRecord.
var errRecord = errors.New("the store lost the connection")

// failingRecord fails the first record of each entry of Omnigrex's, before or
// after it is stored.
type failingRecord struct {
	repository.Conversation
	stores bool
	mutex  sync.Mutex
	failed map[string]bool
}

func (conversation *failingRecord) Record(ctx context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	conversation.mutex.Lock()
	fails := entry.Author == repository.OmnigrexPerson && !conversation.failed[entry.Operation]
	if fails {
		conversation.failed[entry.Operation] = true
	}
	conversation.mutex.Unlock()
	if fails && !conversation.stores {
		return repository.Entry{}, errRecord
	}
	stored, err := conversation.Conversation.Record(ctx, workItem, entry)
	if fails && err == nil {
		return repository.Entry{}, errRecord
	}
	return stored, err
}

// comments-of-an-earlier-proposal-change (UI-Q6): bob comments on the Work
// Item's Change Proposal, which is closed, and the next Attempt opens another
// one. A human removed the marker of the first one's body. Bob's edit and his
// deletion there still reach the conversation, while a new comment there, and
// an edit of a comment that was never in it, do not.
func TestCommentsOnAnEarlierChangeProposalStillChange(t *testing.T) {
	t.Parallel()
	conversationScenario(t, "comments-of-an-earlier-proposal-change", workflowFile(kindsWorkflow), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.develop(run.GitHub(), number, "Add the greeting")
		first := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
		changed := run.commented(run.bob, first, "Use the GPL licence.")
		withdrawn := run.commented(run.bob, first, "The password is hunter2.")
		run.Step()
		run.must(run.GitHub().EditPullRequestBody(run.bob, first, "Closed in favour of another one."))
		run.must(run.GitHub().ClosePullRequest(run.bob, first))
		run.Step()
		run.AdvanceClock(time.Minute)
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Second try", "Again."), scriptedagent.Finish(baseline.OutcomePublished, "Again."))
		run.AddLabel(run.alice, number, legacyStartLabel)
		run.Step()
		settle(run.Run)
		pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
		id, err := run.repositories().WorkItems.Numbered(t.Context(), 1)
		run.must(err)
		item, err := run.repositories().WorkItems.Get(t.Context(), id)
		run.must(err)
		var associated struct{ Number int }
		run.must(json.Unmarshal(item.ChangeProposal, &associated))
		if len(pulls) != 2 || associated.Number == 0 || associated.Number == first {
			t.Fatalf("the Change Proposal is #%d and the pull requests are %+v, want two, and the one that is not #%d", associated.Number, pulls, first)
		}

		late := run.commented(run.bob, first, "Too late.")
		run.Step()
		run.must(run.GitHub().EditComment(run.bob, late.ID, "Much too late."))
		run.must(run.GitHub().EditComment(run.bob, changed.ID, "Use the MIT licence."))
		run.must(run.GitHub().DeleteComment(run.bob, withdrawn.ID))
		run.Step()

		changed.Body = "Use the MIT licence."
		human := configurabletarget.PersonGitHubUser
		run.wantCommentEntries(wantedComment{changed, human, edited}, wantedComment{withdrawn, human, deleted})
	})
}

// a-rename-before-the-retry (UI-Q5): Omnigrex writes a plan into the
// description, GitHub loses the response, and bob renames the Issue before
// Omnigrex tries again. The next prompt says that Omnigrex wrote the plan.
func TestARenameBeforeTheRetryKeepsThePlanOmnigrexs(t *testing.T) {
	t.Parallel()
	files := workflowFile(describingWorkflow + `  look:
    profile: developer
    instructions: Look.
    inputs: [work_item]
    triggers:
      - github_label: work:again
    outcomes:
      done:
        kind: done
`)
	files[".omnigrex/team/planner.md"] = plannerProfile
	conversationScenario(t, "a-rename-before-the-retry", files, func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: issuePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned it.", "# Plan\n\nWrite the greeting."))
		run.must(run.GitHub().AddLabel(run.bob, number, bindingLabelX))
		run.Step()
		run.GitHub().BeforeCall(http.MethodGet, issuePath, func() { run.must(run.GitHub().EditIssueTitle(run.bob, number, "Say hello")) })
		settle(run.Run)
		run.Script(baseline.Developer, scriptedagent.Finish("done", "Looked."))
		run.AddLabel(run.bob, number, againLabel)
		run.Step()
		settle(run.Run)

		if lost() != 1 {
			t.Fatalf("lost responses = %d, want one", lost())
		}
		wantInOrder(t, "the prompt", onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer"),
			`"Say hello"`, "Omnigrex, not necessarily the Work Item's opener, last wrote this description")
	})
}

// next-turn-reads-the-published-plan (UI-Q5): Omnigrex publishes a plan into
// the description, with its first response lost or not, and GitHub's event of
// it is late. The next Turn reads the plan, as written by Omnigrex.
func TestTheNextTurnReadsAPlanBeforeItsEvent(t *testing.T) {
	t.Parallel()
	for name, lost := range map[string]bool{"at once": false, "after a lost response": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, maintainer, issue, _ := m6Run(t, readableTargets["memory"], chainedPlanning)
			run.GitHub().BeforeCall(http.MethodPatch, issuePath, func() {
				run.GitHub().SetWebhookReceiver(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }))
			})
			if lost {
				run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: issuePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
			}
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
			scriptDevelopment(run)
			bind(run, maintainer, issue)
			wantInOrder(t, "the prompt", onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer"),
				reported(published(issueBody(t, run))), "Omnigrex, not necessarily the Work Item's opener, last wrote this description")
		})
	}
}

// A github_comment on the Change Proposal is an entry that says so, in the
// next prompt too (UI-Q7).
func TestAWorkflowCommentOnTheProposalSaysSo(t *testing.T) {
	t.Parallel()
	const commenting = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - github_comment: {text: The greeting is ready.}
            on: change_proposal
  look:
    profile: developer
    instructions: Look.
    inputs: [work_item]
    triggers:
      - github_label: work:again
    outcomes:
      done:
        kind: done
`
	conversationScenario(t, "a-workflow-comment-on-the-proposal-says-so", workflowFile(commenting), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.develop(run.GitHub(), number, "Add the greeting")
		settle(run.Run)
		run.Script(baseline.Developer, scriptedagent.Finish("done", "Looked."))
		run.again(number, againLabel)
		wantInOrder(t, "the prompt", profilePrompts(run.Run, baseline.Developer)[1], `Omnigrex wrote on Change Proposal #2: "The greeting is ready."`)
	})
}
