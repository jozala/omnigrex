package configurabletarget_test

// V1's new scenarios (plan section 6.4): they run only on the configurable
// coordinator. Binding is the built-in label omnigrex:workflow:<name> from a
// write-or-above actor (Q9, Q16); Definitions load whole from the exact
// default-branch commit (Q7); an Attempt keeps the Definition snapshot it
// started with (Q8). The open design details these scenarios rely on are
// listed in baseline_test.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The Omnigrex mutations of a completed walking-skeleton Attempt, and of one
// rejected binding label, rendered by omnigrexMutations.
var (
	publication = []string{
		"PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 branch=\"omnigrex/w-1\"",
		"POST /repos/acme/widgets/pulls base=\"main\" head=\"omnigrex/w-1\"",
	}
	completion = "POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:completed\""
	report     = "POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\""
)

func removal(label string) string {
	return fmt.Sprintf("DELETE /repos/acme/widgets/issues/1/labels/%s labels=%q", label, label)
}

// repositoryFiles are the initial files of a new scenario: the README, the
// Agent Profiles, and the given Workflow Definitions by name.
func repositoryFiles(definitions map[string]string) map[string]string {
	files := map[string]string{
		"README.md":                   "# widgets\n",
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for name, content := range definitions {
		files[".omnigrex/workflows/"+name+".yaml"] = content
	}
	return files
}

func newRun(t *testing.T, target newTarget, definitions map[string]string) (*scenario.Run, fakegithub.User, int) {
	t.Helper()
	run := scenario.New(t, scenario.Config{Target: observedOn(t, target), Files: repositoryFiles(definitions)})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
}

func scriptProposal(run *scenario.Run, hooks ...scriptedagent.Intent) {
	intents := []scriptedagent.Intent{scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue.")}
	intents = append(intents, hooks...)
	run.Script(baseline.Developer, append(intents, scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))...)
}

// binding-by-read-only-actor-ignored: a binding label from a collaborator
// with read permission is ignored (Q9, Q16): no Attempt, no Turn, and no
// effect at all. It binds nothing, so the maintainer can bind the Issue
// afterwards.
func TestBindingByReadOnlyActorIgnored(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := newRun(t, target, map[string]string{"x": walkingSkeleton})
		reader := run.User("rob", fakegithub.Read)
		run.AddLabel(reader, issue, bindingLabelX)
		run.Step()
		wantNoOmnigrexEffect(t, run)
		wantIssue(t, run, []string{bindingLabelX}, 0)

		run.RemoveLabel(maintainer, issue, bindingLabelX)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantCompletedWalkingSkeleton(t, run)
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), completion)...)
	})
}

// Events authored by Omnigrex's own GitHub Apps are ignored as triggers
// (Q16): a binding label that the Developer App adds, the App that writes
// Issue labels, starts nothing and causes no further effect.
func TestBindingLabelByAnOmnigrexAppIgnored(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := newRun(t, target, map[string]string{"x": walkingSkeleton})
		addLabelAsApp(t, run, scenario.DeveloperApp, issue, bindingLabelX)
		run.Step()
		if calls := run.AgentCalls(); len(calls) != 0 {
			t.Errorf("agent calls = %+v, want none", calls)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 0 {
			t.Errorf("admissions = %+v, want none", admissions)
		}
		wantOmnigrexMutations(t, run, "POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:workflow:x\"")
		wantIssue(t, run, []string{bindingLabelX}, 0)

		run.RemoveLabel(maintainer, issue, bindingLabelX)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantCompletedWalkingSkeleton(t, run)
		wantOmnigrexMutations(t, run, append([]string{"POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:workflow:x\""}, append(slices.Clone(publication), completion)...)...)
	})
}

