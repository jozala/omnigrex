package configurabletarget_test

// The findings of the reviews of M8 slice S7 that show in whole scenarios. They
// run on every target, except where a test needs its own repositories.

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// repositoryPath is what create_work_item reads first of the default branch.
const repositoryPath = "/repos/acme/widgets"

// notAdmitted matches the refusal of a slice whose started_by leaves milestone out.
var notAdmitted = regexp.MustCompile("(?is)created no Work Item.*started_by of the Workflow `slice` does not admit")

// hooked is a step of a script that does what a person does meanwhile.
func hooked(act func()) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		act()
		return nil
	})
}

// A person ends the Turn's activation while create_work_item reads the default
// branch, by closing W-1 or by a trigger that is over the budget of the Stage, a
// Human Handoff. The write that would create W-2 finds that, so nothing is
// created, and the agent reads why (M7-Q22).
func TestAnEndedTurnCreatesNoWorkItem(t *testing.T) {
	t.Parallel()
	files := creatingFiles(t)
	files[".omnigrex/workflows/"+milestoneFlow+".yaml"] = strings.Replace(milestoneDefinition, "max_activations_per_attempt: 5", "max_activations_per_attempt: 1", 1)
	for name, test := range map[string]struct {
		act   configurabletarget.HumanAction
		state repository.AttemptState
	}{
		"closed":        {configurabletarget.HumanAction{Kind: configurabletarget.ActionClose, By: ann, Key: "close-1"}, repository.AttemptCancelled},
		"Human Handoff": {configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "dispatch", By: ann, Key: "dispatch-1"}, repository.AttemptHumanHandoff},
	} {
		mirrorScenario(t, name, files, "", func(t *testing.T, mirrored *mirrorRun) {
			run := &creatingRun{&lifecycleRun{mirrored}}
			run.Script(dispatcher,
				hooked(func() {
					run.GitHub().BeforeCall(http.MethodGet, repositoryPath, func() {
						if result, err := run.core.Act(context.WithoutCancel(t.Context()), "W-1", test.act); err != nil || !result.Accepted {
							t.Errorf("%s = %+v, %v, want it accepted", test.act.Kind, result, err)
						}
					})
				}),
				createNative(),
				scriptedagent.Finish("dispatched", dispatchedSum),
			)
			run.create(false)
			run.start(milestoneFlow, ann)
			run.settled()

			run.created(0)
			run.inState(milestoneFlow, 1, test.state)
			wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, regexp.MustCompile("created no Work Item: This Turn's activation has ended"))
			run.wantStages("dispatch")
		})
	}
}

// doNotLoad matches the whole refusal of a call while the Definitions of the
// default branch do not load.
var doNotLoad = regexp.MustCompile("^" + regexp.QuoteMeta("Omnigrex created no Work Item: the Workflow `slice` cannot start, "+
	"because the Workflow Definitions of the default branch do not load; a person has to repair them there.") + "$")

