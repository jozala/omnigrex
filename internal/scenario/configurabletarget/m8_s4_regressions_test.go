package configurabletarget_test

// M8 slice S4, scenarios of the Human Actions that the acceptance scenarios
// leave open: a used-up budget, an action that takes no text, a required text
// that a command lacks, an action on the Change Proposal, and a response, a
// record, or a process that is lost between two steps.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// refusedFor checks that the query calls the action name inadmissible, that
// acting is refused with the same reason, which contains every one of parts,
// and that it starts and records nothing.
func (run *actionRun) refusedFor(name, text string, parts ...string) {
	run.t.Helper()
	seen, entries := run.seen(name), len(run.conversation())
	run.starts("the inadmissible action "+name, func() {
		result := run.act(clicked(name, ala, seen.Key, text))
		if seen.Admissible || result != (configurabletarget.ActionResult{Reason: seen.Reason}) {
			run.t.Errorf("the query returns %+v and the action %+v, want both to refuse %s for one reason", seen, result, name)
		}
	})
	for _, part := range parts {
		if !strings.Contains(seen.Reason, part) {
			run.t.Errorf("the reason %q does not contain %q", seen.Reason, part)
		}
	}
	if after := run.conversation(); len(after) != entries {
		run.t.Errorf("the refused action %s left entries: %+v", name, after[entries:])
	}
}

// exhausted-action-is-admissible (UI-Q12): the Stage of polish used up its
// budget. The query still calls the action admissible, and running it goes
// where the Definition sends an exhausted budget: to the Stage of
// on_limit_exhausted, or, without one, to Human Handoff.
func TestAnActionOverItsBudgetIsAdmissible(t *testing.T) {
	t.Parallel()
	once := v4Replace(t, actionsWorkflow, "    instructions: Polish the greeting.\n    inputs: [work_item]\n    max_activations_per_attempt: 9\n",
		"    instructions: Polish the greeting.\n    inputs: [work_item]\n    max_activations_per_attempt: 1\n")
	routed := v4Replace(t, v4Replace(t, once, "    instructions: Polish the greeting.\n", "    instructions: Polish the greeting.\n    on_limit_exhausted: [{omnigrex_event: polish.exhausted}]\n"),
		"    instructions: Translate the greeting.\n    inputs: [work_item]\n    max_activations_per_attempt: 9\n    triggers:\n",
		"    instructions: Translate the greeting.\n    inputs: [work_item]\n    max_activations_per_attempt: 9\n    triggers:\n      - omnigrex_event: polish.exhausted\n")
	for name, tc := range map[string]struct {
		workflow string
		stages   []string
		state    repository.AttemptState
	}{
		"to-human-handoff": {once, nil, repository.AttemptHumanHandoff},
		"to-another-stage": {routed, []string{"translate"}, repository.AttemptActive},
	} {
		actionScenario(t, "exhausted-action-is-admissible/"+name, workflowFile(tc.workflow), func(t *testing.T, run *actionRun) {
			const wish = "Polish it again."
			run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
			run.looks()
			run.starts("polish within its budget", func() { run.accepted(clicked("polish", ala, run.seen("polish").Key, ""), ala) }, "polish")
			run.inState(1, repository.AttemptActive)

			seen := run.seen("polish")
			if !seen.Admissible || seen.Reason != "" {
				t.Errorf("the query returns %+v over the budget, want polish admissible", seen)
			}
			if len(tc.stages) != 0 {
				run.looks()
			}
			run.starts("polish over its budget", func() { run.accepted(clicked("polish", jan, seen.Key, wish), jan) }, tc.stages...)
			run.inState(1, tc.state)
			run.wantEntry(entryHumanAction, jan, wish)
			run.starts("polish over its budget, repeated", func() { run.accepted(clicked("polish", ala, seen.Key, ""), jan) })
		})
	}
}

// action-without-input-keeps-its-text (UI-Q11): revisit takes no text. A text
// that ala gives it anyway does not stop it and is not its input, but her
// entry keeps it. polish takes one, which is the comment input of its Stage.
func TestAnActionThatTakesNoTextKeepsItInItsEntry(t *testing.T) {
	t.Parallel()
	const text, wish = "Look at the last line.", "Shorten it."
	workflow := strings.ReplaceAll(actionsWorkflow, "    inputs: [work_item]\n    max_activations_per_attempt: 9\n", "    inputs: [{comment: {optional: true}}]\n    max_activations_per_attempt: 9\n")
	actionScenario(t, "action-without-input-keeps-its-text", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.looks()
		run.starts("revisit with a text", func() { run.accepted(clicked("revisit", ala, run.seen("revisit").Key, text), ala) }, "revisit")
		run.wantEntry(entryHumanAction, ala, text)
		wantAbsent(t, "the text of an action that takes none", run.latestPrompt(), text)

		run.looks()
		run.starts("polish with a text", func() { run.accepted(clicked("polish", jan, run.seen("polish").Key, wish), jan) }, "polish")
		if line := `- The text that Jan Lis gave the action: "Shorten it."`; !strings.Contains(run.latestPrompt(), line) {
			t.Errorf("the prompt lacks %q:\n%s", line, run.latestPrompt())
		}
	})
}

