package configurabletarget_test

// M6 slice P5 (M6 plan section 2: M6-Q10, Q11, Q16, Q26, with Q19 and Q24
// for the created Issue's body; design section 3.4): new-Issue planning.
// The scenarios run on every readable target (memory, and postgres in the
// integration tier), except the restart after a crash, which only the
// composed memory target can stop and restart. They are written from the
// plan before the implementation.
//
// Expected behaviour of the targets:
//
//   - A github_issue_create action creates an Issue in the Work Item's
//     repository through the Developer App, the App of the Definition's
//     other GitHub actions: the source Issue's title with an optional
//     literal title_prefix, a body of the rendered agent output with a
//     "Planned in #N" line and a hidden Omnigrex marker, and the configured
//     labels. It then comments on the source Issue with a link to the new
//     Issue, so the two link both ways (M6-Q10).
//   - It starts no Workflow: a human adds omnigrex:workflow:<name> to the
//     new Issue, which starts that Workflow under the write-or-above actor
//     policy. Definition validation rejects a binding label in its labels
//     and in every label action (M6-Q10).
//   - A retry after an uncertain create finds the Issue it created before,
//     by listing the repository's recent Issues created by the Omnigrex App
//     and matching the marker that carries the effect's identity, and never
//     creates a second one (section 3.4).
//   - The source Issue stays open (M6-Q11).
//   - The output renders as Markdown, published whole or refused at
//     complete_stage (M6-Q19, Q24), with live mentions only of the Work
//     Item Issue's human participants; the Work Item Issue is the source
//     Issue. With include_agent_output on a declaration without an output
//     the action publishes the summary, and it is not limited to outcomes
//     whose kind requires an output (M6-Q20, Q26).
//   - planning.yaml is one planning Stage whose plan outcome, named
//     planned, creates the new Issue and ends the Attempt; the unchanged
//     development.yaml then runs on the new Issue once a human binds it
//     (M6-Q16).
//
// The action's syntax these scenarios assume, in the shape of
// github_comment's object form:
//
//	- github_issue_create:
//	    include_agent_output: true
//	    title_prefix: "Implement: "
//	    labels: [planned, needs-implementation]

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// sourceTitle is the title of the scenario's Issue, the source Issue.
	sourceTitle = "Add a greeting"
	// issuesPath is the REST collection of the repository's Issues.
	issuesPath = "/repos/acme/widgets/issues"
	// plannedLabels are the labels a github_issue_create action configures.
	plannedLabels = "labels: [planned, needs-implementation]"
	// planningTemplate and its binding label are the new-Issue planning
	// template of this repository (M6-Q16).
	planningTemplate     = ".omnigrex/workflows/planning.yaml"
	planningBindingLabel = "omnigrex:workflow:planning"
)

// wantPlannedLabels are plannedLabels, sorted.
var wantPlannedLabels = []string{"needs-implementation", "planned"}

// issueCreateWith returns a github_issue_create action, indented for an
// outcome's actions, that includes the agent output, with the options
// members.
func issueCreateWith(indent string, options ...string) string {
	action := indent + "- github_issue_create:\n" + indent + "    " + includeOutput + "\n"
	for _, option := range options {
		action += indent + "    " + option + "\n"
	}
	return action
}

// newIssueWorkflow is one planning Stage of the planner Profile whose plan
// outcome creates a new Issue with the options and ends the Attempt, and
// which may ask a human or hand off as blocked.
func newIssueWorkflow(options ...string) string {
	return "version: 1\n" + formerDefaultStates + `stages:
  planning:
    profile: planner
    instructions: Investigate the Issue and write an implementation plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        description: Declare when your output is the complete plan.
        ends_attempt: true
        actions:
` + issueCreateWith(outcomeIndent8, options...) + `      needs_input:
        kind: needs_human_input
      blocked:
        kind: blocked
`
}

// createdIssues returns the Issues other than the source Issue that the
// Developer App created, and every other Issue but the source Issue, read
// through GitHub's REST API in number order.
func createdIssues(t *testing.T, run *scenario.Run) (created, others []githubapi.Issue) {
	t.Helper()
	client, token := developerClient(t, run)
	for _, projected := range run.GitHub().Projection().Issues {
		if projected.Number == workItem {
			continue
		}
		issue, err := client.GetIssue(t.Context(), token, scenario.Owner, scenario.Repository, projected.Number)
		if err != nil {
			t.Fatal(err)
		}
		if issue.User.Login == developerBot {
			created = append(created, issue)
		} else {
			others = append(others, issue)
		}
	}
	return created, others
}

