package definition_test

// M7 slice S9 "Milestone delivery" (M7 plan section 2: M7-Q1, Q9, Q20, Q23,
// Q36, Q45 to Q47, Q50, Q53, Q55, Q57 to Q60, Q62, Q63, Q66, Q69, Q70, Q75,
// Q76, Q78; design sections 3.11 to 3.13; decision 0102): the milestone and
// slice templates are this repository's Workflow Definitions
// .omnigrex/workflows/milestone.yaml and .omnigrex/workflows/slice.yaml,
// which run the repository's Agent Profiles planner, developer, and the four
// that S9 adds: dispatcher, atdd, integrity-reviewer, and
// correctness-reviewer. These tests pin the shape the clauses settle, which
// the scenarios of internal/scenario/configurabletarget/m7_s9_test.go
// cannot observe; the scenarios replay the templates. They are written from
// the plan before the templates exist.
//
// Readings of the plan these tests take:
//
//   - Stage names, the outcome names that section 3.11 gives (designed,
//     dispatched, waiting, all_resolved, accepted, gaps_found), the slice
//     outcome planned and the event plan.ready (M7-Q45), the events
//     slice.finished, slice.asks, and slice.stopped (M7-Q63), and the
//     built-in work_item.closed (M7-Q78) are the plan's. The names of the
//     other events that chain the Stages are left to the templates, so the
//     tests follow an outcome's omnigrex_event to the Stage it activates.
//   - A needs_human_input outcome or a blocked outcome is not required of
//     every agent Stage; the slice must have at least one needs_human_input
//     outcome, and each one sends slice.asks to the source (M7-Q63).
//   - The design Stage's instructions are checked only for the words the
//     clause uses, "approved record" and "verbatim" (M7-Q62), and the
//     Dispatcher Profile's instructions only for the limit 4 (M7-Q70).
//   - The whole repository configuration loads through the Loader, which
//     checks the from: started subscriptions across the Definitions, the
//     Profiles the Stages bind, and that each Profile's Role may declare its
//     Stages' outcome kinds (M7-Q49, Q67).

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
)

const (
	milestoneTemplatePath = ".omnigrex/workflows/milestone.yaml"
	sliceTemplatePath     = ".omnigrex/workflows/slice.yaml"
)

// s9Template parses the template at path, relative to the repository root,
// with the strict validator.
func s9Template(t *testing.T, path string) definition.Definition {
	t.Helper()
	parsed, err := definition.Parse(path, repositoryFile(t, path))
	if err != nil {
		t.Fatalf("the strict validator rejects the template %s: %v", path, err)
	}
	return parsed
}

// s9Stage returns the Stage name of parsed, of kind, bound to profile when
// kind is agent.
func s9Stage(t *testing.T, parsed definition.Definition, name, kind, profile string) definition.Stage {
	t.Helper()
	stage, found := parsed.Stage(name)
	if !found {
		t.Fatalf("Workflow %s has no Stage %s; Stages %q", parsed.Name(), name, parsed.StageNames())
	}
	if stage.Kind() != kind || stage.Profile() != profile {
		t.Errorf("Stage %s is of kind %q with Profile %q, want kind %q with Profile %q", name, stage.Kind(), stage.Profile(), kind, profile)
	}
	return stage
}

// s9Outcome returns the outcome name of stage, wanting it of kind ("" for a
// Stage whose outcomes the coordinator decides).
func s9Outcome(t *testing.T, stage definition.Stage, name, kind string) definition.Outcome {
	t.Helper()
	for _, outcome := range stage.Outcomes() {
		if outcome.Name == name {
			if outcome.Kind != kind {
				t.Errorf("Stage %s outcome %s is of kind %q, want %q", stage.Name(), name, outcome.Kind, kind)
			}
			return outcome
		}
	}
	t.Fatalf("Stage %s has no outcome %s; outcomes %+v", stage.Name(), name, stage.Outcomes())
	return definition.Outcome{}
}