// create_work_item goes by the default branch as it stands at the call, and not
// by the Definition that W-1 runs (M7 plan section 3.2; M7-Q22, Q23, Q49). A
// slice that no longer admits milestone, or is no Definition, starts nothing, and
// the refusal of the latter quotes nothing of the file (decision 0114).
// Once it admits milestone again, the same key starts the Work Item, at that
// commit, and the description is the agent's. After that the key names it,
// whatever the default branch says (M7-Q6).
func TestCreateWorkItemGoesByTheDefaultBranchAtTheCall(t *testing.T) {
	t.Parallel()
	const path = ".omnigrex/workflows/slice.yaml"
	creatingScenario(t, "default-branch-at-the-call", func(t *testing.T, run *creatingRun) {
		restored := ""
		revoke := func() {
			run.CommitDefaultBranch(run.alice, map[string]string{path: strings.Replace(startedSliceDefinition, "workflow: milestone", "workflow: planning", 1)})
		}
		run.Script(dispatcher,
			hooked(revoke),
			createNative(),
			hooked(func() { run.CommitDefaultBranch(run.alice, map[string]string{path: "version: 1\nstages: none\n"}) }),
			createNative(),
			hooked(func() { restored = run.CommitDefaultBranch(run.alice, map[string]string{path: startedSliceDefinition}) }),
			createNative(),
			hooked(revoke),
			createNative(),
			scriptedagent.Finish("dispatched", dispatchedSum),
		)
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
		run.begin(milestoneFlow, false)

		answers := wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, notAdmitted, doNotLoad, nil, nil)
		if answers[2].Text != answers[3].Text {
			t.Errorf("the call again = %q, want the Work Item of the first, %q", answers[3].Text, answers[2].Text)
		}
		created := run.itemOf(run.created(1)[0].Reference)
		if len(created.Attempts) != 1 || created.Attempts[0].SourceCommit != restored {
			t.Errorf("Attempts of the Work Item = %+v, want one at the commit %s", created.Attempts, restored)
		}
		if want := (repository.Person{Kind: repository.PersonAgent, Name: dispatcher}); created.Texts[0].Author != want {
			t.Errorf("the description is by %+v, want %+v", created.Texts[0].Author, want)
		}
	})
}

// The agent does not read why the Definitions do not load, so the log tells the
// operator, without a credential that somebody committed to them.
func TestTheLogSaysWhyTheDefinitionsDoNotLoad(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, source := composedRun(t, composed, m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		hooked(func() {
			run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/slice.yaml": "version: 1\n" + scenario.ProviderAPIKey + ": leaked\n"})
		}),
		createWorkItem("S1", "slice", "S1: Add the greeting", sliceBody),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	startMilestone(t, run, maintainer, source)

	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, doNotLoad)
	logged.mutex.Lock()
	defer logged.mutex.Unlock()
	lines := logged.buffer.String()
	if !regexp.MustCompile(`create_work_item was refused.* key=S1 workflow=slice error=.*slice\.yaml.*\[REDACTED\]`).MatchString(lines) {
		t.Errorf("the log does not say why the Definitions do not load:\n%s", lines)
	}
	if strings.Contains(lines, scenario.ProviderAPIKey) {
		t.Errorf("the log carries the credential:\n%s", lines)
	}
}

// A call that fails before the creation, on a read of the default branch,
// creates nothing, and the agent calls again with the same key.
func TestCreateWorkItemThatFailsBeforeItsCreationIsCalledAgain(t *testing.T) {
	t.Parallel()
	creatingScenario(t, "failed-read", func(t *testing.T, run *creatingRun) {
		var end func()
		run.Script(dispatcher,
			hooked(func() {
				end = run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: repositoryPath, Status: http.StatusBadGateway})
			}),
			createNative(),
			hooked(func() { end() }),
			createNative(),
			scriptedagent.Finish("dispatched", dispatchedSum),
		)
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
		run.begin(milestoneFlow, false)

		wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, unavailableCall, nil)
		run.created(1)
	})
}

// racedCreations stores another creation of the same key and content hash right
// before the first one, as a call at the same time does.
type racedCreations struct {
	repository.WorkItems
	raced bool
}

func (items *racedCreations) CreateFrom(ctx context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	if !items.raced {
		items.raced = true
		other := creation
		link := *creation.Link
		link.Content = strings.Repeat("0", len(link.Content))
		link.WorkItem, other.Link = creation.Item.ID, &link
		if _, _, err := items.WorkItems.CreateFrom(ctx, other); err != nil {
			return repository.WorkItem{}, false, err
		}
	}
	return items.WorkItems.CreateFrom(ctx, creation)
}

// Of two calls at once with one key and different contents, the one that comes
// second is refused as a later one is (M7-Q6).
func TestTheLoserOfTwoCallsOfAKeyIsRefusedForOtherContent(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &racedCreations{WorkItems: repositories.WorkItems}
	run, maintainer, source := composedRun(t, &composition{repositories: repositories}, m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
	startMilestone(t, run, maintainer, source)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, regexp.MustCompile(`(?i)created no Work Item.*S1.*already names`))
}