// command-without-its-text (UI-Q11): translate requires a text. The command
// without one, also with only blank lines, starts nothing, and Omnigrex says
// why in one comment, however often GitHub delivers it. carol, who may only
// read the repository, gets no answer. In Omnigrex a blank text is none.
func TestACommandWithoutItsRequiredTextIsAnswered(t *testing.T) {
	t.Parallel()
	actionScenario(t, "command-without-its-text", actionFiles(), func(t *testing.T, run *actionRun) {
		carol := run.User("carol", "read")
		number := run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		before := len(omnigrexCommentsOn(t, run.Run, number))
		run.starts("translate without a text by a reader", func() { run.Comment(carol, number, "/omnigrex translate") })
		run.starts("translate with blank lines", func() { run.Comment(run.bob, number, "/omnigrex translate\n\n  \n") })
		delivery := lastDelivery(t, run.Run, "issue_comment", "created")
		run.starts("the command, delivered again", func() { run.Redeliver(delivery) })
		answers := omnigrexCommentsOn(t, run.Run, number)[before:]
		if want := "the action `translate` requires a text, and it was run without one."; len(answers) != 1 || !strings.Contains(answers[0], want) {
			t.Errorf("Omnigrex answered %q, want one comment with %q", answers, want)
		}
		if result := run.act(clicked("translate", ala, run.seen("translate").Key, " \n")); result.Accepted || result.Reason == "" {
			t.Errorf("translate with a blank text = %+v, want it refused", result)
		}
		run.looks()
		run.starts("translate with its text", func() { run.Comment(run.bob, number, "/omnigrex translate\nInto Polish.") }, "translate")
	})
}

// action-on-the-change-proposal (UI-Q11, Q12): the Stages of polish and
// revisit require the Change Proposal. Both are inadmissible without an open
// one, also once it was closed, and get it with its head while it is open,
// also one that no outcome declared yet. The command on GitHub does the same.
func TestAnActionGetsTheOpenChangeProposal(t *testing.T) {
	t.Parallel()
	workflow := strings.ReplaceAll(actionsWorkflow, "    inputs: [work_item]\n    max_activations_per_attempt: 9\n", "    inputs: [change_proposal]\n    max_activations_per_attempt: 9\n")
	// The label on the Issue supplies no Change Proposal.
	workflow = v4Replace(t, workflow, "      - github_label: "+polishActionLabel+"\n      - github_label", "      - github_label")
	const none = "no open Change Proposal"
	actionScenario(t, "action-on-the-change-proposal", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		number := run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.refusedFor("polish", "", none, "`polish`")
		before := len(omnigrexCommentsOn(t, run.Run, number))
		run.starts("the command without a Change Proposal", func() { run.Comment(run.bob, number, "/omnigrex polish") })
		if answers := omnigrexCommentsOn(t, run.Run, number)[before:]; len(answers) != 1 || !strings.Contains(answers[0], none) {
			t.Errorf("Omnigrex answered %q, want one comment that says %q", answers, none)
		}
	})
	actionScenario(t, "action-on-the-change-proposal/open", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		// No outcome declares the Change Proposal: looked ends the Stage.
		number := run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("looked", "Added the greeting."))
		pull := run.proposal()
		head := "Pull Request #" + strconv.Itoa(pull) + " at head " + run.GitHub().Projection().PullRequests[0].HeadSHA
		for _, name := range []string{"polish", "revisit"} {
			run.looks()
			run.starts(name, func() { run.accepted(clicked(name, ala, run.seen(name).Key, ""), ala) }, name)
			if prompt := run.latestPrompt(); !strings.Contains(prompt, head) {
				t.Errorf("the prompt of %s does not name the Change Proposal %q:\n%s", name, head, prompt)
			}
		}
		run.looks()
		run.starts("the command", func() { run.Comment(run.bob, number, "/omnigrex polish") }, "polish")

		run.ClosePullRequest(run.bob, pull)
		run.Step()
		settle(run.Run)
		for _, name := range []string{"polish", "revisit"} {
			run.refusedFor(name, "", none, "`"+name+"`")
		}
	})
	actionScenario(t, "action-on-the-change-proposal/again", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("finished", "Finished without a Change Proposal."))
		run.inState(1, repository.AttemptCompleted)
		run.refusedFor("revisit", "", none, "`revisit`")
		run.inState(1, repository.AttemptCompleted)
	})
}

