package configurabletarget_test

// M7 slice S9 "Milestone delivery" (M7 plan section 2: M7-Q1, Q3, Q8 to
// Q10, Q17, Q20, Q30 to Q33, Q44 to Q48, Q50, Q52, Q53, Q55 to Q60, Q62,
// Q63, Q66, Q69, Q70, Q74, Q76, Q78, Q79; design sections 3.11 to 3.13;
// decision 0102). The scenarios replay this repository's own templates,
// .omnigrex/workflows/milestone.yaml and .omnigrex/workflows/slice.yaml,
// read from the repository root and never from a copy, on every target
// (memory, and postgres in the integration tier). Scripted agents play the
// Planner, the Dispatcher, ATDD, the Developer, and the two Reviewers under
// the Profile names the templates bind (planner, dispatcher, atdd,
// developer, integrity-reviewer, correctness-reviewer), and the fake GitHub
// plays GitHub. They are written from the plan before the templates exist;
// the Definition shape the scenarios cannot observe is pinned in
// internal/coordinator/definition/m7_s9_template_test.go.
//
// Expected behaviour of the templates (section 3.11 and 3.12):
//
//   - design runs the Planner on the binding; its designed outcome leaves the
//     Attempt idle (M7-Q9). /omnigrex redesign reruns it (M7-Q55).
//   - /omnigrex dispatch starts publish_plan, which publishes the plan
//     verbatim through a Side Pull Request and merges it; plan.published
//     starts the Dispatcher, whose work_item input holds the dispatch comment
//     (M7-Q9, Q55). The Dispatcher starts slices with create_work_item and
//     wakes for slice.finished, slice.asks, slice.stopped, and the built-in
//     work_item.closed of its Started Work Items (M7-Q20, Q63, Q78).
//   - Its all_resolved outcome starts main_checks on the default branch,
//     whose passed, failed, and timed_out outcomes all start acceptance on
//     the Planner, which continues the design Agent Session (M7-Q60, Q66,
//     Q76). accepted publishes the final plan through publish_final, which
//     ends the Attempt; gaps_found publishes the revision with the remaining
//     work through publish_plan and wakes the Dispatcher, whose follow-up
//     slices pin that revision (M7-Q60, Q68).
//   - A slice plans on the Planner and continues directly into atdd, which
//     opens the Change Proposal on its own Profile; development, ci, the
//     integrity and correctness reviews, and the merge follow; a conflict
//     returns to the implementing Developer Session, which re-enters at CI
//     and both reviews (M7-Q5, Q27, Q45, Q53). Its merge sends
//     slice.finished to the milestone, a waiting outcome slice.asks, and a
//     Human Handoff slice.stopped (M7-Q63).
//
// Readings of the plan these scenarios take:
//
//   - The outcome names that section 3.11 and 3.12 give are scripted by
//     name: designed, dispatched, waiting, all_resolved, accepted,
//     gaps_found, planned, approved. The names of the outcomes of kind
//     needs_human_input, blocked, and change_proposal_published are left to
//     the templates, so the scenarios read them from the template's Stage.
//   - The Dispatcher's decisions are scripted: when it starts a slice, what
//     it relays, and when it declares all_resolved. The scenarios check
//     what the templates decide: which Stage each event and command
//     starts, on which Profile and Role, with which inputs.
//   - CI on a slice's Change Proposal is a check run ci that the scripted
//     Developer reports passed right after it publishes; CI on the default
//     branch is reported by the scripted Dispatcher on the head it sees
//     before it declares all_resolved, which is the head main_checks
//     evaluates. No branch is protected, so a Side Pull Request merges once
//     it is mergeable.
//   - In milestone-delivers-three-slices a merge closes no slice, so each
//     merged slice wakes the Dispatcher once, through slice.finished
//     (newS9RunKeepingSlicesOpen); the Dispatcher counts the merged Change
//     Proposal as resolved (M7-Q69).
//   - The path of the published plan is not settled; the scenarios read the
//     one file that each Side Pull Request changes, on its branch
//     omnigrex/publish/w-<N>/<stage> (M7-Q54 as amended during S7).
//   - The Dispatcher reads the pinned plan with get_plan and the state of
//     its Started Work Items with list_work_items; a slice's Planner reads
//     the milestone plan it pinned with get_plan level 1 (M7-Q42).

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// The templates of S9 (section 3.11 and 3.12).
	milestoneTemplate = ".omnigrex/workflows/milestone.yaml"
	sliceTemplate     = ".omnigrex/workflows/slice.yaml"

	// The Agent Profiles that S9 adds besides dispatcher (section 3.13).
	atddProfile         = "atdd"
	integrityReviewer   = "integrity-reviewer"
	correctnessReviewer = "correctness-reviewer"

	// The milestone plans. The last line of each is the phrase that names
	// it (planPhrase). Plan one ends with the approved record (M7-Q62).
	s9PlanOne = "## Milestone plan\n\n" +
		"- S1: write the greeting file.\n" +
		"- S2: link the greeting from the README; it depends on S1.\n\n" +
		"## Approved record\n\n" +
		"### Q1 Language\n\nAnswer: \"English, please.\"\n\nClause: The greeting is in English.\n\n" +
		"Milestone plan one: deliver the greeting in two slices.\n"
	s9PlanTwo  = "## Milestone plan\n\nMilestone plan two: deliver the greeting in three slices.\n"
	s9GapsPlan = "## Status\n\nDelivered with gaps.\n\n## Remaining work\n\n- S3: say the greeting in the README too.\n\n" +
		"Milestone gaps: the README does not say the greeting.\n"
	s9AcceptedPlan = "## Status\n\nDelivered and accepted.\n\n## Evidence\n\nCI on main passed.\n\n" +
		"Milestone accepted: the greeting is delivered.\n"
	s9SlicePlan = "## Slice\n\nThe slice implements the decision on the greeting's language.\n\nSlice plan: write it test first.\n"

	// dispatchText is the text of the human's /omnigrex dispatch comment
	// after its command line, which reaches the Dispatcher (M7-Q9, Q55).
	dispatchText = "Start with the greeting file; the README link waits for it."
	// sliceQuestion is the question a slice's Planner asks.
	sliceQuestion = "Should the greeting be in English or in Polish?"

	// changeProposalPrefix starts the branch of every Change Proposal, and
	// s9SidePrefix the branch of every Side Pull Request of the milestone
	// #1 (M7-Q54 as amended during S7).
	changeProposalPrefix = "omnigrex/w-"
	s9SidePrefix         = "omnigrex/publish/w-1/"
)

// issueReader reads the Work Item of the Issue number. It never fails the
// test, so a scriptedagent.Hook may call it during a Turn.
type issueReader func(ctx context.Context, number int) (repository.WorkItem, error)

// issuesTarget returns the factory of a target, recording its webhook intake
// in observed, and the reader of the Work Items of the Run on it by Issue.
type issuesTarget func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, issueReader)