// s9OutcomesOfKind returns the names of the outcomes of stage of kind.
func s9OutcomesOfKind(stage definition.Stage, kind string) []string {
	var names []string
	for _, outcome := range stage.Outcomes() {
		if outcome.Kind == kind {
			names = append(names, outcome.Name)
		}
	}
	return names
}

// s9Emitted returns the events that the actions emit within their own Work
// Item.
func s9Emitted(actions []definition.Action) []string {
	var events []string
	for _, action := range actions {
		if action.Kind == "omnigrex_event" && !action.ToSource {
			events = append(events, action.Value)
		}
	}
	return events
}

// s9SentToSource reports whether the actions send event to the Source Work
// Item.
func s9SentToSource(actions []definition.Action, event string) bool {
	return slices.ContainsFunc(actions, func(action definition.Action) bool {
		return action.Kind == "omnigrex_event" && action.ToSource && action.Value == event
	})
}

// s9Leads checks that the outcome of stage emits exactly one event within
// its Work Item and that this event activates the Stage next.
func s9Leads(t *testing.T, parsed definition.Definition, stage definition.Stage, outcome, next string) {
	t.Helper()
	events := s9Emitted(stage.OutcomeActions(outcome))
	if len(events) != 1 {
		t.Errorf("Stage %s outcome %s emits %q within its Work Item, want one event that starts %s", stage.Name(), outcome, events, next)
		return
	}
	if activated, found := parsed.Activated(events[0]); !found || activated.Name() != next {
		t.Errorf("Stage %s outcome %s emits %s, which activates %q (%t), want %s", stage.Name(), outcome, events[0], activated.Name(), found, next)
	}
}

// s9EmitsNothing checks that the outcome of stage emits no event within its
// Work Item and does not end the Attempt, so the Attempt goes idle.
func s9EmitsNothing(t *testing.T, stage definition.Stage, outcome definition.Outcome) {
	t.Helper()
	if events := s9Emitted(stage.OutcomeActions(outcome.Name)); len(events) != 0 || outcome.EndsAttempt {
		t.Errorf("Stage %s outcome %s emits %q and ends the Attempt: %t, want neither, so the Attempt goes idle", stage.Name(), outcome.Name, events, outcome.EndsAttempt)
	}
}

// s9Trigger returns the trigger of stage of kind with value.
func s9Trigger(t *testing.T, stage definition.Stage, kind, value string) definition.Trigger {
	t.Helper()
	for _, trigger := range stage.Triggers() {
		if trigger.Kind == kind && trigger.Value == value {
			return trigger
		}
	}
	t.Fatalf("Stage %s has no %s trigger %s; triggers %+v", stage.Name(), kind, value, stage.Triggers())
	return definition.Trigger{}
}

func TestMilestoneAndSliceTemplatesValidateStrictlyAndAgainstThePublishedSchema(t *testing.T) {
	for path, name := range map[string]string{milestoneTemplatePath: "milestone", sliceTemplatePath: "slice"} {
		parsed := s9Template(t, path)
		if parsed.Name() != name {
			t.Errorf("Workflow name of %s = %q, want %s", path, parsed.Name(), name)
		}
		if err := validateDocument(t, generatedSchema(t), string(repositoryFile(t, path))); err != nil {
			t.Errorf("the published schema of omnigrex workflow-schema rejects %s: %v", path, err)
		}
	}
}