// onlyCreatedIssue returns the one Issue the Developer App created.
func onlyCreatedIssue(t *testing.T, run *scenario.Run) githubapi.Issue {
	t.Helper()
	created, _ := createdIssues(t, run)
	if len(created) != 1 {
		t.Fatalf("Issues the Developer App created = %s, want one", describedIssues(created))
	}
	return created[0]
}

func describedIssues(issues []githubapi.Issue) string {
	var described []string
	for _, issue := range issues {
		described = append(described, fmt.Sprintf("#%d %q", issue.Number, issue.Title))
	}
	return fmt.Sprintf("%q", described)
}

// labelNames are the sorted names of an Issue's labels.
func labelNames(issue githubapi.Issue) []string {
	var names []string
	for _, label := range issue.Labels {
		names = append(names, label.Name)
	}
	slices.Sort(names)
	return names
}

// linksTo matches a reference to Issue number: #<number> or its URL.
func linksTo(number int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`(?:^|[^\w/])#%d\b|/issues/%d\b`, number, number))
}

// backLinks returns the Developer App's comments on the source Issue that
// link to Issue number.
func backLinks(t *testing.T, run *scenario.Run, number int) []string {
	t.Helper()
	var bodies []string
	for _, comment := range issueComments(t, run) {
		if comment.User.Login == developerBot && linksTo(number).MatchString(published(comment.Body)) {
			bodies = append(bodies, comment.Body)
		}
	}
	return bodies
}

// plannedIn matches the "Planned in #1" line of a created Issue's body.
var plannedIn = regexp.MustCompile(`(?m)^\W*Planned in #1\b`)

// wantMarked checks that body carries a valid Omnigrex marker and no
// untrusted one.
func wantMarked(t *testing.T, what, body string) {
	t.Helper()
	if inspection := githubapi.InspectMarkers(body); inspection.Untrusted || len(inspection.Markers) == 0 {
		t.Errorf("%s carries no valid Omnigrex marker (%+v):\n%s", what, inspection, body)
	}
}

// issueCreations are the Developer App's Issue creations in the mutation
// log.
func issueCreations(run *scenario.Run) []fakegithub.Mutation {
	var creations []fakegithub.Mutation
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Actor == developerBot && mutation.Method == http.MethodPost && mutation.Path == issuesPath {
			creations = append(creations, mutation)
		}
	}
	return creations
}

// wantOneIssueCreatedAndLinked checks that the Developer App created one
// Issue, with one creation request that GitHub applied, and linked it once
// from the source Issue, and returns it.
func wantOneIssueCreatedAndLinked(t *testing.T, run *scenario.Run) githubapi.Issue {
	t.Helper()
	if creations := issueCreations(run); len(creations) != 1 {
		t.Errorf("the Developer App's Issue creations = %+v, want one", creations)
	}
	created := onlyCreatedIssue(t, run)
	links := slices.DeleteFunc(backLinks(t, run, created.Number), func(body string) bool {
		return startedReport.MatchString(body) || strings.HasPrefix(body, handoffNotice)
	})
	if len(links) != 1 {
		t.Errorf("the source Issue's comments that link to #%d = %q, want one", created.Number, links)
	}
	return created
}

// startedReport matches the marker of the report that a closure of a
// Source Work Item's Issue posts on its open Started Work Items (M7-Q72),
// which links to them but is no linking comment, as the notice of a Human
// Handoff may.
var startedReport = regexp.MustCompile(`operation=\S+:started\.\d+:\d+ -->`)

// wantSourceIssueOpen checks that the source Issue is open and that no
// Omnigrex App ever changed its state (M6-Q11).
func wantSourceIssueOpen(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == workItem && issue.State != "open" {
			t.Errorf("the source Issue #%d is %s, want it open", workItem, issue.State)
		}
	}
	for _, mutation := range run.GitHub().Mutations() {
		if omnigrexApp.MatchString(mutation.Actor) && mutation.Path == issuesPath+"/"+strconv.Itoa(workItem) && mutation.Details["state"] != "" {
			t.Errorf("Omnigrex changed the source Issue's state: %+v", mutation)
		}
	}
}