// issuesTargets are the targets of the S9 scenarios: memory, and postgres in
// the integration tier (m7_s9_integration_test.go).
var issuesTargets = map[string]issuesTarget{
	"memory": func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, issueReader) {
		repositories := repositorymemory.New()
		items := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
		repositories.WorkItems = items
		return configurabletarget.MemoryObserved(repositories, observed), items.readIssue
	},
}

// readIssue reads the Work Item whose Linked Issue is number.
func (items *recordedWorkItems) readIssue(ctx context.Context, number int) (repository.WorkItem, error) {
	items.mutex.Lock()
	created := slices.Concat(items.created, items.derived)
	items.mutex.Unlock()
	for _, id := range created {
		item, err := items.Get(ctx, id)
		if err != nil {
			return repository.WorkItem{}, err
		}
		if item.Issue.Number == int64(number) {
			return item, nil
		}
	}
	return repository.WorkItem{}, fmt.Errorf("the coordinator created no Work Item for #%d", number)
}

// onIssuesTargets runs test on every S9 target as a subtest named after it.
func onIssuesTargets(t *testing.T, test func(t *testing.T, target issuesTarget)) {
	t.Helper()
	names := make([]string, 0, len(issuesTargets))
	for name := range issuesTargets {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
		t.Fatalf("S9 targets = %q, want every target", names)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) { test(t, issuesTargets[name]) })
	}
}

// s9Run is a Run of the repository's milestone and slice templates, with
// the milestone Issue #1 opened by the maintainer alice.
type s9Run struct {
	*scenario.Run
	t          *testing.T
	maintainer fakegithub.User
	milestone  int
	read       issueReader
	// The templates, parsed, for the outcome names they leave open.
	milestoneDefinition, sliceDefinition definition.Definition
}

// renamedProfile is the scripted Profile base, named from, renamed to name.
func renamedProfile(base, from, name string) string {
	return strings.Replace(base, "name: "+from+"\n", "name: "+name+"\n", 1)
}

// newS9Run starts a Run of the repository's templates on target with the
// scripted Profiles the templates bind.
func newS9Run(t *testing.T, target issuesTarget) *s9Run {
	t.Helper()
	return newS9RunOf(t, target, readTemplate(t, sliceTemplate))
}

// newS9RunKeepingSlicesOpen is newS9Run with slices that stay open after their
// merge (close_on_merge: false, UI-Q30).
func newS9RunKeepingSlicesOpen(t *testing.T, target issuesTarget) *s9Run {
	t.Helper()
	return newS9RunOf(t, target, keptOpen(readTemplate(t, sliceTemplate)))
}

// newS9RunOf is newS9Run with the slice template slice.
func newS9RunOf(t *testing.T, target issuesTarget, slice string) *s9Run {
	t.Helper()
	files := map[string]string{
		milestoneTemplate: readTemplate(t, milestoneTemplate),
		sliceTemplate:     slice,
	}
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, read := target(t, intake)
	all := map[string]string{
		".omnigrex/team/planner.md":                     plannerProfile,
		".omnigrex/team/dispatcher.md":                  dispatcherProfile,
		".omnigrex/team/developer.md":                   developerProfile,
		".omnigrex/team/reviewer.md":                    reviewerProfile,
		".omnigrex/team/" + atddProfile + ".md":         renamedProfile(developerProfile, baseline.Developer, atddProfile),
		".omnigrex/team/" + integrityReviewer + ".md":   renamedProfile(reviewerProfile, baseline.Reviewer, integrityReviewer),
		".omnigrex/team/" + correctnessReviewer + ".md": renamedProfile(reviewerProfile, baseline.Reviewer, correctnessReviewer),
	}
	for path, content := range files {
		all[path] = content
	}
	parse := func(path string) definition.Definition {
		parsed, err := definition.Parse(path, []byte(files[path]))
		if err != nil {
			t.Fatalf("the template %s does not parse: %v", path, err)
		}
		return parsed
	}
	run := scenario.New(t, scenario.Config{Target: factory, Files: all})
	// A failed scenario shows how far the milestone got.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("admissions:\n  %s", strings.Join(issueAdmissions(run), "\n  "))
		}
	})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	milestone := run.OpenIssue(maintainer, "Deliver the greeting", "Deliver a friendly greeting for new contributors, in slices.")
	return &s9Run{
		Run: run, t: t, maintainer: maintainer, milestone: milestone, read: read,
		milestoneDefinition: parse(milestoneTemplate), sliceDefinition: parse(sliceTemplate),
	}
}

// outcomeOfKind is the name of the one outcome of kind of the Stage of
// parsed, which the template names.
func (run *s9Run) outcomeOfKind(parsed definition.Definition, stage, kind string) string {
	run.t.Helper()
	found, ok := parsed.Stage(stage)
	if !ok {
		run.t.Fatalf("Workflow %s has no Stage %s; Stages %q", parsed.Name(), stage, parsed.StageNames())
	}
	for _, outcome := range found.Outcomes() {
		if outcome.Kind == kind {
			return outcome.Name
		}
	}
	run.t.Fatalf("Stage %s of Workflow %s has no outcome of kind %s, which the scenario declares; outcomes %+v", stage, parsed.Name(), kind, found.Outcomes())
	return ""
}

// ask asks question and declares the needs_human_input outcome of the Stage
// of parsed. The harness asks for an outcome named needs_input or asks
// itself (configurabletarget.AsksOnFinish).
func (run *s9Run) ask(parsed definition.Definition, stage, question string) []scriptedagent.Intent {
	run.t.Helper()
	outcome := run.outcomeOfKind(parsed, stage, "needs_human_input")
	if configurabletarget.AsksOnFinish(outcome) {
		return []scriptedagent.Intent{scriptedagent.Finish(outcome, question)}
	}
	return []scriptedagent.Intent{scriptedagent.Ask("question-1", question), scriptedagent.Finish(outcome, question)}
}

// block declares the blocked outcome of the Stage of parsed.
func (run *s9Run) block(parsed definition.Definition, stage, reason string) scriptedagent.Intent {
	run.t.Helper()
	return scriptedagent.Finish(run.outcomeOfKind(parsed, stage, "blocked"), reason)
}

// publishing is a Turn of the intents that then declares the
// change_proposal_published outcome of the slice Stage.
func (run *s9Run) publishing(stage, summary string, intents ...scriptedagent.Intent) []scriptedagent.Intent {
	run.t.Helper()
	return append(intents, scriptedagent.Finish(run.outcomeOfKind(run.sliceDefinition, stage, "change_proposal_published"), summary))
}

// design binds the milestone, whose design Turn declares plan as designed,
// and runs to quiescence.
func (run *s9Run) design(plan string) {
	run.t.Helper()
	run.Script(planner, scriptedagent.FinishWithOutput("designed", "Designed the milestone.", plan))
	run.AddLabel(run.maintainer, run.milestone, milestoneLabel)
	run.Step()
	wantBound(run.t, run.Run)
	settle(run.Run)
}

// comment comments body on the Issue number as the maintainer and runs to
// quiescence.
func (run *s9Run) comment(number int, body string) {
	run.Comment(run.maintainer, number, body)
	run.Step()
	settle(run.Run)
}