// The milestone template of section 3.11: design on the Planner, whose
// designed outcome leaves the Attempt idle (M7-Q9) and which /omnigrex
// redesign reruns; /omnigrex dispatch starts publish_plan, a
// repository_publish Stage of the own plan that merges its Side Pull
// Request, with reactivates: [completed] (M7-Q36, Q55); plan.published
// starts the Dispatcher, which wakes for the events of its Started Work
// Items (M7-Q63, Q78) and declares dispatched and waiting, both leaving it
// idle, and all_resolved (M7-Q58, Q69); all_resolved starts main_checks, a
// github_checks Stage on the default branch with checks: all and a
// deadline of 4h, whose passed, failed, and timed_out outcomes all start
// acceptance (M7-Q66, Q75, Q76); acceptance runs on the Planner, accepted
// starts publish_final, whose published outcome ends the Attempt, and
// gaps_found starts publish_plan (M7-Q60, Q68). Budgets: design 10,
// dispatch 200, acceptance 3 (section 3.11).
func TestMilestoneTemplateShape(t *testing.T) {
	parsed := s9Template(t, milestoneTemplatePath)
	if names := slices.Sorted(slices.Values(parsed.StageNames())); !slices.Equal(names, []string{"acceptance", "design", "dispatch", "main_checks", "publish_final", "publish_plan"}) {
		t.Errorf("milestone Stages = %q, want acceptance, design, dispatch, main_checks, publish_final, and publish_plan (section 3.11)", names)
	}

	design := s9Stage(t, parsed, "design", "agent", "planner")
	if started, found := parsed.Activated(definition.EventWorkflowStarted); !found || started.Name() != "design" {
		t.Errorf("the Stage that workflow.started activates = %q (%t), want design", started.Name(), found)
	}
	s9EmitsNothing(t, design, s9Outcome(t, design, "designed", "plan_published"))
	s9Trigger(t, design, "omnigrex_action", "redesign")
	if budget := design.MaxActivationsPerAttempt(); budget != 10 {
		t.Errorf("design max_activations_per_attempt = %d, want 10", budget)
	}
	instructions := strings.ToLower(design.Instructions())
	for _, words := range []string{"approved record", "verbatim"} {
		if !strings.Contains(instructions, words) {
			t.Errorf("design instructions lack %q: they must require the plan to end with the approved record, every answer quoted verbatim (M7-Q62):\n%s", words, design.Instructions())
		}
	}

	publish := s9Stage(t, parsed, "publish_plan", githubprovider.StageKindPublish, "")
	if dispatch := s9Trigger(t, publish, "omnigrex_action", "dispatch"); !dispatch.Reactivates.Completed {
		t.Errorf("the dispatch trigger of publish_plan = %+v, want reactivates: [completed] (M7-Q36, Q55)", dispatch)
	}
	if settings := githubprovider.Publish(publish); settings.Document != definition.DocumentPlan || settings.Merge == nil {
		t.Errorf("publish_plan settings = %+v, want document: plan with merge (M7-Q55)", settings)
	}
	s9Leads(t, parsed, publish, "published", "dispatch")

	dispatch := s9Stage(t, parsed, "dispatch", "agent", "dispatcher")
	if budget := dispatch.MaxActivationsPerAttempt(); budget != 200 {
		t.Errorf("dispatch max_activations_per_attempt = %d, want 200", budget)
	}
	for _, event := range []string{"slice.finished", "slice.asks", "slice.stopped", definition.EventWorkItemClosed} {
		if subscriber, found := parsed.ActivatedFromStarted(event); !found || subscriber.Name() != "dispatch" {
			t.Errorf("the Stage that %s from a Started Work Item activates = %q (%t), want dispatch (M7-Q63, Q78)", event, subscriber.Name(), found)
		}
	}
	for _, name := range []string{"dispatched", "waiting"} {
		s9EmitsNothing(t, dispatch, s9Outcome(t, dispatch, name, "done"))
	}
	if slices.ContainsFunc(dispatch.OutcomeActions("waiting"), func(action definition.Action) bool { return action.Kind == "github_comment" }) {
		t.Errorf("the actions of waiting = %+v, want no comment (M7-Q58)", dispatch.OutcomeActions("waiting"))
	}
	if asks := s9OutcomesOfKind(dispatch, "needs_human_input"); len(asks) == 0 {
		t.Errorf("dispatch outcomes = %+v, want one of kind needs_human_input, through which the Dispatcher asks the milestone's author (M7-Q69)", dispatch.Outcomes())
	}
	s9Outcome(t, dispatch, "all_resolved", "done")
	s9Leads(t, parsed, dispatch, "all_resolved", "main_checks")

	checks := s9Stage(t, parsed, "main_checks", githubprovider.StageKindChecks, "")
	if !githubprovider.OnDefaultBranch(checks) || !githubprovider.Checks(checks).All {
		t.Errorf("main_checks on: default_branch %t, checks: all %t, want both (M7-Q66, Q75)", githubprovider.OnDefaultBranch(checks), githubprovider.Checks(checks).All)
	}
	if deadline := githubprovider.Deadline(checks); deadline != 4*time.Hour {
		t.Errorf("main_checks deadline = %v, want 4h (M7-Q76)", deadline)
	}
	for _, outcome := range []string{"passed", "failed", "timed_out"} {
		s9Outcome(t, checks, outcome, "")
		s9Leads(t, parsed, checks, outcome, "acceptance")
	}

	acceptance := s9Stage(t, parsed, "acceptance", "agent", "planner")
	if budget := acceptance.MaxActivationsPerAttempt(); budget != 3 {
		t.Errorf("acceptance max_activations_per_attempt = %d, want 3", budget)
	}
	s9Outcome(t, acceptance, "accepted", "plan_published")
	s9Outcome(t, acceptance, "gaps_found", "plan_published")
	s9Leads(t, parsed, acceptance, "accepted", "publish_final")
	s9Leads(t, parsed, acceptance, "gaps_found", "publish_plan")

	final := s9Stage(t, parsed, "publish_final", githubprovider.StageKindPublish, "")
	if settings := githubprovider.Publish(final); settings.Document != definition.DocumentPlan || settings.Merge == nil {
		t.Errorf("publish_final settings = %+v, want document: plan with merge (M7-Q60)", settings)
	}
	if published := s9Outcome(t, final, "published", ""); !published.EndsAttempt {
		t.Errorf("publish_final outcome published = %+v, want it to end the Attempt (M7-Q60)", published)
	}
}