// invalid-definition-no-activation: when the Definitions of the default
// branch do not load (Q7) or name no such Workflow, a maintainer's binding
// label starts no Attempt and no Turn; it is rejected and reported. Once the
// default branch is fixed, binding again loads the new commit and works.
func TestInvalidDefinitionNoActivation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		definitions map[string]string
		fix         map[string]string
	}{
		"unknown key": {
			definitions: map[string]string{"x": strings.Replace(walkingSkeleton, "    profile: developer\n", "    profle: developer\n", 1)},
			fix:         map[string]string{"x": walkingSkeleton},
		},
		"reactivates on an omnigrex_event trigger": {
			definitions: map[string]string{"x": strings.Replace(walkingSkeleton, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        reactivates: true\n", 1)},
			fix:         map[string]string{"x": walkingSkeleton},
		},
		"Profile whose Role may not declare the outcome kind (C4)": {
			definitions: map[string]string{"x": strings.Replace(walkingSkeleton, "profile: developer", "profile: reviewer", 1)},
			fix:         map[string]string{"x": walkingSkeleton},
		},
		"missing Agent Profile": {
			definitions: map[string]string{"x": strings.Replace(walkingSkeleton, "profile: developer", "profile: implementer", 1)},
			fix:         map[string]string{"x": walkingSkeleton},
		},
		"another invalid Definition fails the whole load": {
			definitions: map[string]string{"x": walkingSkeleton, "y": "version: 1\n"},
			fix:         map[string]string{"y": walkingSkeleton},
		},
		"no such Workflow": {
			definitions: map[string]string{"y": walkingSkeleton},
			fix:         map[string]string{"x": walkingSkeleton},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := newRun(t, target, tc.definitions)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 0 {
					t.Errorf("admissions = %+v, want none", admissions)
				}
				if pulls := run.Effects().GitHub.PullRequests; len(pulls) != 0 {
					t.Errorf("Pull Requests = %+v, want none", pulls)
				}
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
				wantIssue(t, run, nil, 1)

				files := map[string]string{}
				for workflow, content := range tc.fix {
					files[".omnigrex/workflows/"+workflow+".yaml"] = content
				}
				run.CommitDefaultBranch(maintainer, files)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantCompletedWalkingSkeleton(t, run)
				wantIssue(t, run, []string{completedLabel, bindingLabelX}, 1)
				wantOmnigrexMutations(t, run, append([]string{removal(bindingLabelX), report}, append(slices.Clone(publication), completion)...)...)
			})
		})
	}
}

// conflicting-binding-labels-rejected: a Work Item bound to Workflow x that
// gets the binding label of Workflow y, while its Attempt is active and
// again after it completed, keeps its binding (Q9): each conflicting label
// is rejected and reported, never used to switch Workflows silently, and no
// Turn of Workflow y starts.
func TestConflictingBindingLabelsRejected(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := newRun(t, target, map[string]string{"x": walkingSkeleton, "y": walkingSkeleton})
		scriptProposal(run, scriptedagent.Hook(func(ctx context.Context) error {
			if err := run.GitHub().AddLabel(maintainer, issue, bindingLabelY); err != nil {
				return err
			}
			return run.StepOthers(ctx)
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantCompletedWalkingSkeleton(t, run)
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 1)
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), removal(bindingLabelY), report, completion)...)

		run.AddLabel(maintainer, issue, bindingLabelY)
		run.Step()
		wantCompletedWalkingSkeleton(t, run)
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 2)
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), removal(bindingLabelY), report, completion, removal(bindingLabelY), report)...)
	})
}

// definition-change-mid-attempt-uses-snapshot: the maintainer changes
// Workflow x on the default branch while the Developer Turn runs, renaming
// the published outcome. The Attempt keeps the snapshot it started with
// (Q8), so the Turn still completes the Stage with published and the Attempt
// reaches COMPLETED.
func TestDefinitionChangeMidAttemptUsesSnapshot(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := newRun(t, target, map[string]string{"x": walkingSkeleton})
		initial := run.GitHub().DefaultBranchHead()
		renamed := strings.Replace(walkingSkeleton, "      published:\n", "      opened:\n", 1)
		scriptProposal(run, scriptedagent.Hook(func(ctx context.Context) error {
			if _, err := run.GitHub().CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": renamed}); err != nil {
				return err
			}
			return run.StepOthers(ctx)
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if run.GitHub().DefaultBranchHead() == initial {
			t.Fatal("the default branch did not change during the Turn")
		}
		wantCompletedWalkingSkeleton(t, run)
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), completion)...)
	})
}

// wantCompletedWalkingSkeleton checks one development Turn of the developer
// Profile on the Issue that opened the Change Proposal and completed the
// Stage, with the Attempt projected COMPLETED.
func wantCompletedWalkingSkeleton(t *testing.T, run *scenario.Run) {
	t.Helper()
	effects := run.Effects()
	want := []scenario.Admission{{Profile: baseline.Developer, Role: "DEVELOPER", Stage: "development", Inputs: []scenario.Input{scenario.IssueInput(workItem)}}}
	if !slices.EqualFunc(effects.Admissions, want, func(got, want scenario.Admission) bool {
		return got.Profile == want.Profile && got.Role == want.Role && got.Stage == want.Stage && slices.Equal(got.Inputs, want.Inputs)
	}) {
		t.Errorf("admissions = %+v, want %+v", effects.Admissions, want)
	}
	wantCalls(t, run, proposalCalls...)
	pull := changeProposal(t, effects)
	if pull.Number != pullRequest || pull.State != "open" || pull.Author != developerBot || pull.Head != branch || pull.Base != "main" || len(pull.Labels) != 0 {
		t.Errorf("Change Proposal = %+v, want the Developer App's open Pull Request #%d from %s to main", pull, pullRequest, branch)
	}
	issue := projectedIssue(t, effects)
	if issue.State != "open" || !slices.Contains(issue.Labels, completedLabel) {
		t.Errorf("Issue = %+v, want it open and projected %s", issue, completedLabel)
	}
}