// dispatch comments /omnigrex dispatch with dispatchText on the milestone.
func (run *s9Run) dispatch() { run.comment(run.milestone, "/omnigrex dispatch\n"+dispatchText) }

// passCI is a hook that reports the check run ci passed on the head of
// every open Change Proposal, as CI does once the Developer published.
func (run *s9Run) passCI() scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		for _, pull := range run.GitHub().Projection().PullRequests {
			if pull.State == "open" && strings.HasPrefix(pull.Head, changeProposalPrefix) {
				if err := run.GitHub().SetCheckRun(pull.HeadSHA, baseline.CheckName, "completed", "success"); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// conflict is a hook that makes every open Change Proposal conflict with
// its base branch.
func (run *s9Run) conflict() scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		for _, pull := range run.GitHub().Projection().PullRequests {
			if pull.State == "open" && strings.HasPrefix(pull.Head, changeProposalPrefix) {
				if err := run.GitHub().SetMergeability(pull.Number, "dirty"); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// mainChecks is a hook that reports checks on the default branch's head as
// it is during the Turn, and records that head in head.
func (run *s9Run) mainChecks(head *string, report func(server *fakegithub.Server, head string) error) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		*head = run.GitHub().DefaultBranchHead()
		return report(run.GitHub(), *head)
	})
}

// mainPassed reports every check suite and check run of head passed.
func mainPassed(server *fakegithub.Server, head string) error {
	if err := server.SetCheckRun(head, "check", "completed", "success"); err != nil {
		return err
	}
	return server.SetCheckSuite(head, "CI", "completed", "success")
}

// resolved is the Dispatcher's Turn that reads its Started Work Items,
// reports the checks of the default branch's head with report, and
// declares all_resolved, which starts main_checks.
func (run *s9Run) resolved(head *string, report func(server *fakegithub.Server, head string) error) []scriptedagent.Intent {
	return []scriptedagent.Intent{listWorkItems(), run.mainChecks(head, report), scriptedagent.Finish("all_resolved", "Every started slice is resolved.")}
}

// starting is the Dispatcher's Turn that reads the plan and its Started
// Work Items, starts the slices of creates, and declares dispatched.
func starting(creates ...scriptedagent.Intent) []scriptedagent.Intent {
	intents := []scriptedagent.Intent{getPlan(nil), listWorkItems()}
	intents = append(intents, creates...)
	return append(intents, scriptedagent.Comment("Started the slices that can start now."), scriptedagent.Finish("dispatched", dispatchedSum))
}

// relaying is the Dispatcher's Turn that relays a slice's question or stop
// on the milestone with a mention of its author and declares dispatched.
func relaying(what string) []scriptedagent.Intent {
	return []scriptedagent.Intent{listWorkItems(), scriptedagent.Comment("@alice, a slice " + what + "; please look at the slice Issue."), scriptedagent.Finish("dispatched", dispatchedSum)}
}

// s9Slice is the create_work_item call of the slice key, with depends_on.
func s9Slice(key string, dependsOn ...string) scriptedagent.Intent {
	title, body := key+": a slice of the greeting", "## "+key+"\n\nDeliver "+key+" of the milestone plan."
	if len(dependsOn) == 0 {
		return createWorkItem(key, "slice", title, body)
	}
	return createDependent(key, title, body, dependsOn...)
}

// scriptSliceAfterPlanning scripts the Turns of a slice after its planning:
// atdd opens the Change Proposal, development publishes and CI passes, the
// two Reviewers approve, and, with conflicting, the correctness Reviewer's
// approval meets a conflict, which resolve_conflict resolves before CI and
// both reviews run again.
func (run *s9Run) scriptSliceAfterPlanning(conflicting bool) {
	run.Script(atddProfile, run.publishing("atdd", "Committed the failing acceptance tests.",
		scriptedagent.OpenChangeProposal("Acceptance tests of the slice", "Adds the failing acceptance tests of the slice."),
		scriptedagent.Comment("The ATDD commit is the first commit of the Change Proposal."))...)
	run.Script(baseline.Developer, run.publishing("development", "Implemented the slice.",
		scriptedagent.PublishChanges("Implement the slice."), run.passCI())...)
	run.Script(integrityReviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The tests are those of the ATDD commit."))
	if !conflicting {
		run.Script(correctnessReviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The slice matches the approved record."))
		return
	}
	run.Script(correctnessReviewer, run.conflict(), scriptedagent.Finish(baseline.OutcomeApproved, "The slice matches the approved record."))
	run.Script(baseline.Developer, run.publishing("resolve_conflict", "Resolved the conflict with main.",
		scriptedagent.PublishChanges("Merge main in and resolve the conflict."), run.passCI())...)
	run.Script(integrityReviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The tests are still those of the ATDD commit."))
	run.Script(correctnessReviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The resolution keeps the slice correct."))
}

// pinnedPlanning is a slice Planner's Turn that reads the milestone plan it
// pinned and declares its slice plan.
func pinnedPlanning() []scriptedagent.Intent {
	return []scriptedagent.Intent{getPlan(map[string]any{"level": 1}), planned(s9SlicePlan)}
}

// startedIssue returns the number of the Started Work Item whose Issue the
// Developer App created for key.
func (run *s9Run) startedIssue(key string) int {
	run.t.Helper()
	created, _ := createdIssues(run.t, run.Run)
	for _, issue := range created {
		if strings.HasPrefix(issue.Title, key+":") {
			if !startedFrom.MatchString(published(issue.Body)) {
				run.t.Errorf("the Issue #%d of %s has no line \"Started from #1\":\n%s", issue.Number, key, issue.Body)
			}
			return issue.Number
		}
	}
	run.t.Fatalf("no Started Work Item %s among the created Issues %s; admissions %q; Omnigrex reported %q", key, describedIssues(created), issueAdmissions(run.Run), omnigrexCommentBodies(run.t, run.Run))
	return 0
}

// item reads the Work Item of the Issue number.
func (run *s9Run) item(number int) repository.WorkItem {
	run.t.Helper()
	item, err := run.read(run.t.Context(), number)
	if err != nil {
		run.t.Fatalf("read the Work Item of #%d: %v", number, err)
	}
	return item
}

// latest is the latest Attempt of the Work Item of the Issue number.
func (run *s9Run) latest(number int) repository.Attempt {
	run.t.Helper()
	item := run.item(number)
	if len(item.Attempts) == 0 {
		run.t.Fatalf("the Work Item of #%d has no Attempt", number)
	}
	return item.Attempts[len(item.Attempts)-1]
}

// wantMilestoneIdle checks that the milestone's one Attempt is ACTIVE with
// no activation active or queued: it is idle.
func (run *s9Run) wantMilestoneIdle(after string) {
	run.t.Helper()
	item := run.item(run.milestone)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
		run.t.Fatalf("milestone Attempts %s = %s, want one ACTIVE Attempt; Omnigrex reported %q", after, described(item.Attempts), omnigrexCommentBodies(run.t, run.Run))
	}
	for _, activation := range item.Attempts[0].Activations {
		if activation.Outcome == "" {
			run.t.Errorf("milestone activation %s %s = %+v %s, want every activation decided: the Attempt idle", activation.Stage, activation.ID, activation.State, after)
		}
	}
}

// wantNoHandoffs checks that no Work Item of the Issues numbers ever
// handed off to a human.
func (run *s9Run) wantNoHandoffs(numbers ...int) {
	run.t.Helper()
	for _, number := range numbers {
		for index, attempt := range run.item(number).Attempts {
			if attempt.State == repository.AttemptHumanHandoff {
				run.t.Errorf("Attempt %d of #%d handed off: %+v; want the milestone autonomous (M7-Q1)", index+1, number, attempt.Handoff)
			}
		}
	}
}

// sidePullsOf are the Side Pull Requests of the milestone's Stage stage, in
// number order.
func (run *s9Run) sidePullsOf(stage string) []fakegithub.ProjectedPullRequest {
	var pulls []fakegithub.ProjectedPullRequest
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Head == s9SidePrefix+stage {
			pulls = append(pulls, pull)
		}
	}
	return pulls
}

// wantPublished checks that the Side Pull Request pull, opened by the
// Developer App onto main, is merged and changes one file, whose content
// on the default branch after its merge is plan, verbatim (M7-Q43, Q54).
func (run *s9Run) wantPublished(label string, pull fakegithub.ProjectedPullRequest, plan string) {
	run.t.Helper()
	if pull.Author != developerBot || pull.Base != "main" || !pull.Merged {
		run.t.Errorf("%s: Side Pull Request %+v, want it opened by %s onto main and merged", label, pull, developerBot)
		return
	}
	client, token := developerClient(run.t, run.Run)
	files, err := client.ListPullRequestFiles(run.t.Context(), token, scenario.Owner, scenario.Repository, pull.Number)
	if err != nil {
		run.t.Fatal(err)
	}
	if len(files) != 1 {
		run.t.Fatalf("%s: files of the Side Pull Request #%d = %+v, want the one plan file", label, pull.Number, files)
	}
	content, err := client.FetchRepositoryFile(run.t.Context(), token, scenario.Owner, scenario.Repository, files[0].Filename, pull.HeadSHA)
	if err != nil {
		run.t.Fatal(err)
	}
	if string(content) != plan {
		run.t.Errorf("%s: %s of the Side Pull Request #%d = %q, want the plan verbatim %q", label, files[0].Filename, pull.Number, content, plan)
	}
}

// wantPlanReads checks the get_plan answers of the slice Planner: each in
// order holds the phrase of the milestone plan it should have pinned.
func (run *s9Run) wantPlanReads(want ...string) {
	run.t.Helper()
	answers := toolResults(run.Run, planner, toolGetPlan)
	if len(answers) != len(want) {
		run.t.Fatalf("get_plan calls of the slice Planners = %+v, want %d", answers, len(want))
	}
	for index, plan := range want {
		if answers[index].Status != scriptedagent.Succeeded || !strings.Contains(answers[index].Text, planPhrase(plan)) {
			run.t.Errorf("get_plan call %d of the slice Planners = %s %q, want the pinned milestone plan %q", index, answers[index].Status, answers[index].Text, planPhrase(plan))
		}
		for _, other := range []string{s9PlanOne, s9PlanTwo, s9GapsPlan} {
			if other != plan && strings.Contains(answers[index].Text, planPhrase(other)) {
				run.t.Errorf("get_plan call %d of the slice Planners holds %q, want only the pinned plan %q", index, planPhrase(other), planPhrase(plan))
			}
		}
	}
}

// wantDispatcherWokenBy checks that the admission, by index, is the
// milestone's dispatch Stage on the Dispatcher, activated by event, whose
// prompt names the sender, the Work Item of the Issue #sender, in the rendered
// event.
func (run *s9Run) wantDispatcherWokenBy(admission int, event string, sender int) {
	run.t.Helper()
	admissions := run.Effects().Admissions
	if admission >= len(admissions) {
		run.t.Fatalf("admission %d of %q does not exist", admission, issueAdmissions(run.Run))
	}
	got := admissions[admission]
	if got.Stage != "dispatch" || got.Role != "DISPATCHER" || got.Profile != dispatcher || !slices.ContainsFunc(got.Inputs, func(input scenario.Input) bool {
		return input.Kind == scenario.InputEvent && input.Event == event
	}) {
		run.t.Errorf("admission %d = %+v, want the milestone's dispatch Stage on the Dispatcher activated by %s; admissions %q", admission, got, event, issueAdmissions(run.Run))
		return
	}
	turns := 0
	for _, earlier := range admissions[:admission] {
		if earlier.Profile == dispatcher {
			turns++
		}
	}
	prompts := profilePrompts(run.Run, dispatcher)
	if turns >= len(prompts) {
		run.t.Fatalf("the Dispatcher prompts = %d, want the prompt of its Turn %d", len(prompts), turns)
	}
	if section := eventSection(prompts[turns], event); !namesWorkItemOf(run.Run, sender).MatchString(section) {
		run.t.Errorf("the Dispatcher's prompt woken by %s names no sender #%d:\n%s", event, sender, prompts[turns])
	}
}

// milestone-delivers-three-slices (M7-Q1, Q9, Q20, Q27, Q45, Q53, Q55,
// Q60, Q63, Q66, Q68, Q69; sections 3.11 and 3.12): the end-to-end
// delivery of a milestone of three slices with one question, one merge
// conflict, and one acceptance gap, where humans only bind the milestone,
// comment /omnigrex dispatch, and answer the question.
//
//   - The binding runs design on the Planner, whose designed plan, ending
//     with the approved record, leaves the milestone idle: nothing is
//     published and nothing dispatched before a human's /omnigrex dispatch
//     (M7-Q9).
//   - /omnigrex dispatch publishes the plan verbatim through a merged Side
//     Pull Request and starts the Dispatcher, whose prompt holds the
//     dispatch comment (M7-Q55). It starts S1, the slice that can start now
//     (M7-Q20).
//   - S1's Planner pins the plan and asks a question, which wakes the
//     Dispatcher with slice.asks; a human answers on S1, which continues on
//     its own: planning, atdd on its own Profile, development on the
//     Developer, CI, the integrity and the correctness review, and the
//     merge (M7-Q45, Q53, Q63). The merge wakes the Dispatcher, which starts
//     S2, depending on S1 (M7-Q20).
//   - S2's merge conflicts, and resolve_conflict on the implementing
//     Developer Session publishes the resolution, which runs CI and both
//     reviews again before the merge (M7-Q5, Q27).
//   - With every slice merged, the Dispatcher's all_resolved starts
//     main_checks, which passes, and acceptance on the Planner, in the
//     design Agent Session, finds a gap (M7-Q60, Q66). gaps_found publishes
//     its revision through publish_plan and wakes the Dispatcher, which
//     starts S3; S3 pins that revision (M7-Q68).
//   - With S3 merged, main_checks passes again and acceptance accepts:
//     publish_final publishes the accepted revision verbatim and ends the
//     milestone's Attempt. Nothing ever handed off (M7-Q1).
func TestMilestoneDeliversThreeSlices(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		// A merge closes no slice, so each merged slice wakes the Dispatcher
		// once, with slice.finished: TestMergeClosingASliceStartsOneAcceptance
		// covers the work_item.closed of a merge that closes the slice.
		run := newS9RunKeepingSlicesOpen(t, target)
		run.design(s9PlanOne)

		wantIssueAdmissions(t, run.Run, "design PLANNER #1")
		run.wantMilestoneIdle("after design")
		if pulls := run.GitHub().Projection().PullRequests; len(pulls) != 0 {
			t.Errorf("Pull Requests after design = %+v, want none before /omnigrex dispatch (M7-Q9)", pulls)
		}

		var firstMain, secondMain string
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", sliceQuestion)...)...)
		run.Script(dispatcher, relaying("asks a question")...)
		run.dispatch()

		published := run.sidePullsOf("publish_plan")
		if len(published) != 1 {
			t.Fatalf("Side Pull Requests of publish_plan = %+v, want one; admissions %q; Omnigrex reported %q", published, issueAdmissions(run.Run), omnigrexCommentBodies(t, run.Run))
		}
		run.wantPublished("the published plan", published[0], s9PlanOne)
		if prompts := profilePrompts(run.Run, dispatcher); len(prompts) == 0 || !strings.Contains(prompts[0], dispatchText) {
			t.Errorf("the Dispatcher's first prompt lacks the dispatch comment %q (M7-Q9, Q55):\n%s", dispatchText, strings.Join(prompts, "\n----\n"))
		}
		s1 := run.startedIssue("S1")
		run.wantDispatcherWokenBy(3, "slice.asks", s1)

		// The human answers on S1, and the milestone runs to its end.
		run.Script(planner, append([]scriptedagent.Intent{scriptedagent.AssessInput("The maintainer chose English.")}, pinnedPlanning()...)...)
		run.scriptSliceAfterPlanning(false)
		run.Script(dispatcher, starting(s9Slice("S2", "S1"))...)
		run.Script(planner, pinnedPlanning()...)
		run.scriptSliceAfterPlanning(true)
		run.Script(dispatcher, run.resolved(&firstMain, mainPassed)...)
		run.Script(planner, scriptedagent.FinishWithOutput("gaps_found", "The README does not say the greeting.", s9GapsPlan))
		run.Script(dispatcher, starting(s9Slice("S3"))...)
		run.Script(planner, pinnedPlanning()...)
		run.scriptSliceAfterPlanning(false)
		run.Script(dispatcher, run.resolved(&secondMain, mainPassed)...)
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		run.comment(s1, baseline.Answer)

		s2, s3 := run.startedIssue("S2"), run.startedIssue("S3")
		slice := func(number int, stages ...string) []string {
			var described []string
			for _, stage := range stages {
				role := map[string]string{"planning": "PLANNER", "atdd": "DEVELOPER", "development": "DEVELOPER", "resolve_conflict": "DEVELOPER", "integrity_review": "REVIEWER", "correctness_review": "REVIEWER"}[stage]
				described = append(described, fmt.Sprintf("%s %s #%d", stage, role, number))
			}
			return described
		}
		dispatch, acceptance := "dispatch DISPATCHER #1", "acceptance PLANNER #1"
		want := []string{"design PLANNER #1", dispatch}
		want = append(want, slice(s1, "planning")...)
		want = append(want, dispatch)
		want = append(want, slice(s1, "planning", "atdd", "development", "integrity_review", "correctness_review")...)
		want = append(want, dispatch)
		want = append(want, slice(s2, "planning", "atdd", "development", "integrity_review", "correctness_review", "resolve_conflict", "integrity_review", "correctness_review")...)
		want = append(want, dispatch, acceptance, dispatch)
		want = append(want, slice(s3, "planning", "atdd", "development", "integrity_review", "correctness_review")...)
		want = append(want, dispatch, acceptance)
		wantIssueAdmissions(t, run.Run, want...)
		for profile, stage := range map[string]string{atddProfile: "atdd", integrityReviewer: "integrity_review", correctnessReviewer: "correctness_review"} {
			for _, admission := range run.Effects().Admissions {
				if admission.Stage == stage && admission.Profile != profile {
					t.Errorf("admission %+v, want Stage %s on the Profile %s (section 3.13)", admission, stage, profile)
				}
			}
		}

		// Every slice merged through its merge Stage, S2 after a conflict
		// that its implementing Developer Session resolved (M7-Q5, Q27).
		for _, number := range []int{s1, s2, s3} {
			attempt := run.latest(number)
			if attempt.State != repository.AttemptCompleted {
				t.Errorf("the latest Attempt of the slice #%d = %+v, want COMPLETED by its merge", number, attempt.State)
			}
			want := []string{"merged"}
			if number == s2 {
				want = []string{"conflicted", "merged"}
			}
			if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, want) {
				t.Errorf("merge outcomes of the slice #%d = %q, want %q", number, outcomes, want)
			}
		}
		s2Attempt := run.latest(s2)
		development, resolution := activationsOf(s2Attempt, "development"), activationsOf(s2Attempt, "resolve_conflict")
		if len(development) != 1 || len(resolution) != 1 || resolution[0].Participant == "" || resolution[0].Participant != development[0].Participant {
			t.Errorf("S2 development %+v and resolve_conflict %+v, want resolve_conflict in the implementing Developer's Participant", development, resolution)
		}
		if atdd := activationsOf(s2Attempt, "atdd"); len(atdd) != 1 || atdd[0].Participant == development[0].Participant {
			t.Errorf("S2 atdd %+v, want an Agent Participant of its own, independent of the Developer's (M7-Q46, Q53)", atdd)
		}
		for _, pull := range run.GitHub().Projection().PullRequests {
			if strings.HasPrefix(pull.Head, changeProposalPrefix) && !pull.Merged {
				t.Errorf("Change Proposal %+v, want every slice's Change Proposal merged", pull)
			}
		}

		// The slices pinned the plan published when they started: S1 and S2
		// plan one, and S3, the follow-up, the revision with the gap (M7-Q68).
		run.wantPlanReads(s9PlanOne, s9PlanOne, s9PlanOne, s9GapsPlan)

		// acceptance ran twice on the Planner in the design Agent Session,
		// each after main_checks passed on the default branch's head that
		// the Dispatcher saw (M7-Q60, Q66).
		milestone := run.item(run.milestone)
		if len(milestone.Attempts) != 1 || milestone.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("milestone Attempts = %s, want one COMPLETED by publish_final; Omnigrex reported %q", described(milestone.Attempts), omnigrexCommentBodies(t, run.Run))
		}
		attempt := milestone.Attempts[0]
		design, accepting := activationsOf(attempt, "design"), activationsOf(attempt, "acceptance")
		if len(design) != 1 || len(accepting) != 2 {
			t.Fatalf("design activations %+v, acceptance activations %+v, want one and two", design, accepting)
		}
		for _, activation := range accepting {
			if activation.Participant == "" || activation.Participant != design[0].Participant {
				t.Errorf("acceptance Participant %q, design Participant %q, want acceptance to continue the design Agent Session (M7-Q60)", activation.Participant, design[0].Participant)
			}
		}
		if outcomes := outcomesOf(attempt, "main_checks"); !slices.Equal(outcomes, []string{"passed", "passed"}) {
			t.Errorf("main_checks outcomes = %q, want passed twice", outcomes)
		}
		for index, checks := range activationsOf(attempt, "main_checks") {
			if head := []string{firstMain, secondMain}[index]; checks.Checks == nil || checks.Checks.Head != head {
				t.Errorf("main_checks activation %d evaluated %+v, want the default branch's head %s", index, checks.Checks, head)
			}
		}
		if outcomes := outcomesOf(attempt, "acceptance"); !slices.Equal(outcomes, []string{"gaps_found", "accepted"}) {
			t.Errorf("acceptance outcomes = %q, want gaps_found, then accepted", outcomes)
		}

		// gaps_found and accepted reached main verbatim through merged Side
		// Pull Requests (M7-Q60, Q68).
		if published = run.sidePullsOf("publish_plan"); len(published) != 2 {
			t.Fatalf("Side Pull Requests of publish_plan = %+v, want the plan and the revision with the gap", published)
		}
		run.wantPublished("the revision with the gap", published[1], s9GapsPlan)
		final := run.sidePullsOf("publish_final")
		if len(final) != 1 {
			t.Fatalf("Side Pull Requests of publish_final = %+v, want one", final)
		}
		run.wantPublished("the accepted revision", final[0], s9AcceptedPlan)
		if outcomes := outcomesOf(attempt, "publish_final"); !slices.Equal(outcomes, []string{"published"}) {
			t.Errorf("publish_final outcomes = %q, want published, which ends the Attempt", outcomes)
		}
		run.wantNoHandoffs(run.milestone, s1, s2, s3)
	})
}