// stoppingCreations stops Omnigrex right before or right after the first
// creation of a Work Item: until it starts again, it stores nothing more.
type stoppingCreations struct {
	repository.WorkItems
	stored        bool
	stopped, down bool
}

func (items *stoppingCreations) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.down {
		return repository.WorkItem{}, errStopped
	}
	return items.WorkItems.Save(ctx, item)
}

func (items *stoppingCreations) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if items.down {
		return repository.WorkItem{}, errStopped
	}
	return items.WorkItems.SaveFenced(ctx, item, fence)
}

func (items *stoppingCreations) CreateFrom(ctx context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	if items.stopped {
		return items.WorkItems.CreateFrom(ctx, creation)
	}
	items.stopped, items.down = true, true
	if items.stored {
		if _, _, err := items.WorkItems.CreateFrom(ctx, creation); err != nil {
			return repository.WorkItem{}, false, err
		}
	}
	return repository.WorkItem{}, false, errStopped
}

// Omnigrex stops right before or right after the write of work_item_create, and
// starts again: one Work Item with one Issue (UI-Q37, Q51).
func TestACrashAtTheCreationCreatesOneWorkItem(t *testing.T) {
	t.Parallel()
	for name, stored := range map[string]bool{"before it": false, "after it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repositories := repositorymemory.New()
			kept := repositories
			stopping := &stoppingCreations{WorkItems: repositories.WorkItems, stored: stored}
			repositories.WorkItems = stopping
			composed := &composition{repositories: repositories}
			files := creatingFiles(t)
			files[".omnigrex/team/planner.md"] = plannerProfile
			run, maintainer, source := composedRun(t, composed, files)
			creationWays[0].script(run)
			run.AddLabel(maintainer, source, bindingLabelOf(planningFlow))
			restarts := 0
			for range 3 {
				if err := run.StepOthers(t.Context()); errors.Is(err, errStopped) {
					restarts, stopping.down = restarts+1, false
					if err := composed.restart(composed.configure); err != nil {
						t.Fatal(err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				run.AdvanceClock(5 * time.Minute)
			}
			settleForADay(run)

			items, err := configurabletarget.NativeWorkItems(t.Context(), kept)
			if err != nil {
				t.Fatal(err)
			}
			issues := createdOnGitHub(t, run)
			if restarts != 1 || len(items) != 2 || len(issues) != 1 || items[1].LinkedIssue != issues[0] {
				t.Errorf("Work Items = %q and Issues that Omnigrex created = %v after %d restarts, want one from W-1 with its Issue after one", describedItems(items), issues, restarts)
			}
		})
	}
}

// closingAtCreation closes the source of the first creation at the same time: the
// closing has read everything by then, and is stored right after the creation.
type closingAtCreation struct {
	repository.WorkItems
	close   func()
	pending *repository.Creation
	created repository.WorkItem
	err     error
}

func (items *closingAtCreation) CreateFrom(ctx context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	if items.close == nil {
		return items.WorkItems.CreateFrom(ctx, creation)
	}
	closing := items.close
	items.close, items.pending = nil, &creation
	closing()
	return items.created, true, items.err
}

func (items *closingAtCreation) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.pending != nil && item.Closed && item.ID == items.pending.Source {
		items.created, _, items.err = items.WorkItems.CreateFrom(ctx, *items.pending)
		items.pending = nil
	}
	return items.WorkItems.Save(ctx, item)
}

