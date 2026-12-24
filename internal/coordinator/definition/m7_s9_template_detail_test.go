package definition_test

// Details of the milestone and slice templates that the S9 acceptance tests
// leave open (M7 plan sections 3.11 and 3.12): what the outcomes publish on
// the Issue, and slice budgets that never refuse a review before the fix
// budgets that lead to it are used up.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// s9PostsAgentOutput reports whether the actions post a comment on the
// Issue that appends the agent's output.
func s9PostsAgentOutput(actions []definition.Action) bool {
	return slices.ContainsFunc(actions, func(action definition.Action) bool {
		return action.Kind == "github_comment" && action.IncludeAgentOutput && !action.OnChangeProposal
	})
}

// design replaces the Issue description with the plan and says how to go
// on (M7-Q9, Q55); dispatched posts the Dispatcher's status comment, which
// waiting does not (M7-Q58); planned posts the slice plan (section 3.12);
// and atdd's publication posts the ATDD commit on the slice Issue for the
// integrity reviewer (M7-Q53).
func TestMilestoneDeliveryOutcomesPublishOnTheIssue(t *testing.T) {
	milestone := s9Template(t, milestoneTemplatePath)
	slice := s9Template(t, sliceTemplatePath)

	design := s9Stage(t, milestone, "design", "agent", "planner")
	designed := design.OutcomeActions("designed")
	if !slices.ContainsFunc(designed, func(action definition.Action) bool {
		return action.Kind == "work_item_description_update" && action.IncludeAgentOutput
	}) {
		t.Errorf("designed actions = %+v, want the plan in the Issue description", designed)
	}
	for _, command := range []string{"/omnigrex dispatch", "/omnigrex redesign"} {
		if !slices.ContainsFunc(designed, func(action definition.Action) bool {
			return action.Kind == "github_comment" && strings.Contains(action.Value, command)
		}) {
			t.Errorf("designed actions = %+v, want a comment that names %s", designed, command)
		}
	}

	dispatch := s9Stage(t, milestone, "dispatch", "agent", "dispatcher")
	if !s9PostsAgentOutput(dispatch.OutcomeActions("dispatched")) {
		t.Errorf("dispatched actions = %+v, want the status comment from the Dispatcher's output (M7-Q58)", dispatch.OutcomeActions("dispatched"))
	}
	if actions := dispatch.OutcomeActions("waiting"); len(actions) != 0 {
		t.Errorf("waiting actions = %+v, want none (M7-Q58)", actions)
	}

	planning := s9Stage(t, slice, "planning", "agent", "planner")
	if !s9PostsAgentOutput(planning.OutcomeActions("planned")) {
		t.Errorf("planned actions = %+v, want the slice plan posted as a comment", planning.OutcomeActions("planned"))
	}
	atdd := s9Stage(t, slice, "atdd", "agent", "atdd")
	published := s9OutcomesOfKind(atdd, "change_proposal_published")
	if len(published) != 1 || !s9PostsAgentOutput(atdd.OutcomeActions(published[0])) {
		t.Errorf("atdd outcomes %q, want the publication to post the ATDD commit on the slice Issue (M7-Q53)", published)
	}
	if instructions := atdd.Instructions(); !strings.Contains(instructions, "ATDD commit") {
		t.Errorf("atdd instructions do not ask for the ATDD commit in the output:\n%s", instructions)
	}
}

// Every fix that reaches CI can lead to one more integrity review and one
// more correctness review, so each review's budget covers the first review
// and every review fix and conflict resolution of the Attempt: a review
// fix or a resolution that its own budget allows is never refused at the
// review that follows it. A CI repair replaces a failed CI run, so it adds
// no review.
func TestSliceReviewBudgetsCoverEveryFix(t *testing.T) {
	slice := s9Template(t, sliceTemplatePath)
	fixes := 1
	for _, name := range []string{"review_fix", "resolve_conflict"} {
		fix := s9Stage(t, slice, name, "agent", "developer")
		fixes += fix.MaxActivationsPerAttempt()
	}
	for name, profile := range map[string]string{"integrity_review": "integrity-reviewer", "correctness_review": "correctness-reviewer"} {
		if budget := s9Stage(t, slice, name, "agent", profile).MaxActivationsPerAttempt(); budget < fixes {
			t.Errorf("%s max_activations_per_attempt = %d, want at least %d, the first review and every review fix and conflict resolution", name, budget, fixes)
		}
	}
}

