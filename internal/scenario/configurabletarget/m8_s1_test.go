package configurabletarget_test

// M8 slice S1 "Work Items of their own" (M8 plan sections 2.1 and 4.1;
// design record UI-Q1, Q2, Q3, Q5, Q15, Q18, Q24, Q27, Q32, Q50; decision
// 0106). The scenarios run on every target (memory, and postgres in the
// integration tier). They are written from the plan and the record before
// the implementation.
//
// Expected behaviour of the targets:
//
//   - An Issue that a binding label brings to Omnigrex becomes a Work Item
//     that Omnigrex owns. It is referred to as W-<n>, from one sequence per
//     installation that starts at 1, is shared by its repositories, and says
//     nothing about Issue numbers (UI-Q2).
//   - It belongs to exactly one repository (UI-Q3) and stores its title and
//     description as revisions with author and time (UI-Q5). The author is
//     the person who wrote the Issue, with a kind, a name, and an external
//     ID (UI-Q18), not the one who added the label.
//   - Its Linked Issue belongs to no other Work Item, and it has no other
//     Linked Issue (UI-Q15, Q27).
//   - Its branch is omnigrex/w-<n>, and those of its Side Pull Requests are
//     omnigrex/publish/w-<n>/<stage>. The placeholders {work_item} and
//     {source_work_item} render as w-<n> in paths and messages (UI-Q32).
//   - Its pull requests name it as W-<n>. The Change Proposal's closes the
//     Linked Issue, as today; the Side Pull Request's closes nothing
//     (UI-Q50, M7-Q54).
//
// Every Issue has another number than its Work Item: Issues that Omnigrex is
// not asked to work on take the low numbers and become no Work Items. Each
// scenario creates Work Items one at a time and without a failure, so their
// numbers follow each other; where a scenario repeats an intake, it only
// wants a later number, because the record promises no sequence without gaps.
//
// What Omnigrex stores is read through configurabletarget.NativeWorkItems
// alone.

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"testing"
	"time"

	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// nativeReader reads the Work Items that Omnigrex stores for the Run.
type nativeReader func(context.Context) ([]configurabletarget.NativeWorkItem, error)

// nativeTarget returns the factory of a target, recording its webhook intake
// in observed, and the reader of its stored Work Items.
type nativeTarget func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, nativeReader)

// nativeTargets are the targets of the M8 S1 scenarios: memory, and postgres
// in the integration tier (m8_s1_integration_test.go).
var nativeTargets = map[string]nativeTarget{
	"memory": func(_ *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, nativeReader) {
		repositories := repositorymemory.New()
		return configurabletarget.MemoryObserved(repositories, observed), func(ctx context.Context) ([]configurabletarget.NativeWorkItem, error) {
			return configurabletarget.NativeWorkItems(ctx, repositories)
		}
	},
}

// onNativeTargets runs test on every target as a subtest named after it.
func onNativeTargets(t *testing.T, test func(t *testing.T, target nativeTarget)) {
	t.Helper()
	names := slices.Sorted(maps.Keys(nativeTargets))
	if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
		t.Fatalf("M8 S1 targets = %q, want every target", names)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) { test(t, nativeTargets[name]) })
	}
}

// gadgets is the second repository of the installation.
const gadgets = "gadgets"

// nativeWorkflow is one Developer Stage that publishes the Change Proposal,
// or stops for a human.
const nativeWorkflow = `version: 1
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
        ends_attempt: true
      blocked:
        kind: blocked
`

// nativeRun is a Run whose Issues are opened by the maintainer alice and
// bound by the maintainer bob.
type nativeRun struct {
	*scenario.Run
	t          *testing.T
	alice, bob fakegithub.User
	files      map[string]string
	stored     nativeReader
}