// The slice template of section 3.12: started_by admits a human label and
// workflow: milestone, at most 40 per milestone (M7-Q23, section 3.11);
// planning on the Planner declares planned and continues directly into atdd
// through plan.ready (M7-Q45); atdd on its own Profile publishes the
// Change Proposal and starts development without a CI red check (M7-Q46,
// Q53); development publishes into ci; ci passes into integrity_review and
// fails into ci_fix; integrity_review approves into correctness_review and
// correctness_review into merge; changes requested go to review_fix; every
// fix re-enters ci through fix.published; merge, a github_merge Stage,
// ends the Attempt with slice.finished to the source on merged and starts
// resolve_conflict on the Developer Profile on conflicted (M7-Q5, Q27).
// There is no documentation review Stage (M7-Q47). Every needs_human_input
// outcome sends slice.asks to the source, on_handoff sends slice.stopped,
// and nothing sends slice.cancelled (M7-Q63, Q78).
func TestSliceTemplateShape(t *testing.T) {
	parsed := s9Template(t, sliceTemplatePath)
	if names := slices.Sorted(slices.Values(parsed.StageNames())); !slices.Equal(names, []string{"atdd", "ci", "ci_fix", "correctness_review", "development", "integrity_review", "merge", "planning", "resolve_conflict", "review_fix"}) {
		t.Errorf("slice Stages = %q, want the Stages of section 3.12 and no documentation review Stage (M7-Q47)", names)
	}
	if !parsed.AdmitsHumanBinding() {
		t.Error("the slice started_by admits no human binding label, want github_label (M7-Q23)")
	}
	if limit, admitted := parsed.MaxPerSource("milestone"); !admitted || limit != 40 {
		t.Errorf("the slice started_by admits milestone: %t, max_per_source %d, want workflow: milestone with max_per_source 40", admitted, limit)
	}

	planning := s9Stage(t, parsed, "planning", "agent", "planner")
	if started, found := parsed.Activated(definition.EventWorkflowStarted); !found || started.Name() != "planning" {
		t.Errorf("the Stage that workflow.started activates = %q (%t), want planning", started.Name(), found)
	}
	s9Outcome(t, planning, "planned", "plan_published")
	if events := s9Emitted(planning.OutcomeActions("planned")); !slices.Equal(events, []string{"plan.ready"}) {
		t.Errorf("planned emits %q, want plan.ready (M7-Q45)", events)
	}
	s9Leads(t, parsed, planning, "planned", "atdd")

	atdd := s9Stage(t, parsed, "atdd", "agent", "atdd")
	development := s9Stage(t, parsed, "development", "agent", "developer")
	checks := s9Stage(t, parsed, "ci", githubprovider.StageKindChecks, "")
	integrity := s9Stage(t, parsed, "integrity_review", "agent", "integrity-reviewer")
	correctness := s9Stage(t, parsed, "correctness_review", "agent", "correctness-reviewer")
	merge := s9Stage(t, parsed, "merge", githubprovider.StageKindMerge, "")
	for name, stage := range map[string]definition.Stage{"atdd": atdd, "development": development} {
		published := s9OutcomesOfKind(stage, "change_proposal_published")
		if len(published) != 1 {
			t.Fatalf("Stage %s outcomes of kind change_proposal_published = %q, want one", name, published)
		}
		next := map[string]string{"atdd": "development", "development": "ci"}[name]
		s9Leads(t, parsed, stage, published[0], next)
	}
	if githubprovider.OnDefaultBranch(checks) {
		t.Error("the slice ci Stage sets on: default_branch, want the Change Proposal's checks")
	}
	s9Leads(t, parsed, checks, "passed", "integrity_review")
	s9Leads(t, parsed, checks, "failed", "ci_fix")
	s9Outcome(t, integrity, "approved", "review_approved")
	s9Leads(t, parsed, integrity, "approved", "correctness_review")
	s9Outcome(t, correctness, "approved", "review_approved")
	s9Leads(t, parsed, correctness, "approved", "merge")
	for _, reviewer := range []definition.Stage{integrity, correctness} {
		s9Outcome(t, reviewer, "changes_requested", "review_changes_requested")
		s9Leads(t, parsed, reviewer, "changes_requested", "review_fix")
	}
	if fixed, found := parsed.Activated("fix.published"); !found || fixed.Name() != "ci" {
		t.Errorf("the Stage that fix.published activates = %q (%t), want ci, where every fix re-enters (M7-Q27)", fixed.Name(), found)
	}
	for _, name := range []string{"ci_fix", "review_fix", "resolve_conflict"} {
		fix := s9Stage(t, parsed, name, "agent", "developer")
		published := s9OutcomesOfKind(fix, "change_proposal_published")
		if len(published) != 1 || !slices.Equal(s9Emitted(fix.OutcomeActions(published[0])), []string{"fix.published"}) {
			t.Errorf("Stage %s outcomes of kind change_proposal_published = %q, want one that emits fix.published", name, published)
		}
	}
	merged := s9Outcome(t, merge, "merged", "")
	if !merged.EndsAttempt || !s9SentToSource(merge.OutcomeActions("merged"), "slice.finished") {
		t.Errorf("merge outcome merged = %+v with actions %+v, want it to end the Attempt and send slice.finished to the source", merged, merge.OutcomeActions("merged"))
	}
	s9Leads(t, parsed, merge, "conflicted", "resolve_conflict")

	asking := 0
	for _, name := range parsed.StageNames() {
		stage, _ := parsed.Stage(name)
		for _, outcome := range s9OutcomesOfKind(stage, "needs_human_input") {
			asking++
			if !s9SentToSource(stage.OutcomeActions(outcome), "slice.asks") {
				t.Errorf("Stage %s outcome %s of kind needs_human_input does not send slice.asks to the source (M7-Q63)", name, outcome)
			}
		}
		for _, outcome := range stage.Outcomes() {
			if s9SentToSource(stage.OutcomeActions(outcome.Name), "slice.cancelled") {
				t.Errorf("Stage %s outcome %s sends slice.cancelled, which the slice template drops (M7-Q78)", name, outcome.Name)
			}
		}
	}
	if asking == 0 {
		t.Error("no slice Stage has an outcome of kind needs_human_input, want each to send slice.asks (M7-Q63)")
	}
	if !s9SentToSource(parsed.OnHandoff(), "slice.stopped") {
		t.Errorf("on_handoff = %+v, want it to send slice.stopped to the source (M7-Q63)", parsed.OnHandoff())
	}
	if s9SentToSource(parsed.OnCancel(), "slice.cancelled") {
		t.Errorf("on_cancel = %+v, want no slice.cancelled (M7-Q78)", parsed.OnCancel())
	}
}