// faultyActions is an actionRun on the memory target over repositories that
// wrap changed.
func faultyActions(t *testing.T, files map[string]string, wrap func(repositories *repository.Repositories)) *actionRun {
	t.Helper()
	repositories := repositorymemory.New()
	wrap(&repositories)
	run := &actionRun{}
	run.conversationRun = newConversationRun(t, func(_ *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
		run.observed = observed
		return configurabletarget.MemoryObserved(repositories, observed), func() repository.Repositories { return repositories }
	}, files)
	return run
}

// racedSave runs once instead of, before, or after the next save of a Work
// Item.
type racedSave struct {
	repository.WorkItems
	before func()
	lose   bool
}

func (items *racedSave) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if before := items.before; before != nil {
		items.before = nil
		before()
	}
	saved, err := items.WorkItems.Save(ctx, item)
	if items.lose && err == nil {
		items.lose = false
		return repository.WorkItem{}, repository.ErrOutcomeUnknown
	}
	return saved, err
}

// lost-response-acts-once (UI-Q12): the store saves ala's action and its
// response is lost. The action is accepted, happened once, and still counts
// as hers.
func TestAnActionWhoseSaveLostItsResponseActsOnce(t *testing.T) {
	t.Parallel()
	items := &racedSave{}
	run := faultyActions(t, actionFiles(), func(repositories *repository.Repositories) {
		items.WorkItems = repositories.WorkItems
		repositories.WorkItems = items
	})
	run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
	key := run.seen("polish").Key
	run.looks()
	items.lose = true
	run.starts("polish with a lost response", func() { run.accepted(clicked("polish", ala, key, ""), ala) }, "polish")
	if items.lose {
		t.Fatal("no response was lost")
	}
	run.starts("polish again", func() { run.accepted(clicked("polish", jan, key, ""), ala) })
	run.wantEntry(entryHumanAction, ala, "polish")
}

// action-beside-a-closure (UI-Q12): bob closes the Issue after ala's action
// read the Work Item and before it is saved. The action is decided again on
// the Work Item as it is then, and is refused because it is closed.
func TestAnActionBesideAClosureIsRefused(t *testing.T) {
	t.Parallel()
	items := &racedSave{}
	run := faultyActions(t, actionFiles(), func(repositories *repository.Repositories) {
		items.WorkItems = repositories.WorkItems
		repositories.WorkItems = items
	})
	number := run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
	key := run.seen("polish").Key
	items.before = func() {
		run.CloseIssue(run.bob, number)
		if err := run.StepOthers(t.Context()); err != nil {
			t.Error(err)
		}
	}
	run.starts("polish beside the closure", func() {
		if result := run.act(clicked("polish", ala, key, "")); result.Accepted || !strings.Contains(result.Reason, "closed") {
			t.Errorf("polish beside the closure = %+v, want it refused because the Work Item is closed", result)
		}
	})
	run.inState(1, repository.AttemptCancelled)
	if entries := run.entriesOf(entryHumanAction, ala); len(entries) != 0 {
		t.Errorf("entries of the refused action = %+v, want none", entries)
	}
}

// lostInput fails the first record of a steering of a person.
type lostInput struct {
	repository.Conversation
	failed atomic.Bool
}

func (conversation *lostInput) Record(ctx context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	if entry.Kind == repository.EntrySteering && conversation.failed.CompareAndSwap(false, true) {
		return repository.Entry{}, errRecord
	}
	return conversation.Conversation.Record(ctx, workItem, entry)
}