// plan-creates-new-issue-with-backlink (M6-Q10, Q16, Q19, Q20, Q24,
// section 3.4): the plan outcome's github_issue_create creates one Issue
// through the Developer App with the source Issue's title, a body of the
// plan rendered as Markdown, not the summary, with a "Planned in #1" line
// and an Omnigrex marker, and the configured labels, and comments on the
// source Issue with a link to it. It starts no Workflow: the planning Turn
// is the only Turn, and the new Issue binds no Work Item. A plan at the
// output limit is published whole, never cut.
func TestPlanCreatesNewIssueWithBacklink(t *testing.T) {
	t.Parallel()
	t.Run("a plan", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := m6Run(t, target, newIssueWorkflow(plannedLabels))
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
			bind(run, maintainer, issue)
			wantBound(t, run)

			wantDeclarations(t, run, planner)
			created := wantOneIssueCreatedAndLinked(t, run)
			if created.Title != sourceTitle {
				t.Errorf("the new Issue's title = %q, want the source Issue's %q", created.Title, sourceTitle)
			}
			if created.State != "open" {
				t.Errorf("the new Issue is %s, want it open", created.State)
			}
			if labels := labelNames(created); !slices.Equal(labels, wantPlannedLabels) {
				t.Errorf("the new Issue's labels = %q, want the configured %q", labels, wantPlannedLabels)
			}
			body := published(created.Body)
			wantMarkdownLines(t, "the new Issue's body", body, plan)
			if !plannedIn.MatchString(body) {
				t.Errorf("the new Issue's body has no line \"Planned in #1\":\n%s", body)
			}
			if strings.Contains(body, planSummary) {
				t.Errorf("the new Issue's body holds the summary %q, want only the output (M6-Q20):\n%s", planSummary, body)
			}
			wantMarked(t, "the new Issue's body", created.Body)
			link := backLinks(t, run, created.Number)
			if len(link) == 1 {
				wantMarked(t, "the back-link comment", link[0])
			}

			// The back-link follows the creation it links to.
			creation, comment := -1, -1
			for index, mutation := range run.GitHub().Mutations() {
				switch {
				case mutation.Actor == developerBot && mutation.Method == http.MethodPost && mutation.Path == issuesPath:
					creation = index
				case mutation.Actor == developerBot && mutation.Method == http.MethodPost && mutation.Path == fmt.Sprintf("%s/%d/comments", issuesPath, workItem):
					comment = index
				}
			}
			if creation < 0 || comment < creation {
				t.Errorf("the creation is mutation %d and the back-link comment %d, want the comment after the creation", creation, comment)
			}

			// It starts no Workflow (M6-Q10).
			if admissions := run.Effects().Admissions; len(admissions) != 1 || admissions[0].Stage != "planning" {
				t.Errorf("admissions = %+v, want only the planning Turn", admissions)
			}
			if bindings := labelsWithPrefix(created, "omnigrex:workflow:"); len(bindings) != 0 {
				t.Errorf("the new Issue carries the binding labels %q, want none", bindings)
			}
			wantAttemptCompleted(t, mustRead(t, read))
		})
	})
	t.Run("a plan at the output limit", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := m6Run(t, target, newIssueWorkflow())
			long := outputOf(maxOutputBytes)
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, long))
			bind(run, maintainer, issue)
			wantBound(t, run)

			wantDeclarations(t, run, planner)
			body := wantOneIssueCreatedAndLinked(t, run).Body
			if !strings.Contains(body, strings.TrimSpace(long)) {
				t.Errorf("the new Issue's body of %d bytes does not hold the whole plan of %d bytes; it ends:\n%s", len(body), len(long), body[max(0, len(body)-300):])
			}
			if strings.Contains(strings.ToLower(body), "truncated") {
				t.Error("the new Issue's body was truncated, want the whole plan (M6-Q24)")
			}
		})
	})
}