// slice-question-relayed-on-milestone (M7-Q4, Q63; sections 3.11 and
// 3.12): a slice's Planner asks a question; its needs_human_input outcome
// sends slice.asks, which wakes the Dispatcher on the milestone with the
// sender named in its event input, and the Dispatcher relays it on the
// milestone Issue with a mention of the milestone's author. The human
// answers on the slice Issue, which resumes the slice's own Stage, in the
// same Agent Session, and wakes no Dispatcher. When the slice then stops,
// on_handoff sends slice.stopped, which the Dispatcher relays too. The
// milestone never waits for an answer itself.
func TestSliceQuestionRelayedOnMilestone(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", sliceQuestion)...)...)
		run.Script(dispatcher, relaying("asks a question")...)
		run.dispatch()

		s1 := run.startedIssue("S1")
		wantIssueAdmissions(t, run.Run, "design PLANNER #1", "dispatch DISPATCHER #1", fmt.Sprintf("planning PLANNER #%d", s1), "dispatch DISPATCHER #1")
		run.wantDispatcherWokenBy(3, "slice.asks", s1)
		if waits := run.item(s1).Waits; len(waits) != 1 || !waits[0].Open() {
			t.Fatalf("S1 Waits = %+v, want its planning waiting for an answer", waits)
		}
		if waits := run.item(run.milestone).Waits; len(waits) != 0 {
			t.Errorf("milestone Waits = %+v, want none: humans answer on the slice Issue (M7-Q63)", waits)
		}
		if relays := omnigrexCommentsOn(t, run.Run, run.milestone); !slices.ContainsFunc(relays, func(body string) bool { return strings.Contains(body, "@alice") }) {
			t.Errorf("Omnigrex comments on the milestone = %q, want the Dispatcher's relay with a mention of its author", relays)
		}
		if questions := omnigrexCommentsOn(t, run.Run, s1); !slices.ContainsFunc(questions, func(body string) bool { return strings.Contains(body, sliceQuestion) }) {
			t.Errorf("Omnigrex comments on S1 #%d = %q, want the question asked there", s1, questions)
		}

		run.Script(planner, scriptedagent.AssessInput("The maintainer chose English."), run.block(run.sliceDefinition, "planning", "The README is missing; a human must add it."))
		run.Script(dispatcher, relaying("stopped")...)
		run.comment(s1, baseline.Answer)

		wantIssueAdmissions(t, run.Run, "design PLANNER #1", "dispatch DISPATCHER #1", fmt.Sprintf("planning PLANNER #%d", s1), "dispatch DISPATCHER #1",
			fmt.Sprintf("planning PLANNER #%d", s1), "dispatch DISPATCHER #1")
		run.wantDispatcherWokenBy(5, "slice.stopped", s1)
		planning := activationsOf(run.latest(s1), "planning")
		if len(planning) != 1 || run.latest(s1).State != repository.AttemptHumanHandoff {
			t.Errorf("S1 latest Attempt %+v with planning activations %+v, want the answered planning activation continued and then handed off", run.latest(s1).State, planning)
		}
		run.wantMilestoneIdle("after the slice stopped")
	})
}