// input-without-its-entry (UI-Q12): Omnigrex accepts ala's steering and fails
// before it records the entry. She submits it again after the work ended:
// the same input gets its entry, and a new steering is refused.
func TestARepeatedInputCompletesItsEntry(t *testing.T) {
	t.Parallel()
	const steering = "Keep it to one line."
	conversation := &lostInput{}
	run := faultyActions(t, actionFiles(), func(repositories *repository.Repositories) {
		conversation.Conversation = repositories.Conversation
		repositories.Conversation = conversation
	})
	steer := configurabletarget.HumanAction{Kind: configurabletarget.ActionSteer, Text: steering, By: ala, Key: "steer-1"}
	run.Script(baseline.Developer, scriptedagent.Hook(func(ctx context.Context) error {
		result, err := configurabletarget.HumanActionsOf(run.observed).Act(ctx, "W-1", steer)
		if !errors.Is(err, errRecord) || result.Accepted {
			t.Errorf("the steering whose entry was lost = %+v, %v, want the failure of the store", result, err)
		}
		return nil
	}), scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
	run.Script(baseline.Developer, scriptedagent.AssessInput("Kept it to one line."), scriptedagent.Finish("finished", "Finished the greeting."))
	run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors."), bindingLabelX)
	settle(run.Run)
	run.inState(1, repository.AttemptCompleted)

	jans := steer
	jans.By = jan
	run.accepted(jans, ala)
	run.accepted(steer, ala)
	run.wantEntry("steering", ala, "")
	steer.Key = "steer-2"
	for _, action := range run.available() {
		switch action.Kind {
		case configurabletarget.ActionComment:
			if !action.Admissible {
				t.Errorf("the query returns %+v once the work ended, want a comment admissible", action)
			}
		case configurabletarget.ActionSteer:
			if result := run.act(steer); result != (configurabletarget.ActionResult{Reason: action.Reason}) || result.Reason == "" {
				t.Errorf("a new steering once the work ended = %+v, want it refused for the reason of the query, %q", result, action.Reason)
			}
			fallthrough
		case configurabletarget.ActionAnswer, configurabletarget.ActionAmend:
			if action.Admissible {
				t.Errorf("the query returns %+v once the work ended, want it inadmissible", action)
			}
		}
	}
}

// refused-input-may-be-submitted-again (UI-Q12): an answer to a round that
// nobody asked is refused in Omnigrex, for the reason that the query gives,
// and its key stays free: once the agent asked, the same submission answers.
func TestARefusedInputKeepsItsKeyFree(t *testing.T) {
	t.Parallel()
	actionScenario(t, "refused-input-may-be-submitted-again", actionFiles(), func(t *testing.T, run *actionRun) {
		answer := configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ala, Key: "answer-1"}
		admissible := func(kind configurabletarget.ActionKind) bool {
			actions := run.available()
			index := slices.IndexFunc(actions, func(action configurabletarget.AvailableAction) bool { return action.Kind == kind })
			return actions[index].Admissible
		}
		run.Script(baseline.Developer, scriptedagent.Hook(func(context.Context) error {
			if result := run.act(answer); result.Accepted || result.Reason == "" || admissible(configurabletarget.ActionAnswer) || admissible(configurabletarget.ActionAmend) {
				t.Errorf("an answer before the question = %+v, want it refused and no answer or amendment admissible: %+v", result, run.available())
			}
			if !admissible(configurabletarget.ActionSteer) || !admissible(configurabletarget.ActionComment) {
				t.Errorf("the query returns %+v while a Stage runs, want steer and comment admissible", run.available())
			}
			return nil
		}), scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors."), bindingLabelX)
		settle(run.Run)
		if !admissible(configurabletarget.ActionAnswer) {
			t.Errorf("the query returns %+v while an agent waits, want answer admissible", run.available())
		}
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose Polish."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("the same answer after the question", func() { run.accepted(answer, ala) }, "look")
		run.wantEntry("answer", ala, "")
	})
}

// key-outlives-a-restart (UI-Q12): another process of Omnigrex, which knows
// only the store, returns the first result of a key that was used before.
// A submission without a key or an Omnigrex user is a failure of its caller.
func TestAUsedKeyOutlivesARestart(t *testing.T) {
	t.Parallel()
	composed := &composition{}
	run, maintainer, issue := composedRun(t, composed, actionFiles())
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	id := composedWorkItem(t, composed).ID
	person := func(name string) repository.Person {
		return repository.Person{Kind: repository.PersonOmnigrexUser, Name: name, ExternalID: name}
	}
	act := func(name string) coordinator.ActionResult {
		t.Helper()
		result, err := composed.coordinator().RunAction(t.Context(), id, "polish", coordinator.Submission{By: person(name), Key: "the-key"})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
	first := act("ala")
	if err := composed.restart(nil); err != nil {
		t.Fatal(err)
	}
	repeated := coordinator.ActionResult{Accepted: true, By: person("ala"), Repeated: coordinator.RepeatedBySomebodyElse}
	if again := act("jan"); again != repeated || first != (coordinator.ActionResult{Accepted: true, By: person("ala")}) {
		t.Errorf("results before and after the restart = %+v and %+v, want ala's action accepted twice", first, again)
	}
	settle(run)
	if stages := admittedStages(run); !slices.Equal(stages, []string{"look", "polish"}) {
		t.Errorf("admitted Stages = %q, want polish once", stages)
	}
	for what, submission := range map[string]coordinator.Submission{
		"no key":        {By: person("ala")},
		"nobody":        {Key: "another-key"},
		"a GitHub user": {By: repository.Person{Kind: repository.PersonGitHubUser, Name: "bob", ExternalID: "7"}, Key: "another-key"},
	} {
		if result, err := composed.coordinator().ResumeWork(t.Context(), id, submission); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("a resume with %s = %+v, %v, want ErrInvalid", what, result, err)
		}
	}
}