// newNativeRun starts a Run of files on target with the default Profiles. When
// the test ends it fails for every delivery that failed permanently.
func newNativeRun(t *testing.T, target nativeTarget, files map[string]string) *nativeRun {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, stored := target(t, intake)
	all := map[string]string{".omnigrex/team/developer.md": developerProfile, ".omnigrex/team/reviewer.md": reviewerProfile}
	maps.Copy(all, files)
	run := scenario.New(t, scenario.Config{Target: factory, Files: all})
	return &nativeRun{
		Run: run, t: t, files: all, stored: stored,
		alice: run.User(baseline.Maintainer, fakegithub.Write), bob: run.User("bob", fakegithub.Write),
	}
}

// openIssueAfter opens count Issues in github that nobody asks Omnigrex to
// work on, and then the Issue title with body, and returns its number.
func (run *nativeRun) openIssueAfter(github *fakegithub.Server, count int, title, body string) int {
	run.t.Helper()
	for index := range count {
		if _, err := github.CreateIssue(run.alice, fmt.Sprintf("Idea %d", index+1), "Not for Omnigrex."); err != nil {
			run.t.Fatal(err)
		}
	}
	number, err := github.CreateIssue(run.alice, title, body)
	if err != nil {
		run.t.Fatal(err)
	}
	return number
}

// develop scripts one Developer Turn that opens the Change Proposal title,
// binds the Issue number of github to nativeWorkflow, and runs to quiescence.
func (run *nativeRun) develop(github *fakegithub.Server, number int, title string) {
	run.t.Helper()
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal(title, "Implements what was asked."),
		scriptedagent.Finish(baseline.OutcomePublished, "Implemented it."))
	run.bind(github, number, bindingLabelX)
}

// bind adds the binding label to the Issue number of github as bob and runs
// to quiescence. It stops the test unless the label started a Turn.
func (run *nativeRun) bind(github *fakegithub.Server, number int, label string) {
	run.t.Helper()
	before := len(run.Effects().Admissions)
	if err := github.AddLabel(run.bob, number, label); err != nil {
		run.t.Fatal(err)
	}
	run.Step()
	if len(run.Effects().Admissions) == before {
		run.t.Fatalf("the label %s on #%d started no Turn", label, number)
	}
}

// pullRequestsOf are the Pull Requests of the repository name, whose fake is
// github, with their texts.
func (run *nativeRun) pullRequestsOf(github *fakegithub.Server, name string) []githubapi.PullRequest {
	run.t.Helper()
	client, token := developerClient(run.t, run.Run)
	var pulls []githubapi.PullRequest
	for _, projected := range github.Projection().PullRequests {
		pull, err := client.GetPullRequest(run.t.Context(), token, scenario.Owner, name, projected.Number)
		if err != nil {
			run.t.Fatal(err)
		}
		pulls = append(pulls, pull)
	}
	return pulls
}

// omnigrexBranches are the branches of github that an Omnigrex App pushed,
// in name order.
func omnigrexBranches(github *fakegithub.Server) []string {
	branches := map[string]bool{}
	for _, mutation := range github.Mutations() {
		if mutation.Method == "PUSH" && omnigrexApp.MatchString(mutation.Actor) {
			branches[mutation.Details["branch"]] = true
		}
	}
	return slices.Sorted(maps.Keys(branches))
}

// describedPulls are the heads and titles of pulls for a failure message.
func describedPulls(pulls []githubapi.PullRequest) []string {
	described := make([]string, 0, len(pulls))
	for _, pull := range pulls {
		described = append(described, fmt.Sprintf("#%d %q from %s", pull.Number, pull.Title, pull.Head.Ref))
	}
	return described
}

// closing matches a reference that closes an Issue when its Pull Request is
// merged.
var closing = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?\s+#(\d+)`)