// acceptance-gap-starts-follow-up-slice (M7-Q20, Q60, Q66, Q68; section
// 3.11): acceptance's gaps_found is a plan revision with the remaining work;
// its event starts publish_plan, which publishes the revision verbatim
// through a merged Side Pull Request, and plan.published wakes the
// Dispatcher, whose follow-up slice pins that revision, not the first plan.
func TestAcceptanceGapStartsFollowUpSlice(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		var head string
		run.Script(dispatcher, run.resolved(&head, mainPassed)...)
		run.Script(planner, scriptedagent.FinishWithOutput("gaps_found", "The README does not say the greeting.", s9GapsPlan))
		run.Script(dispatcher, starting(s9Slice("S3"))...)
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", "Stopping after reading the pinned plan."))
		run.Script(dispatcher, relaying("stopped")...)
		run.dispatch()

		s3 := run.startedIssue("S3")
		wantIssueAdmissions(t, run.Run, "design PLANNER #1", "dispatch DISPATCHER #1", "acceptance PLANNER #1", "dispatch DISPATCHER #1",
			fmt.Sprintf("planning PLANNER #%d", s3), "dispatch DISPATCHER #1")
		attempt := run.latest(run.milestone)
		if outcomes := outcomesOf(attempt, "publish_plan"); !slices.Equal(outcomes, []string{"published", "published"}) {
			t.Errorf("publish_plan outcomes = %q, want the plan, then the revision with the gap", outcomes)
		}
		dispatches := activationsOf(attempt, "dispatch")
		if len(dispatches) < 2 || dispatches[1].Trigger != "plan.published" && !strings.HasSuffix(dispatches[1].Trigger, "published") {
			t.Errorf("dispatch activations = %+v, want the second started by the published revision with the gap", dispatches)
		}
		published := run.sidePullsOf("publish_plan")
		if len(published) != 2 {
			t.Fatalf("Side Pull Requests of publish_plan = %+v, want two", published)
		}
		run.wantPublished("the plan", published[0], s9PlanOne)
		run.wantPublished("the revision with the gap", published[1], s9GapsPlan)
		run.wantPlanReads(s9GapsPlan)
		if accepting := activationsOf(attempt, "acceptance"); len(accepting) != 1 || accepting[0].Participant != activationsOf(attempt, "design")[0].Participant {
			t.Errorf("acceptance activations %+v, want one in the design Agent Session", accepting)
		}
	})
}