// labelsWithPrefix returns the labels of issue that start with prefix, in
// any case.
func labelsWithPrefix(issue githubapi.Issue, prefix string) []string {
	var labels []string
	for _, label := range labelNames(issue) {
		if strings.HasPrefix(strings.ToLower(label), prefix) {
			labels = append(labels, label)
		}
	}
	return labels
}

// new-issue-title-prefix (M6-Q10): the new Issue's title is the source
// Issue's title after the configured title_prefix, taken literally.
func TestNewIssueTitlePrefix(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ option, title string }{
		"a prefix":                      {`title_prefix: "Implement: "`, "Implement: " + sourceTitle},
		"a prefix with Markdown and #1": {`title_prefix: "[Plan #1] {{title}} "`, "[Plan #1] {{title}} " + sourceTitle},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, _ := m6Run(t, target, newIssueWorkflow(tc.option))
				run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
				bind(run, maintainer, issue)
				wantBound(t, run)

				wantDeclarations(t, run, planner)
				if created := wantOneIssueCreatedAndLinked(t, run); created.Title != tc.title {
					t.Errorf("the new Issue's title = %q, want %q", created.Title, tc.title)
				}
			})
		})
	}
}

// source-issue-stays-open (M6-Q11): in the new-Issue variant the source
// Issue stays open after the plan created the new Issue and ended the
// Attempt, and Omnigrex never closes it.
func TestSourceIssueStaysOpen(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, newIssueWorkflow(plannedLabels))
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		bind(run, maintainer, issue)
		wantBound(t, run)
		settle(run)

		wantOneIssueCreatedAndLinked(t, run)
		wantAttemptCompleted(t, mustRead(t, read))
		wantSourceIssueOpen(t, run)
	})
}

// stoppingWorkItems fails the first Save or SaveFenced once its condition
// holds, as a process that stops after a committed side effect and before
// it records it.
type stoppingWorkItems struct {
	repository.WorkItems

	mutex sync.Mutex
	when  func() bool
	stops int
}

func (items *stoppingWorkItems) arm(when func() bool) {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.when = when
}

func (items *stoppingWorkItems) stopped() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.stops
}

func (items *stoppingWorkItems) stop() bool {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	if items.stops != 0 || items.when == nil || !items.when() {
		return false
	}
	items.stops++
	return true
}

func (items *stoppingWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.stop() {
		return repository.WorkItem{}, errStopped
	}
	return items.WorkItems.Save(ctx, item)
}

func (items *stoppingWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if items.stop() {
		return repository.WorkItem{}, errStopped
	}
	return items.WorkItems.SaveFenced(ctx, item, fence)
}