// The four Agent Profiles that S9 adds (section 3.13; M7-Q8, Q18, Q53,
// Q70): dispatcher of Role DISPATCHER, whose instructions set the limit of
// 4 Started Work Items in flight, atdd of Role DEVELOPER, and
// integrity-reviewer and correctness-reviewer of Role REVIEWER. The
// existing reviewer Profile stays.
func TestMilestoneDeliveryProfiles(t *testing.T) {
	for name, want := range map[string]role.ID{
		"dispatcher":           role.Dispatcher,
		"atdd":                 role.Developer,
		"integrity-reviewer":   role.Reviewer,
		"correctness-reviewer": role.Reviewer,
		"reviewer":             role.Reviewer,
		"planner":              role.Planner,
		"developer":            role.Developer,
	} {
		path := ".omnigrex/team/" + name + ".md"
		profile, err := agentprofile.Parse(path, repositoryFile(t, path), role.BuiltinPolicyCatalog())
		if err != nil {
			t.Errorf("this repository's Agent Profile %s: %v", path, err)
			continue
		}
		if string(profile.Name()) != name || profile.Role() != want {
			t.Errorf("Agent Profile %s is %s with Role %s, want %s with Role %s", path, profile.Name(), profile.Role(), name, want)
		}
		if name == "dispatcher" && !regexp.MustCompile(`(?i)\b(at most|no more than|up to)\s+(4|four)\s+slices\b`).MatchString(profile.Instructions()) {
			t.Errorf("the dispatcher Profile's instructions set no limit of 4 Started Work Items in flight (M7-Q70):\n%s", profile.Instructions())
		}
	}
}