// redesign-keeps-started-pins (M7-Q34, Q55, Q68; section 3.11): after
// /omnigrex redesign, the new revision stays unpublished until the next
// /omnigrex dispatch, so a slice the Dispatcher starts meanwhile pins the
// published plan; the next /omnigrex dispatch publishes the new revision
// through a new Side Pull Request and wakes the Dispatcher, whose next
// slice pins it, while the earlier slices keep their pins.
func TestRedesignKeepsStartedPins(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", sliceQuestion)...)...)
		run.Script(dispatcher, relaying("asks a question")...)
		run.dispatch()
		s1 := run.startedIssue("S1")

		run.Script(planner, scriptedagent.FinishWithOutput("designed", "Redesigned the milestone.", s9PlanTwo))
		run.comment(run.milestone, "/omnigrex redesign")
		if outcomes := outcomesOf(run.latest(run.milestone), "design"); !slices.Equal(outcomes, []string{"designed", "designed"}) {
			t.Fatalf("design outcomes = %q, want /omnigrex redesign to rerun design", outcomes)
		}
		if published := run.sidePullsOf("publish_plan"); len(published) != 1 {
			t.Errorf("Side Pull Requests of publish_plan after the redesign = %+v, want only the first: the redesign publishes nothing", published)
		}

		// S1 continues on the answer, reads its pin again, and stops; the
		// Dispatcher, woken by the stop, starts S2 before the next dispatch.
		run.Script(planner, scriptedagent.AssessInput("The maintainer chose English."), getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", "Stopping to keep the slice small."))
		run.Script(dispatcher, starting(s9Slice("S2"))...)
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", "Stopping to keep the slice small."))
		run.Script(dispatcher, relaying("stopped")...)
		run.comment(s1, baseline.Answer)
		s2 := run.startedIssue("S2")

		run.Script(dispatcher, starting(s9Slice("S3"))...)
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", "Stopping to keep the slice small."))
		run.Script(dispatcher, relaying("stopped")...)
		run.dispatch()
		s3 := run.startedIssue("S3")

		published := run.sidePullsOf("publish_plan")
		if len(published) != 2 {
			t.Fatalf("Side Pull Requests of publish_plan = %+v, want the first plan and, after the second dispatch, the redesign", published)
		}
		run.wantPublished("the first plan", published[0], s9PlanOne)
		run.wantPublished("the redesign", published[1], s9PlanTwo)
		// S1 twice and S2 pin plan one; S3 pins the redesign.
		run.wantPlanReads(s9PlanOne, s9PlanOne, s9PlanOne, s9PlanTwo)
		wantIssueAdmissions(t, run.Run,
			"design PLANNER #1", "dispatch DISPATCHER #1", fmt.Sprintf("planning PLANNER #%d", s1), "dispatch DISPATCHER #1",
			"design PLANNER #1",
			fmt.Sprintf("planning PLANNER #%d", s1), "dispatch DISPATCHER #1", fmt.Sprintf("planning PLANNER #%d", s2), "dispatch DISPATCHER #1",
			"dispatch DISPATCHER #1", fmt.Sprintf("planning PLANNER #%d", s3), "dispatch DISPATCHER #1")
	})
}