// issue-create-retry-creates-one-issue (section 3.4, M6-Q10): the
// creation runs as a durable effect with bounded retries, and a retry
// after an uncertain create finds the Issue it created before instead of
// creating a second: after a refused request, after a response lost once
// GitHub created the Issue, also when a human meanwhile opened a copy of
// it with its body and marker, which is no Issue of the Omnigrex App,
// after a lost response of the back-link comment, and after a crash
// between the create and its record, once the coordinator restarts. Each
// ends with one created Issue, one back-link to it, and the Attempt
// COMPLETED.
func TestIssueCreateRetryCreatesOneIssue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fault fakegithub.Fault
		// meanwhile runs after the first Step, before the retries.
		meanwhile func(t *testing.T, run *scenario.Run, maintainer fakegithub.User)
	}{
		"a create refused before GitHub applied it": {
			fault: fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1},
		},
		"a create whose response is lost": {
			fault: fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, AfterApply: true, Times: 1},
		},
		"a create whose response is lost, with a human copy of the Issue": {
			fault: fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, AfterApply: true, Times: 1},
			meanwhile: func(t *testing.T, run *scenario.Run, maintainer fakegithub.User) {
				created := onlyCreatedIssue(t, run)
				run.OpenIssue(maintainer, created.Title, created.Body)
			},
		},
		"a back-link comment whose response is lost": {
			fault: fakegithub.Fault{Method: http.MethodPost, Path: fmt.Sprintf("%s/%d/comments", issuesPath, workItem), Actor: developerBot, Status: http.StatusBadGateway, AfterApply: true, Times: 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := m6Run(t, target, newIssueWorkflow(plannedLabels))
				hits := run.GitHub().InjectFault(tc.fault)
				run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantBound(t, run)
				if hits() != 1 {
					t.Fatalf("the injected fault failed %d calls, want one: the scenario must exercise it", hits())
				}
				if tc.meanwhile != nil {
					tc.meanwhile(t, run, maintainer)
				}
				settle(run)

				created := wantOneIssueCreatedAndLinked(t, run)
				wantMarkdownLines(t, "the new Issue's body", published(created.Body), plan)
				if tc.meanwhile != nil {
					_, copies := createdIssues(t, run)
					if len(copies) != 1 {
						t.Errorf("the human's Issues = %s, want the one copy", describedIssues(copies))
					}
					for _, copied := range copies {
						if links := backLinks(t, run, copied.Number); len(links) != 0 {
							t.Errorf("the source Issue links to the human's copy #%d: %q, want only the Developer App's Issue #%d", copied.Number, links, created.Number)
						}
					}
				}
				wantAttemptCompleted(t, mustRead(t, read))
			})
		})
	}
	t.Run("a crash between the create and its record", func(t *testing.T) {
		repositories := repositorymemory.New()
		stopping := &stoppingWorkItems{WorkItems: repositories.WorkItems}
		repositories.WorkItems = stopping
		composed := &composition{repositories: repositories}
		run, maintainer, issue := composedRun(t, composed, map[string]string{".omnigrex/workflows/x.yaml": newIssueWorkflow(plannedLabels), ".omnigrex/team/planner.md": plannerProfile})
		// The process stops at its first write once GitHub holds the new
		// Issue: after the create and before Omnigrex recorded it.
		stopping.arm(func() bool { return len(run.GitHub().Projection().Issues) > 1 })
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.AddLabel(maintainer, issue, bindingLabelX)
		if err := run.StepOthers(t.Context()); err != nil && !errors.Is(err, errStopped) {
			t.Fatal(err)
		}
		if stopping.stopped() != 1 {
			t.Fatalf("the injected stop was hit %d times, want once after the create: the scenario must exercise it", stopping.stopped())
		}
		if err := composed.restart(composed.configure); err != nil {
			t.Fatal(err)
		}
		settle(run)

		wantDeclarations(t, run, planner)
		created := wantOneIssueCreatedAndLinked(t, run)
		wantMarkdownLines(t, "the new Issue's body", published(created.Body), plan)
		item, err := composed.items.read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		wantAttemptCompleted(t, item)
		for _, effect := range item.Effects {
			if effect.State != repository.EffectDone {
				t.Errorf("effect after the restart = %+v, want DONE", effect)
			}
		}
	})
}

// binding-label-in-label-action-rejected (M6-Q10, section 3.4): Omnigrex
// cannot add a binding label itself, since events it authors are ignored,
// so a Definition that names a binding label omnigrex:workflow:<name>, in
// any case, in github_issue_create's labels or in any label action fails
// to load and is reported with the label; the same Definition without it
// loads. The label actions github_label_add and github_label_remove
// already reject every label that Omnigrex owns (internal/provider/github
// labels.go), so their cases guard that rule; github_issue_create's labels
// are the new case.
func TestBindingLabelInLabelActionRejected(t *testing.T) {
	t.Parallel()
	const binding = "omnigrex:workflow:development"
	labelAction := func(kind string) string { return outcomeIndent8 + "- " + kind + ": " + binding + "\n" }
	withOutcomeAction := func(action string) string {
		return strings.Replace(planWorkflow, "      needs_input:\n", action+"      needs_input:\n", 1)
	}
	for name, tc := range map[string]struct{ invalid, valid string }{
		"github_issue_create labels": {
			invalid: newIssueWorkflow("labels: [planned, " + binding + "]"),
			valid:   newIssueWorkflow("labels: [planned]"),
		},
		"github_issue_create labels in another case": {
			invalid: newIssueWorkflow("labels: [OMNIGREX:Workflow:Development]"),
			valid:   newIssueWorkflow("labels: [planned]"),
		},
		"github_label_add in an outcome": {
			invalid: withOutcomeAction(labelAction("github_label_add")),
			valid:   withOutcomeAction(outcomeIndent8 + "- github_label_add: planned\n"),
		},
		"github_label_remove in an outcome": {
			invalid: withOutcomeAction(labelAction("github_label_remove")),
			valid:   withOutcomeAction(outcomeIndent8 + "- github_label_remove: planned\n"),
		},
		"github_label_add in on_handoff": {
			invalid: strings.Replace(planWorkflow, "version: 1\n", "version: 1\non_handoff:\n  - github_label_add: "+binding+"\n", 1),
			valid:   strings.Replace(planWorkflow, "version: 1\n", "version: 1\non_handoff:\n  - github_label_add: planned\n", 1),
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				reportedInvalid(t, target, tc.invalid, regexp.MustCompile(`(?i)`+regexp.QuoteMeta(binding)))
				loads(t, target, tc.valid)
			})
		})
	}
}