// A Source Work Item that closes while it creates its first Started Work Item
// says that this one stays open, as for any other (M7-Q72).
func TestAClosingAtTheCreationReportsTheOpenWorkItem(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	closing := &closingAtCreation{WorkItems: repositories.WorkItems}
	repositories.WorkItems = closing
	run, maintainer, source := composedRun(t, &composition{repositories: repositories}, m7Files(startedBy(byMilestone), nil))
	closing.close = func() {
		run.CloseIssue(maintainer, source)
		if err := run.StepOthers(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	}
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
	startMilestone(t, run, maintainer, source)

	if comments := omnigrexCommentsOn(t, run, source); closing.err != nil || closing.created.ID == "" || !slices.ContainsFunc(comments, stayOpen.MatchString) {
		t.Errorf("created %q, %v, and commented %q, want one Work Item and a comment that it stays open", closing.created.ID, closing.err, comments)
	}
}

// Each action of a Workflow creates its own Work Item, also the same action after
// a second plan (UI-Q37).
func TestEachPlanCreatesAWorkItemOfItsOwn(t *testing.T) {
	t.Parallel()
	files := creatingFiles(t)
	files[".omnigrex/workflows/"+describingFlow+".yaml"] = strings.Replace(describingDefinition, workItemDescriptionUpdate, workItemCreate, 1)
	mirrorScenario(t, "two-plans", files, "", func(t *testing.T, mirrored *mirrorRun) {
		run := &creatingRun{&lifecycleRun{mirrored}}
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.begin(describingFlow, false)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", replanSummary, replannedPlan))
		run.declared("replan")
		created := run.created(2)
		run.wantDescriptions(created[0].Reference, plan)
		run.wantDescriptions(created[1].Reference, replannedPlan)
	})
}

// reportingDefinition publishes what dispatch reports through action.
func reportingDefinition(action string) string {
	return `version: 1
stages:
  dispatch:
    profile: dispatcher
    instructions: Report.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      dispatched:
        kind: done
        ends_attempt: true
        actions:
          - ` + action + `: {include_agent_output: true}
`
}

// A summary mentions nobody, also in the description that an agent wrote and
// also the participants of the Issue, which only an output may mention (decision
// 0093). The Issue then shows Omnigrex's own text, which is nobody's edit.
func TestASummaryAsADescriptionMentionsNobody(t *testing.T) {
	t.Parallel()
	for _, action := range []string{workItemCreate, workItemDescriptionUpdate} {
		files := workflowFile(reportingDefinition(action))
		files[".omnigrex/team/dispatcher.md"] = dispatcherProfile
		mirrorScenario(t, action, files, "", func(t *testing.T, mirrored *mirrorRun) {
			run := &creatingRun{&lifecycleRun{mirrored}}
			run.Script(dispatcher, scriptedagent.Finish("dispatched", "Ask @alice or &comm<!-- gap -->at;alice, please."))
			number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
			run.bind(run.GitHub(), number, bindingLabelX)
			settle(run.Run)

			item := run.storedWorkItems()[0]
			if action == workItemCreate {
				item = run.created(1)[0]
			}
			body := run.issue(item.LinkedIssue).Body
			if strings.Contains(html.UnescapeString(body), "@alice") || !strings.Contains(body, "The agent reported:\n\n> Ask @\u200balice or ") {
				t.Errorf("the body of #%d = %q, want the summary without a mention", item.LinkedIssue, body)
			}
			texts := len(run.itemOf(item.Reference).Texts)
			run.EditIssueBody(run.bob, item.LinkedIssue, body+"\n")
			settle(run.Run)
			if stored := run.itemOf(item.Reference).Texts; len(stored) != texts {
				t.Errorf("revisions = %+v, want none by bob, who only saved the Issue", stored)
			}
		})
	}
}

// GitHub shows what an agent wrote as Omnigrex renders it: with broken mentions,
// escaped commands, and without comments. Whoever saves the Issue without
// changing that edits nothing, also when only what Omnigrex added goes (UI-Q5).
func TestSavingTheIssueOfAnAgentsTextIsNoEdit(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"a mention": "# Plan\n\nAdd `@types/node` for @alice.",
		"a command": "# Plan\n\n/omnigrex dispatch\n\nThen wait.",
		"a comment": "# Plan\n\nAdd it.<!-- later -->",
	} {
		// The next plan waits while GitHub fails, and is still written.
		creatingScenario(t, name+"/a plan that waits", func(t *testing.T, run *creatingRun) {
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, text))
			number := run.opened(describingFlow)
			end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
			run.Script(planner, scriptedagent.FinishWithOutput("planned", replanSummary, text+"\n\nSecond."))
			run.declared("replan")
			run.EditIssueBody(run.bob, number, strings.ReplaceAll(run.issue(number).Body, "\n", "\r\n")+"\r\n")
			run.Step()
			end()
			run.settled()

			run.wantDescriptions("W-1", unlinkedDescription, text, text+"\n\nSecond.")
			if body := run.issue(number).Body; !strings.Contains(body, "Second.") {
				t.Errorf("the Issue shows %q, want the second plan", body)
			}
		})
		// Bob deletes the line that names the source.
		creatingScenario(t, name+"/a line of Omnigrex's", func(t *testing.T, run *creatingRun) {
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, text))
			source := run.opened(planningFlow)
			created := run.created(1)[0]
			body := run.issue(created.LinkedIssue).Body
			line := fmt.Sprintf("Planned in #%d.", source)
			if !strings.Contains(body, line) {
				t.Fatalf("the body = %q, want the line %q", body, line)
			}
			run.EditIssueBody(run.bob, created.LinkedIssue, strings.Replace(body, line, "", 1))
			run.settled()
			run.wantDescriptions(created.Reference, text)
		})
	}
}