// A merge closes the slice, so the last slice of a round wakes the
// Dispatcher with slice.finished and again with work_item.closed (M7-Q78).
// The dispatcher Profile declares all_resolved once per round and waiting on
// the extra wake, so main_checks and acceptance run once per round and the
// extra wake spends no acceptance budget (M7-Q1, Q60); the rule keys on the
// plan revision it reads, since plan.published can be superseded too. Events
// replace each other while it is busy, so it relays from list_work_items on
// every wake, in the one status update of the wake or in its own question
// to its author (M7-Q58, Q63). It cannot read a slice's Work Item, so a relay
// names what list_work_items shows, and it relays a slice again when its
// state_since changed (M7-Q28).
func TestDispatcherDeclaresAllResolvedOncePerRound(t *testing.T) {
	path := ".omnigrex/team/dispatcher.md"
	profile, err := agentprofile.Parse(path, repositoryFile(t, path), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	instructions := profile.Instructions()
	for _, want := range []string{
		"you have not declared `all_resolved` since you last started a slice or read a new plan revision with `get_plan`",
		"Events replace each other while you are busy",
		"On every wake, whatever event woke you, relay each slice that `list_work_items` shows",
		"`waiting_for_input`", "`human_handoff`", "`idle`",
		"Skip a slice only when an earlier relay of yours, in a status update or in a question to the author, already covered it with the same state and the same `state_since`: read your earlier Stage outputs and questions with `list_conversation`",
		"A slice that waits or stops a second time has a new `state_since`, so relay it again",
		"You cannot read a slice's description or conversation: `get_work_item` and `list_conversation` read only the milestone's own Work Item",
		"The text of a slice's question or stop reaches you only in the event of a wake that this slice's own event caused",
		"give its state with its `state_since`, its `active_stage`, and its `handoff_cause`",
		"When this wake also asks the author with `request_clarification`, put the relays into that question",
		"When only the last condition fails, declare `waiting`",
		"counting a slice that the milestone's author told you to drop as none left",
		"in your `dispatched` output",
		"Do not also comment with `post_message`",
	} {
		if !strings.Contains(instructions, want) {
			t.Errorf("the dispatcher Profile's instructions lack %q:\n%s", want, instructions)
		}
	}
	milestone := s9Template(t, milestoneTemplatePath)
	dispatch := s9Stage(t, milestone, "dispatch", "agent", "dispatcher")
	if outcome := s9Outcome(t, dispatch, "all_resolved", "done"); !strings.Contains(outcome.Description, "read a new plan revision with get_plan") {
		t.Errorf("all_resolved description = %q, want the once-per-round rule", outcome.Description)
	}
	if outcome := s9Outcome(t, dispatch, "dispatched", "done"); !strings.Contains(outcome.Description, "relayed a slice's question, stop, or wait for an action that a human runs") {
		t.Errorf("dispatched description = %q, want it to count a relayed wait for an action", outcome.Description)
	}
	stateNotEvent := "Events replace each other while you are busy, so it may name another slice or none; list_work_items and get_plan are the state you act on."
	if instructions := strings.Join(strings.Fields(dispatch.Instructions()), " "); !strings.Contains(instructions, stateNotEvent) {
		t.Errorf("dispatch instructions lack %q:\n%s", stateNotEvent, instructions)
	}
}

// An acceptance with gaps revises the plan and leaves the description as the
// last design wrote it, and get_plan returns the published revision, which
// need not be the latest one. So a redesign starts from the revision that the
// index lists first, takes up a redesign that this one names as not approved,
// and gives no key a second meaning, since the Dispatcher starts no key twice.
func TestRedesignStartsFromTheLatestPlanRevision(t *testing.T) {
	wantMilestoneInstructions(t, "design", "planner",
		"The requirement is the description of the Work Item as its opener wrote it, with what humans wrote in its conversation, or, after an earlier design in this Workflow, the latest revision of your plan, with what humans wrote in the conversation since that design.",
		"Read that revision with get_plan, by the name that its index lists first:",
		"When it names a redesign that is not approved, read that revision too, take up what still holds, and drop the line that names it.",
		"Take over what a human changed in the description.",
		"In a redesign, an unchanged slice keeps its key; new or changed work, and a slice that a human closed and that is wanted again, get a key that no revision used.",
	)
	designed := s9Stage(t, s9Template(t, milestoneTemplatePath), "design", "agent", "planner").OutcomeActions("designed")
	const edits = "An edit of the description counts only after a redesign."
	if !slices.ContainsFunc(designed, func(action definition.Action) bool {
		return action.Kind == "github_comment" && strings.Contains(action.Value, edits)
	}) {
		t.Errorf("designed actions = %+v, want a comment with %q", designed, edits)
	}
}

// Feedback for a redesign is a wish until a dispatched plan takes it up
// (decisions 0100, 0102), so it changes nothing that the Dispatcher starts,
// whereas the author's guidance and answers to it do.
func TestDispatcherDeliversThePublishedPlan(t *testing.T) {
	wantMilestoneInstructions(t, "dispatch", "dispatcher",
		"Deliver the milestone plan that get_plan returns, which is the requirement, together with what humans wrote in the conversation of this Work Item, such as the guidance given with the latest action dispatch.",
		"What humans wrote to ask for a redesign, and their answers to the Planner about it, count only once a published plan takes them up.",
		"Start nothing for a redesign that the plan names as not approved.",
	)
}

// A redesign that nobody dispatched is a later plan revision than the one
// that the slices delivered, and the description and the Planner's Session
// hold it. The acceptance judges the published plan (decisions 0100, 0102)
// and hands the redesign on to the next design, in a line that the
// Dispatcher and the slices, which read that plan too, cannot take for work.
func TestAcceptanceJudgesThePublishedPlan(t *testing.T) {
	wantMilestoneInstructions(t, "acceptance", "planner",
		"clause by clause, against the approved record of the published plan, which get_plan returns without arguments, and rely on its CI for the gates, heavy ones included.",
		"Base your output on that plan.",
		"What humans wrote to ask for a redesign, and their answers to you about it, count only once a published plan takes them up.",
		"A later revision that the index marks as not published is not approved, also when the description or your Session holds it: judge nothing by it.",
		"Name it, such as P2, in one line outside the slices that says what it would change, that it is not approved, and that no slice delivers it; keep such a line that the plan already has.",
		"Judge a clause that the milestone's author changed in the conversation, other than by asking for a redesign, as changed; one that the author dropped there is no gap. Say so.",
		"lists each gap as a slice, under a key that no revision used,",
	)
	acceptance := s9Stage(t, s9Template(t, milestoneTemplatePath), "acceptance", "agent", "planner")
	for name, want := range map[string]string{
		"accepted":   "Declare when the default branch delivers every clause that the milestone's author did not drop, as the author last changed it, and its checks passed;",
		"gaps_found": "Declare when a clause that the milestone's author did not drop is not delivered as the author last changed it, or a check failed or did not finish;",
	} {
		if outcome := s9Outcome(t, acceptance, name, "plan_published"); !strings.HasPrefix(outcome.Description, want) {
			t.Errorf("%s description = %q, want it to start with %q", name, outcome.Description, want)
		}
	}
}

// wantMilestoneInstructions checks that a Stage of milestone.yaml has whole
// statements in its instructions, so a "not" within one fails.
func wantMilestoneInstructions(t *testing.T, name, profile string, wants ...string) {
	t.Helper()
	instructions := strings.Join(strings.Fields(s9Stage(t, s9Template(t, milestoneTemplatePath), name, "agent", profile).Instructions()), " ")
	for _, want := range wants {
		if !strings.Contains(instructions, want) {
			t.Errorf("%s instructions lack %q:\n%s", name, want, instructions)
		}
	}
}

// The Stages whose instructions name the requirement name what humans wrote
// in the conversation too, and the slice's Planner takes the description as
// the requirement although the Dispatcher wrote it: agents read a text that
// an agent wrote as context otherwise. planned-development.yaml has its own
// tests.
func TestStagesNameTheWholeRequirement(t *testing.T) {
	const humans = "what humans wrote in"
	for path, stages := range map[string]map[string][]string{
		sliceTemplatePath: {
			"planning": {"The requirement is the description of this Work Item, also when an agent or Omnigrex wrote it,", humans},
			"atdd":     {humans}, "development": {humans}, "ci_fix": {humans}, "review_fix": {humans}, "resolve_conflict": {humans},
		},
		templatePath:          {"development": {humans}, "ci_fix": {humans}, "review": {humans}, "review_fix": {humans}},
		milestoneTemplatePath: {"design": {humans}, "dispatch": {humans}},
	} {
		parsed := s9Template(t, path)
		for name, wants := range stages {
			stage, found := parsed.Stage(name)
			if !found {
				t.Errorf("%s has no Stage %s", path, name)
				continue
			}
			instructions := strings.Join(strings.Fields(stage.Instructions()), " ")
			for _, want := range wants {
				if !strings.Contains(instructions, want) {
					t.Errorf("%s: the instructions of %s lack %q:\n%s", path, name, want, instructions)
				}
			}
		}
	}
}

// The plan appears in the Issue description, where GitHub resolves no
// relative link, and verbatim in docs/plans/milestone-w-<n>.md, where a
// required documentation check reads it, so the Planner Stages that write it
// name repository paths in code spans or link them by full GitHub URL.
func TestMilestonePlanStagesLinkFromThePublishedPath(t *testing.T) {
	milestone := s9Template(t, milestoneTemplatePath)
	for _, name := range []string{"design", "acceptance"} {
		instructions := s9Stage(t, milestone, name, "agent", "planner").Instructions()
		for _, want := range []string{"docs/plans/milestone-w-<n>.md", "no relative links", "code span", "exists on the default branch", "https://github.com/<owner>/<repo>/blob/<default branch>/<path>"} {
			if !strings.Contains(strings.Join(strings.Fields(instructions), " "), want) {
				t.Errorf("%s instructions lack %q:\n%s", name, want, instructions)
			}
		}
	}
}