// closed-slice-counts-as-resolved (M7-Q17, Q63, Q69, Q78; section 3.11): a
// slice stops, which the Dispatcher relays, and a human closes its Issue.
// The built-in work_item.closed wakes the Dispatcher although the slice is
// in Human Handoff; list_work_items shows it closed. Since S2 depends on the
// closed S1, the Dispatcher asks the milestone's author through its
// needs_human_input outcome, and the milestone waits; the answer on the
// milestone continues the Dispatcher, whose all_resolved starts main_checks
// and then acceptance, and accepted completes the milestone.
func TestClosedSliceCountsAsResolved(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", "The README is missing; a human must add it."))
		run.Script(dispatcher, relaying("stopped")...)
		run.dispatch()
		s1 := run.startedIssue("S1")
		if state := run.latest(s1).State; state != repository.AttemptHumanHandoff {
			t.Fatalf("S1 latest Attempt = %s, want HUMAN_HANDOFF", state)
		}

		run.Script(dispatcher, append([]scriptedagent.Intent{listWorkItems()}, run.ask(run.milestoneDefinition, "dispatch", "S2 depends on the closed S1; should I start it?")...)...)
		run.CloseIssue(run.maintainer, s1)
		run.Step()
		settle(run.Run)

		run.wantDispatcherWokenBy(4, definition.EventWorkItemClosed, s1)
		lists := toolResults(run.Run, dispatcher, toolListWorkItems)
		if last := lists[len(lists)-1]; last.Status != scriptedagent.Succeeded || !regexp.MustCompile(`(?i)closed`).MatchString(last.Text) {
			t.Errorf("list_work_items after the closure = %s %q, want S1 shown closed (M7-Q28, Q69)", last.Status, last.Text)
		}
		if waits := run.item(run.milestone).Waits; len(waits) != 1 || !waits[0].Open() {
			t.Fatalf("milestone Waits = %+v, want the Dispatcher waiting for its author's answer (M7-Q69)", waits)
		}

		var head string
		run.Script(dispatcher, append([]scriptedagent.Intent{scriptedagent.AssessInput("The author dropped S2.")}, run.resolved(&head, mainPassed)...)...)
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		run.comment(run.milestone, "/omnigrex answer R1\nDrop S2; the closed S1 is resolved.")

		wantIssueAdmissions(t, run.Run, "design PLANNER #1", "dispatch DISPATCHER #1", fmt.Sprintf("planning PLANNER #%d", s1), "dispatch DISPATCHER #1",
			"dispatch DISPATCHER #1", "dispatch DISPATCHER #1", "acceptance PLANNER #1")
		attempt := run.latest(run.milestone)
		if attempt.State != repository.AttemptCompleted {
			t.Errorf("milestone Attempt = %s, want COMPLETED by publish_final; Omnigrex reported %q", attempt.State, omnigrexCommentBodies(t, run.Run))
		}
		if outcomes := outcomesOf(attempt, "main_checks"); !slices.Equal(outcomes, []string{"passed"}) {
			t.Errorf("main_checks outcomes = %q, want passed", outcomes)
		}
		if final := run.sidePullsOf("publish_final"); len(final) != 1 {
			t.Errorf("Side Pull Requests of publish_final = %+v, want one", final)
		} else {
			run.wantPublished("the accepted revision", final[0], s9AcceptedPlan)
		}
		if issues := run.GitHub().Projection().Issues; !slices.ContainsFunc(issues, func(issue fakegithub.ProjectedIssue) bool { return issue.Number == s1 && issue.State == "closed" }) {
			t.Errorf("S1 #%d is not closed", s1)
		}
	})
}