// wantNamed checks that pull names the Work Item reference, such as W-1, and
// closes exactly the Issues closes.
func wantNamed(t *testing.T, pull githubapi.PullRequest, reference string, closes ...int) {
	t.Helper()
	text := pull.Title + "\n\n" + pull.Body
	if !regexp.MustCompile(`\b` + regexp.QuoteMeta(reference) + `\b`).MatchString(text) {
		t.Errorf("Pull Request #%d does not name its Work Item %s:\n%s", pull.Number, reference, text)
	}
	closed := []int{}
	for _, match := range closing.FindAllStringSubmatch(text, -1) {
		number, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatal(err)
		}
		closed = append(closed, number)
	}
	if !slices.Equal(closed, append([]int{}, closes...)) {
		t.Errorf("Pull Request #%d closes the Issues %v, want %v:\n%s", pull.Number, closed, closes, text)
	}
}

// storedWorkItems are the Work Items that Omnigrex stores.
func (run *nativeRun) storedWorkItems() []configurabletarget.NativeWorkItem {
	run.t.Helper()
	items, err := run.stored(run.t.Context())
	if err != nil {
		run.t.Fatalf("read the stored Work Items: %v", err)
	}
	return items
}

// issue-becomes-native-work-item (UI-Q2, Q3, Q5, Q18): binding an Issue
// creates the Work Item W-1 in the Issue's repository, with the Issue as its
// Linked Issue. Its title and description each have one revision, the
// Issue's text unchanged, by whoever opened the Issue, although bob added
// the label. The person's kind tells a GitHub user from a bot. The Issues
// that nobody bound become no Work Items.
func TestIssueBecomesNativeWorkItem(t *testing.T) {
	t.Parallel()
	const (
		title       = "Add a *greeting*"
		description = "Greet new contributors.\n\n- [ ] `greeting.txt` says \"Grüße\"\n- [ ] mention @bob\n"
	)
	for name, tc := range map[string]struct {
		// open opens the Issue and returns its number.
		open   func(run *nativeRun) (int, error)
		author configurabletarget.PersonKind
	}{
		"opened by a human": {
			open: func(run *nativeRun) (int, error) {
				return run.GitHub().CreateIssue(run.alice, title, description)
			},
			author: configurabletarget.PersonGitHubUser,
		},
		"opened by another App": {
			open: func(run *nativeRun) (int, error) {
				return run.GitHub().BotIssue(scenario.ThirdPartyApp, title, description)
			},
			author: configurabletarget.PersonBot,
		},
	} {
		t.Run("issue-becomes-native-work-item "+name, func(t *testing.T) {
			onNativeTargets(t, func(t *testing.T, target nativeTarget) {
				run := newNativeRun(t, target, workflowFile(nativeWorkflow))
				run.openIssueAfter(run.GitHub(), 1, "Another idea", "Not for Omnigrex either.")
				number, err := tc.open(run)
				if err != nil {
					t.Fatal(err)
				}
				client, token := developerClient(t, run.Run)
				issue, err := client.GetIssue(t.Context(), token, scenario.Owner, scenario.Repository, number)
				if err != nil {
					t.Fatal(err)
				}
				run.develop(run.GitHub(), number, "Add the greeting")

				if pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository); len(pulls) != 1 {
					t.Errorf("Pull Requests = %q, want the one Change Proposal", describedPulls(pulls))
				} else {
					wantNamed(t, pulls[0], "W-1", number)
				}

				items := run.storedWorkItems()
				if len(items) != 1 {
					t.Fatalf("stored Work Items = %+v, want exactly the one of the bound Issue #%d", items, number)
				}
				item := items[0]
				if item.Reference != "W-1" || item.Repository != scenario.Owner+"/"+scenario.Repository || item.LinkedIssue != number {
					t.Errorf("Work Item = %s in %s with Linked Issue #%d, want W-1 in %s/%s with #%d",
						item.Reference, item.Repository, item.LinkedIssue, scenario.Owner, scenario.Repository, number)
				}
				author := configurabletarget.Person{Kind: tc.author, Name: issue.User.Login, ExternalID: strconv.FormatInt(issue.User.ID, 10)}
				wantFirstRevision(t, run, "title", item.Titles, title, author, issue.CreatedAt)
				wantFirstRevision(t, run, "description", item.Descriptions, description, author, issue.CreatedAt)
			})
		})
	}
}