// The repository configuration with the templates and Profiles loads as a
// whole, as binding and omnigrex doctor load it: the slice started_by names
// the milestone Workflow, which the commit defines (M7-Q49); the milestone's
// from: started triggers subscribe to events that slice, whose started_by
// admits milestone, sends with to: source (M7-Q67); and every Stage binds a
// Profile of the commit whose Role may declare its outcome kinds.
func TestRepositoryConfigurationWithMilestoneTemplatesLoads(t *testing.T) {
	set, err := definition.NewLoader(role.BuiltinPolicyCatalog(), everyEvidence()).Load(context.Background(), repositoryContent{root: filepath.Join("..", "..", "..")})
	if err != nil {
		t.Fatalf("the repository configuration does not load: %v", err)
	}
	for _, name := range []string{"milestone", "slice"} {
		if _, found := set.Definition(name); !found {
			t.Errorf("the loaded Workflows %q lack %s", set.Names(), name)
		}
	}
	for _, name := range []string{"planner", "dispatcher", "atdd", "developer", "integrity-reviewer", "correctness-reviewer"} {
		if _, found := set.Profile(name); !found {
			t.Errorf("the loaded configuration binds no Agent Profile %s", name)
		}
	}
}

// repositoryContent serves this repository's working tree as the content of
// one default-branch commit.
type repositoryContent struct{ root string }

const repositoryCommit = "5e9a1c0b7d2f4e6a8c0b1d3f5a7c9e1b3d5f7a90"

func (content repositoryContent) DefaultBranchCommit(context.Context) (string, error) {
	return repositoryCommit, nil
}

func (content repositoryContent) ListDirectoryFiles(_ context.Context, directory, _ string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(content.root, filepath.FromSlash(directory)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			paths = append(paths, directory+"/"+entry.Name())
		}
	}
	return paths, nil
}

func (content repositoryContent) FetchFile(_ context.Context, path, _ string) ([]byte, error) {
	return os.ReadFile(filepath.Join(content.root, filepath.FromSlash(path)))
}