// readTemplate reads a Workflow Definition template of this repository.
func readTemplate(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read the template %s from the repository: %v", path, err)
	}
	return string(content)
}

// new-issue-starts-development-when-human-binds (M6-Q2, Q10, Q16): with
// this repository's planning.yaml and the unchanged development.yaml, the
// planning binding runs the one planning Stage, whose plan creates the new
// Issue and ends the Attempt; nothing runs on the new Issue until a
// maintainer adds omnigrex:workflow:development to it, which starts the
// development Stage on the new Issue with the whole plan in its issue
// input. The source Issue stays open throughout (M6-Q11).
func TestNewIssueStartsDevelopmentWhenHumanBinds(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, map[string]string{
			planningTemplate:              readTemplate(t, planningTemplate),
			templateWorkflow:              readTemplate(t, templateWorkflow),
			".omnigrex/team/planner.md":   plannerProfile,
			".omnigrex/team/developer.md": developerProfile,
		})
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.AddLabel(maintainer, issue, planningBindingLabel)
		run.Step()
		wantBound(t, run)
		settle(run)

		wantDeclarations(t, run, planner)
		admissions := run.Effects().Admissions
		if len(admissions) != 1 || admissions[0].Stage != "planning" || admissions[0].Role != "PLANNER" || admissions[0].Profile != planner {
			t.Fatalf("admissions = %+v, want only the planning Turn of the planner Profile", admissions)
		}
		created := wantOneIssueCreatedAndLinked(t, run)
		wantMarkdownLines(t, "the new Issue's body", published(created.Body), plan)
		if bindings := labelsWithPrefix(created, "omnigrex:workflow:"); len(bindings) != 0 {
			t.Errorf("the new Issue carries the binding labels %q, want none", bindings)
		}
		wantAttemptCompleted(t, mustRead(t, read))
		wantSourceIssueOpen(t, run)

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Stopping to confirm the plan."))
		run.AddLabel(maintainer, created.Number, templateBindingLabel)
		run.Step()
		settle(run)

		admissions = run.Effects().Admissions
		if len(admissions) != 2 {
			t.Fatalf("admissions = %+v, want the planning Turn and then the development Turn", admissions)
		}
		development := admissions[1]
		if development.Stage != "development" || development.Role != "DEVELOPER" || development.Profile != baseline.Developer ||
			!slices.Contains(development.Inputs, scenario.IssueInput(created.Number)) {
			t.Errorf("second admission = %+v, want the development Stage of the developer Profile on the new Issue #%d", development, created.Number)
		}
		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		for _, fragment := range []string{"Link it from the README.", "## Acceptance criteria", "Planned in #1"} {
			if !strings.Contains(prompt, fragment) {
				t.Errorf("the development prompt lacks %q of the new Issue's body:\n%s", fragment, prompt)
			}
		}
		wantSourceIssueOpen(t, run)
	})
}