// wantFirstRevision checks that revisions of what are the one that intake
// writes: text by author, at a time from the opening of the Issue until now,
// since the plan does not say whether it is the Issue's time or intake's.
func wantFirstRevision(t *testing.T, run *nativeRun, what string, revisions []configurabletarget.Revision, text string, author configurabletarget.Person, opened time.Time) {
	t.Helper()
	if len(revisions) != 1 {
		t.Errorf("revisions of the %s = %+v, want exactly the first", what, revisions)
		return
	}
	first := revisions[0]
	if first.Text != text {
		t.Errorf("%s = %q, want the Issue's unchanged %q", what, first.Text, text)
	}
	if first.Author != author {
		t.Errorf("author of the %s = %+v, want %+v, who opened the Issue", what, first.Author, author)
	}
	// The PostgreSQL target runs on the real time, the memory target on the
	// scenario's. A minute of slack covers a database clock that differs from
	// this host's.
	now := run.Now()
	if run.ShiftsStoredTimes() {
		now = time.Now()
	}
	if first.At.Before(opened.Add(-time.Minute)) || first.At.After(now.Add(time.Minute)) {
		t.Errorf("time of the %s = %s, want one from the Issue's opening %s until now %s", what, first.At, opened, now)
	}
}

// issue-belongs-to-one-work-item (UI-Q15, Q27, Q2): the Developer publishes
// changes for an Issue and stops. The Issue is closed, reopened, and bound
// again: it still belongs to the same Work Item W-1, whose one branch the
// second Attempt continues. The Issue with the same number in another
// repository is another Issue, so it gets a Work Item of its own, with a
// later number. No Work Item shares its Linked Issue with another.
func TestIssueBelongsToOneWorkItem(t *testing.T) {
	t.Parallel()
	t.Run("issue-belongs-to-one-work-item", func(t *testing.T) {
		onNativeTargets(t, func(t *testing.T, target nativeTarget) {
			run := newNativeRun(t, target, workflowFile(nativeWorkflow))
			other := run.AddRepository(gadgets, run.files)
			number := run.openIssueAfter(run.GitHub(), 2, "Add a greeting", "Greet new contributors.")
			if same := run.openIssueAfter(other, 2, "Add a gadget", "Ship the first gadget."); same != number {
				t.Fatalf("the Issues are #%d and #%d, want one number in both repositories", number, same)
			}

			run.Script(baseline.Developer, scriptedagent.PublishChanges("Start the greeting"), scriptedagent.Finish(baseline.OutcomeBlocked, "The wording needs a decision."))
			run.bind(run.GitHub(), number, bindingLabelX)
			settle(run.Run)
			run.CloseIssue(run.alice, number)
			run.Step()
			run.ReopenIssue(run.alice, number)
			run.Step()
			run.RemoveLabel(run.bob, number, bindingLabelX)
			run.Step()
			run.develop(run.GitHub(), number, "Add the greeting")
			settle(run.Run)

			if branches, want := omnigrexBranches(run.GitHub()), []string{"omnigrex/w-1"}; !slices.Equal(branches, want) {
				t.Errorf("Omnigrex pushed the branches %q for the Issue #%d, want its one Work Item's %q", branches, number, want)
			}
			if pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository); len(pulls) != 1 || pulls[0].Head.Ref != "omnigrex/w-1" {
				t.Errorf("Pull Requests = %q, want one from omnigrex/w-1", describedPulls(pulls))
			}

			run.develop(other, number, "Add the gadget")
			settle(run.Run)
			later := regexp.MustCompile(`^omnigrex/w-([2-9]|[1-9][0-9]+)$`)
			if branches := omnigrexBranches(other); len(branches) != 1 || !later.MatchString(branches[0]) {
				t.Errorf("Omnigrex pushed the branches %q for the Issue #%d of %s, want one of a Work Item after W-1", branches, number, gadgets)
			}

			var linked []string
			references := map[string]bool{}
			for _, item := range run.storedWorkItems() {
				linked = append(linked, fmt.Sprintf("%s#%d", item.Repository, item.LinkedIssue))
				references[item.Reference] = true
			}
			want := []string{fmt.Sprintf("acme/widgets#%d", number), fmt.Sprintf("acme/gadgets#%d", number)}
			if !slices.Equal(linked, want) || len(references) != len(want) {
				t.Errorf("stored Work Items %v have the Linked Issues %q, want one Work Item for each of %q", slices.Sorted(maps.Keys(references)), linked, want)
			}
		})
	})
}