// wantNoOmnigrexEffect checks that nothing but humans acted: no admission,
// no agent call, and no mutation by any App.
func wantNoOmnigrexEffect(t *testing.T, run *scenario.Run) {
	t.Helper()
	effects := run.Effects()
	if len(effects.Admissions) != 0 {
		t.Errorf("admissions = %+v, want none", effects.Admissions)
	}
	if calls := run.AgentCalls(); len(calls) != 0 {
		t.Errorf("agent calls = %+v, want none", calls)
	}
	for _, mutation := range effects.Mutations {
		if strings.HasSuffix(mutation.Actor, "[bot]") {
			t.Errorf("mutation %s %s %s by an App, want none", mutation.Actor, mutation.Method, mutation.Path)
		}
	}
}

// wantIssue checks the Work Item Issue's labels and that it has exactly
// reports Omnigrex comments, all by the Developer App, and no other comment.
// The mirrored notice of a Human Handoff is one of them (UI-Q33).
func wantIssue(t *testing.T, run *scenario.Run, labels []string, reports int) {
	t.Helper()
	issue := projectedIssue(t, run.Effects())
	if !slices.Equal(issue.Labels, labels) && !(len(issue.Labels) == 0 && len(labels) == 0) {
		t.Errorf("Issue labels = %q, want %q", issue.Labels, labels)
	}
	want := slices.Repeat([]fakegithub.ProjectedComment{{Author: developerBot, Class: fakegithub.CommentOmnigrex}}, reports)
	if !slices.Equal(issue.Comments, want) && !(len(issue.Comments) == 0 && reports == 0) {
		t.Errorf("Issue comments = %+v, want %d Omnigrex reports by the Developer App", issue.Comments, reports)
	}
}

func projectedIssue(t *testing.T, effects scenario.Effects) fakegithub.ProjectedIssue {
	t.Helper()
	for _, issue := range effects.GitHub.Issues {
		if issue.Number == workItem {
			return issue
		}
	}
	t.Fatalf("no Issue #%d in %+v", workItem, effects.GitHub.Issues)
	return fakegithub.ProjectedIssue{}
}

// wantOmnigrexMutations compares the mutations of the Omnigrex Apps,
// rendered by omnigrexMutations, with want as multisets: the new scenarios
// pin which effects happen, while the baseline transcript pins the order of
// the walking skeleton's own effects. Repository label provisioning is
// presentation and not compared (DIVERGENCES entry 12).
func wantOmnigrexMutations(t *testing.T, run *scenario.Run, want ...string) {
	t.Helper()
	got := omnigrexMutations(run.Effects())
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("Omnigrex App mutations:\n  %s\nwant, in any order:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// omnigrexMutations renders each mutation of an Omnigrex App as its method,
// path, and details without commit SHAs, except repository label creation.
func omnigrexMutations(effects scenario.Effects) []string {
	var rendered []string
	for _, mutation := range effects.Mutations {
		if mutation.Actor != developerBot && mutation.Actor != scenario.ReviewerApp+"[bot]" {
			continue
		}
		if mutation.Method == "POST" && mutation.Path == "/repos/acme/widgets/labels" {
			continue
		}
		line := mutation.Method + " " + mutation.Path
		for _, key := range slices.Sorted(maps.Keys(mutation.Details)) {
			if key == "after" || key == "before" || key == "head_sha" {
				continue
			}
			line += " " + key + "=" + strconv.Quote(mutation.Details[key])
		}
		rendered = append(rendered, line)
	}
	return rendered
}

// addLabelAsApp adds label to the Issue number as the bot of the installed
// App slug, through the fake's REST API with an installation token.
func addLabelAsApp(t *testing.T, run *scenario.Run, slug string, number int, label string) {
	t.Helper()
	client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
	if err != nil {
		t.Fatal(err)
	}
	app, found := run.GitHub().App(slug)
	if !found {
		t.Fatalf("no App %s", slug)
	}
	token, err := client.CreateInstallationToken(t.Context(), run.GitHub().AppJWT(slug), app.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.AddIssueLabels(t.Context(), token.Token, scenario.Owner, scenario.Repository, number, []string{label}); err != nil {
		t.Fatal(err)
	}
}

// labelsOf returns the label a labeled or unlabeled delivery names.
func labelsOf(t *testing.T, delivery fakegithub.Delivery) []string {
	t.Helper()
	var payload struct {
		Label struct {
			Name string `json:"name"`
		} `json:"label"`
	}
	if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
		t.Fatalf("decode delivery %s: %v", delivery.ID, err)
	}
	return []string{payload.Label.Name}
}