// A zero-width space that Omnigrex did not put after an at sign is text like any
// other, so its edit is one (UI-Q5).
func TestAnEditOfAZeroWidthSpaceIsKept(t *testing.T) {
	t.Parallel()
	const text = "Use `const v = \"abcd\"` for @mallory."
	creatingScenario(t, "zero-width-space", func(t *testing.T, run *creatingRun) {
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, text))
		number := run.opened(describingFlow)
		edited := strings.Replace(run.issue(number).Body, "abcd", "ab\u200bcd", 1)
		run.EditIssueBody(run.bob, number, edited)
		run.settled()
		run.wantDescriptions("W-1", unlinkedDescription, text, edited)
	})
}

// The quoted detail of a Human Handoff has a comment that it leaves open. The
// output after it stands whole in the Work Item and on its Issue (decision 0093).
func TestAnOpenCommentInAQuoteLeavesTheOutputWhole(t *testing.T) {
	t.Parallel()
	const definition = `version: 1
on_handoff:
  - ` + workItemDescriptionUpdate + `: {include_handoff_cause: true, include_agent_output: true}
stages:
  dispatch:
    profile: dispatcher
    instructions: Report.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      blocked:
        kind: blocked
`
	files := workflowFile(definition)
	files[".omnigrex/team/dispatcher.md"] = dispatcherProfile
	mirrorScenario(t, "open-comment", files, "", func(t *testing.T, mirrored *mirrorRun) {
		run := &creatingRun{&lifecycleRun{mirrored}}
		run.Script(dispatcher, scriptedagent.FinishWithOutput("blocked", "Blocked: the file has an open <!-- in it", plan))
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		texts := run.itemOf("W-1").Texts
		stored, body := texts[len(texts)-1].Description, visible(run.issue(number).Body)
		if len(texts) != 2 || !strings.HasSuffix(stored, "\n\n"+plan) || !strings.HasSuffix(strings.TrimSpace(body), "\n\n"+plan) {
			t.Errorf("the Work Item says %q and the Issue %q, want both to end with the whole output", stored, body)
		}
	})
}

// wantDescriptions checks the revisions of the description of the Work Item
// reference.
func (run *creatingRun) wantDescriptions(reference string, want ...string) {
	run.t.Helper()
	var got []string
	for _, item := range run.storedWorkItems() {
		if item.Reference == reference {
			for _, revision := range item.Descriptions {
				got = append(got, revision.Text)
			}
		}
	}
	if !slices.Equal(got, want) {
		run.t.Errorf("descriptions of %s = %q, want %q", reference, got, want)
	}
}