// issue-create-publishes-summary-without-output (M6-Q20, Q26), a scenario
// this slice adds for its clause M6-Q26: github_issue_create is not
// limited to outcomes whose kind requires an output. With
// include_agent_output on a declaration without an output, in a done
// outcome or in on_handoff after a blocked declaration, the new Issue's
// body publishes the summary, quoted as summaries are, with & and <
// escaped (M6-Q19).
func TestIssueCreatePublishesSummaryWithoutOutput(t *testing.T) {
	t.Parallel()
	const summary = "Found a follow-up: a < b & c.\nNothing else."
	reportCreates := "version: 1\n" + formerDefaultStates + `stages:
  report:
    profile: developer
    instructions: Investigate the Issue and report what it needs.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      reported:
        kind: done
        ends_attempt: true
        actions:
` + issueCreateWith(outcomeIndent8) + `      blocked:
        kind: blocked
`
	handoffCreates := strings.Replace(strings.Replace(reportCreates, issueCreateWith(outcomeIndent8), outcomeIndent8+"- github_label_add: reported\n", 1),
		"version: 1\n", "version: 1\non_handoff:\n"+issueCreateWith("  "), 1)
	for name, tc := range map[string]struct {
		definition, outcome string
	}{
		"a done outcome":           {reportCreates, "reported"},
		"on_handoff after blocked": {handoffCreates, baseline.OutcomeBlocked},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, _ := m6Run(t, target, tc.definition)
				run.Script(baseline.Developer, scriptedagent.Finish(tc.outcome, summary))
				bind(run, maintainer, issue)
				wantBound(t, run)

				wantDeclarations(t, run, baseline.Developer)
				created := wantOneIssueCreatedAndLinked(t, run)
				wantQuoted(t, "the new Issue's body", published(created.Body), "a &lt; b &amp; c.", "Nothing else.")
			})
		})
	}
}

// The created Issue's body keeps live only the mentions of the Work Item
// Issue's human participants, the source Issue's author, its assignees, and
// the Users who commented on it, and breaks every other mention and every
// team mention, code included (M6-Q19 as amended 2026-12-15).
func TestCreatedIssueMentionsOnlyTheSourceIssuesHumanParticipants(t *testing.T) {
	t.Parallel()
	const output = "Thanks @alice, @Bob and @carol.\n\nNot @octocat, @dave, or @alice/reviewers.\n\n```\n@octocat\n```"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := m6Run(t, target, newIssueWorkflow())
		bob, carol := run.User("bob", fakegithub.Read), run.User("carol", fakegithub.Write)
		run.User("dave", fakegithub.Write)
		run.Comment(bob, issue, "I would like this too.")
		run.Assign(maintainer, carol, issue)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, output))
		bind(run, maintainer, issue)
		wantBound(t, run)

		body := wantOneIssueCreatedAndLinked(t, run).Body
		for _, live := range []string{"@alice,", "@Bob ", "@carol."} {
			if !strings.Contains(body, live) {
				t.Errorf("the new Issue's body lacks the live mention %q:\n%q", live, body)
			}
		}
		for _, broken := range []string{"@\u200boctocat,", "@\u200bdave,", "@\u200balice/reviewers.", "```\n@\u200boctocat\n```"} {
			if !strings.Contains(body, broken) {
				t.Errorf("the new Issue's body lacks the broken mention %q:\n%q", broken, body)
			}
		}
	})
}

// An output within the output limit that would exceed GitHub's 65,536-byte
// body once rendered as the new Issue's body fails complete_stage with the
// reason, so the Planner shortens it in the same Turn; the shortened plan is
// published whole (M6-Q24 under github_issue_create).
func TestIssueCreateOutputTooLargeOnceRenderedRejected(t *testing.T) {
	t.Parallel()
	// Rendering breaks every mention with a zero-width space of three
	// bytes, which takes this output past GitHub's body limit.
	large, fits := strings.Repeat("@ab\n", (maxOutputBytes-1000)/4), strings.Repeat("@ab\n", 3000)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, newIssueWorkflow())
		run.Script(planner,
			declare("", "planned", planSummary, &large),
			scriptedagent.FinishWithOutput("planned", planSummary, fits))
		bind(run, maintainer, issue)
		wantBound(t, run)

		wantDeclarations(t, run, planner, regexp.MustCompile(`(?i)github|65[,.]?536|github_issue_create`))
		body := wantOneIssueCreatedAndLinked(t, run).Body
		if len(body) > maxBodyBytes {
			t.Errorf("the new Issue's body has %d bytes, more than GitHub's body limit", len(body))
		}
		if want := strings.Count(fits, "\n"); strings.Count(body, "@\u200bab") < want {
			t.Errorf("the new Issue's body holds %d of the shortened plan's %d lines, want it whole", strings.Count(body, "@\u200bab"), want)
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}