// mainChecksRun binds the milestone, designs plan one, and dispatches: the
// Dispatcher starts nothing, reports the default branch's head with report,
// and declares all_resolved, so main_checks evaluates that head; then the
// Turns of after run, as their Stages start. The clock moves a minute at a
// time until main_checks has started. It returns the Run, the head, and the
// scenario time by which main_checks started, at most a minute after it.
func mainChecksRun(t *testing.T, target issuesTarget, report func(server *fakegithub.Server, head string) error, after func(run *s9Run)) (*s9Run, string, time.Time) {
	t.Helper()
	run := newS9Run(t, target)
	run.design(s9PlanOne)
	var head string
	run.Script(dispatcher, run.resolved(&head, report)...)
	after(run)
	run.Comment(run.maintainer, run.milestone, "/omnigrex dispatch\n"+dispatchText)
	run.Step()
	for range 120 {
		if len(activationsOf(run.latest(run.milestone), "main_checks")) != 0 {
			break
		}
		run.AdvanceClock(time.Minute)
		run.Step()
	}
	started := run.Now()
	if checks := activationsOf(run.latest(run.milestone), "main_checks"); len(checks) != 1 || head == "" {
		t.Fatalf("main_checks activations = %+v (the Dispatcher saw the head %q), want one: all_resolved starts main_checks; Omnigrex reported %q",
			checks, head, omnigrexCommentBodies(t, run.Run))
	}
	return run, head, started
}

// wantAcceptanceAfter checks that main_checks decided outcome on head and
// started acceptance on the Planner in the design Agent Session, whose
// prompt names main_checks, outcome, and each check of named.
func (run *s9Run) wantAcceptanceAfter(head, outcome string, named ...string) {
	run.t.Helper()
	attempt := run.latest(run.milestone)
	checks := activationsOf(attempt, "main_checks")
	if len(checks) != 1 || checks[0].Outcome != outcome || checks[0].Checks == nil || checks[0].Checks.Head != head {
		run.t.Errorf("main_checks activations = %+v, want one that decided %s on the default branch's head %s", checks, outcome, head)
	}
	accepting := activationsOf(attempt, "acceptance")
	if len(accepting) != 1 || accepting[0].Participant == "" || accepting[0].Participant != activationsOf(attempt, "design")[0].Participant {
		run.t.Fatalf("acceptance activations = %+v, want one in the design Agent Session after main_checks %s; admissions %q", accepting, outcome, issueAdmissions(run.Run))
	}
	prompts := profilePrompts(run.Run, planner)
	prompt := prompts[len(prompts)-1]
	for _, want := range append([]string{"main_checks", outcome}, named...) {
		if !strings.Contains(prompt, want) {
			run.t.Errorf("the acceptance prompt lacks %q (M7-Q66, Q76):\n%s", want, prompt)
		}
	}
}

// failed-main-checks-reach-acceptance (M7-Q60, Q66, Q75; section 3.11): a
// check run and a commit status of the default branch's head fail;
// main_checks fails and starts acceptance on the Planner, whose event input
// names the failing checks, and its gaps_found publishes the revision with
// the gaps and wakes the Dispatcher.
func TestFailedMainChecksReachAcceptance(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		failing := func(server *fakegithub.Server, head string) error {
			for _, check := range []struct{ name, conclusion string }{{"check", "success"}, {"deploy-smoke", "failure"}} {
				if err := server.SetCheckRun(head, check.name, "completed", check.conclusion); err != nil {
					return err
				}
			}
			if err := server.SetCommitStatus(head, "docs/build", "failure", ""); err != nil {
				return err
			}
			return server.SetCheckSuite(head, "CI", "completed", "failure")
		}
		run, head, _ := mainChecksRun(t, target, failing, func(run *s9Run) {
			run.Script(planner, scriptedagent.FinishWithOutput("gaps_found", "deploy-smoke and docs/build fail on main.", s9GapsPlan))
			run.Script(dispatcher, listWorkItems(), scriptedagent.Finish("waiting", wokenSum))
		})
		settle(run.Run)

		run.wantAcceptanceAfter(head, "failed", "deploy-smoke", "docs/build")
		wantIssueAdmissions(t, run.Run, "design PLANNER #1", "dispatch DISPATCHER #1", "acceptance PLANNER #1", "dispatch DISPATCHER #1")
		if published := run.sidePullsOf("publish_plan"); len(published) != 2 {
			t.Errorf("Side Pull Requests of publish_plan = %+v, want the plan and the revision with the gaps", published)
		} else {
			run.wantPublished("the revision with the gaps", published[1], s9GapsPlan)
		}
	})
}

// timed-out-main-checks-reach-acceptance (M7-Q60, Q66, Q76; section 3.11):
// a check of the default branch's head never finishes; main_checks still
// waits just before its deadline of 4h and decides timed_out after it,
// which starts acceptance on the Planner with the unfinished check named.
func TestTimedOutMainChecksReachAcceptance(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		unfinished := func(server *fakegithub.Server, head string) error {
			if err := server.SetCheckRun(head, "check", "completed", "success"); err != nil {
				return err
			}
			if err := server.SetCheckRun(head, "deploy-smoke-microsandbox", "in_progress", ""); err != nil {
				return err
			}
			return server.SetCheckSuite(head, "Deploy", "in_progress", "")
		}
		run, head, started := mainChecksRun(t, target, unfinished, func(*s9Run) {})
		checks := activationsOf(run.latest(run.milestone), "main_checks")[0].Checks
		if checks == nil || checks.Deadline.Sub(checks.Started) != 4*time.Hour {
			t.Fatalf("main_checks evaluation = %+v, want a deadline 4h after its start (M7-Q76)", checks)
		}
		run.AdvanceClock(started.Add(4*time.Hour - 3*time.Minute).Sub(run.Now()))
		run.Step()
		if accepting := activationsOf(run.latest(run.milestone), "acceptance"); len(accepting) != 0 {
			t.Fatalf("acceptance activations just before the 4h deadline = %+v, want main_checks still waiting", accepting)
		}

		run.Script(planner, scriptedagent.FinishWithOutput("gaps_found", "deploy-smoke-microsandbox did not finish on main.", s9GapsPlan))
		run.Script(dispatcher, listWorkItems(), scriptedagent.Finish("waiting", wokenSum))
		run.AdvanceClock(4 * time.Minute)
		run.Step()
		settle(run.Run)

		run.wantAcceptanceAfter(head, "timed_out", "deploy-smoke-microsandbox")
		wantIssueAdmissions(t, run.Run, "design PLANNER #1", "dispatch DISPATCHER #1", "acceptance PLANNER #1", "dispatch DISPATCHER #1")
	})
}