// branch-carries-work-item-reference (UI-Q2, Q32, Q50): three Issues of two
// repositories become W-1, W-2, and W-3, in the order they were bound, so
// the repositories share the sequence. Each Change Proposal comes from the
// branch of its Work Item, omnigrex/w-<n>, names the Work Item, and closes
// its Linked Issue. No branch carries an Issue number.
func TestBranchCarriesWorkItemReference(t *testing.T) {
	t.Parallel()
	t.Run("branch-carries-work-item-reference", func(t *testing.T) {
		onNativeTargets(t, func(t *testing.T, target nativeTarget) {
			run := newNativeRun(t, target, workflowFile(nativeWorkflow))
			widgets, other := run.GitHub(), run.AddRepository(gadgets, run.files)
			greeting := run.openIssueAfter(widgets, 3, "Add a greeting", "Greet new contributors.")
			farewell := run.openIssueAfter(widgets, 0, "Add a farewell", "Say goodbye.")
			gadget := run.openIssueAfter(other, 6, "Add a gadget", "Ship the first gadget.")

			run.develop(widgets, greeting, "Add the greeting")
			run.develop(other, gadget, "Add the gadget")
			run.develop(widgets, farewell, "Add the farewell")

			for _, repository := range []struct {
				name     string
				github   *fakegithub.Server
				branches []string
				// workItems are the reference and the Linked Issue of the
				// Work Item of each Change Proposal, in order.
				workItems []string
				issues    []int
			}{
				{scenario.Repository, widgets, []string{"omnigrex/w-1", "omnigrex/w-3"}, []string{"W-1", "W-3"}, []int{greeting, farewell}},
				{gadgets, other, []string{"omnigrex/w-2"}, []string{"W-2"}, []int{gadget}},
			} {
				if branches := omnigrexBranches(repository.github); !slices.Equal(branches, repository.branches) {
					t.Errorf("Omnigrex pushed the branches %q to %s, want %q", branches, repository.name, repository.branches)
				}
				pulls := run.pullRequestsOf(repository.github, repository.name)
				if len(pulls) != len(repository.branches) {
					t.Errorf("Pull Requests of %s = %q, want one from each of %q", repository.name, describedPulls(pulls), repository.branches)
					continue
				}
				for index, pull := range pulls {
					if pull.Head.Ref != repository.branches[index] {
						t.Errorf("Pull Request #%d of %s comes from %s, want %s", pull.Number, repository.name, pull.Head.Ref, repository.branches[index])
					}
					wantNamed(t, pull, repository.workItems[index], repository.issues[index])
				}
			}
		})
	})
}

// publishingMilestone plans, publishes its plan, and then dispatches.
const publishingMilestone = `version: 1
stages:
  planning:
    profile: planner
    instructions: Investigate the milestone and write its plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - omnigrex_event: plan.ready
  publish_plan:
    kind: repository_publish
    document: plan
    path: docs/plans/{work_item}/plan.md
    message: "Add revision {revision} of the plan for {work_item}"
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        actions:
          - omnigrex_event: plan.published
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items of the published plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: plan.published
    outcomes:
      dispatched:
        kind: done
        ends_attempt: true
`

// publishingSlice is started by the milestone: its Developer looks at the
// work, and then it publishes the milestone's plan, which it pinned, under
// the names of both Work Items.
const publishingSlice = `version: 1
started_by:
  - workflow: milestone
    max_per_source: 5
stages:
  implement:
    profile: developer
    instructions: Look at the slice.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      implemented:
        kind: done
        actions:
          - omnigrex_event: slice.ready
  publish_pin:
    kind: repository_publish
    document: pinned_plan
    path: docs/plans/{source_work_item}/{work_item}.md
    message: "Publish the plan of {source_work_item} for {work_item}"
    triggers:
      - omnigrex_event: slice.ready
    outcomes:
      published:
        ends_attempt: true
`

// publish-path-carries-work-item-reference (UI-Q32, Q2): the milestone W-1
// publishes its plan from omnigrex/publish/w-1/publish_plan, and the slice
// W-2 that it starts publishes the pinned plan from
// omnigrex/publish/w-2/publish_pin. {work_item} and {source_work_item} render
// as w-1 and w-2 in the path of the file, in the commit message, and in the
// title. Each Side Pull Request names its Work Item and closes no Issue.
func TestPublishPathCarriesWorkItemReference(t *testing.T) {
	t.Parallel()
	t.Run("publish-path-carries-work-item-reference", func(t *testing.T) {
		onNativeTargets(t, func(t *testing.T, target nativeTarget) {
			run := newNativeRun(t, target, map[string]string{
				".omnigrex/team/planner.md":          plannerProfile,
				".omnigrex/team/dispatcher.md":       dispatcherProfile,
				".omnigrex/workflows/milestone.yaml": publishingMilestone,
				".omnigrex/workflows/slice.yaml":     publishingSlice,
			})
			milestone := run.openIssueAfter(run.GitHub(), 4, "Deliver the greeting", "Deliver it in slices.")
			run.Script(planner, planned(milestonePlanOne))
			run.Script(dispatcher, createWorkItem("S1", "slice", sliceTitle, "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Looked at the slice."))
			run.AddLabel(run.bob, milestone, milestoneLabel)
			run.Step()
			settle(run.Run)

			published := []struct {
				branch, path, reference string
				message                 *regexp.Regexp
			}{
				{"omnigrex/publish/w-1/publish_plan", "docs/plans/w-1/plan.md", "W-1", regexp.MustCompile(`^Add revision P?1 of the plan for w-1$`)},
				{"omnigrex/publish/w-2/publish_pin", "docs/plans/w-1/w-2.md", "W-2", regexp.MustCompile(`^Publish the plan of w-1 for w-2$`)},
			}
			pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
			if len(pulls) != len(published) {
				t.Fatalf("Pull Requests = %q, want one Side Pull Request of the milestone and one of the slice; Omnigrex reported %q",
					describedPulls(pulls), omnigrexCommentsOn(t, run.Run, milestone))
			}
			for index, want := range published {
				pull := pulls[index]
				if pull.Head.Ref != want.branch {
					t.Errorf("Side Pull Request #%d comes from %s, want %s", pull.Number, pull.Head.Ref, want.branch)
				}
				if !want.message.MatchString(pull.Title) {
					t.Errorf("title of the Side Pull Request #%d = %q, want one matching %s", pull.Number, pull.Title, want.message)
				}
				wantCommitMessage(t, run.Run, pull.Head.SHA, want.message)
				wantNamed(t, pull, want.reference)
				if got := fileAt(t, run.Run, pull.Head.SHA, want.path); got != milestonePlanOne {
					t.Errorf("%s = %q, want the milestone's plan %q", want.path, got, milestonePlanOne)
				}
			}
		})
	})
}
