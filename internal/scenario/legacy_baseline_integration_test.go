//go:build integration

package scenario_test

// The legacy baseline (plan section 6.4, slice F0b). Every baseline scenario
// of package baseline is played on the legacy target, which composes the
// legacy coordinator as cmd/omnigrex does on a real PostgreSQL database,
// with the scripted agent in place of Pi and the fake GitHub in place of
// GitHub:
//
//   - legacytarget.New(t) returns the legacy target factory. Each Run gets
//     its own empty, migrated database from the PostgreSQL integration
//     harness, released when the test ends.
//   - The legacy target reports an admission when a Turn is admitted to
//     execution, not when it is queued, so a Reviewer Turn waiting for CI is
//     not admitted. An admission's Stage is the legacy Stage ID
//     (implementation or review), its Role the Workflow Role, its Profile
//     the Agent Profile name, and its Inputs name the Issue, the Change
//     Proposal at the Turn's expected head when the Turn has one, and each
//     human answer delivered to the Turn by its GitHub comment id.
//   - The legacy intent binding maps Comment to comment_on_issue,
//     OpenChangeProposal to publish_changes and open_pr, PublishChanges to
//     publish_changes, AssessInput to assess_human_input and
//     resolve_clarification for the inputs and questions the Turn's prompt
//     delivers, and the terminal outcomes to the legacy terminal tools:
//     published to request_review, approved and changes_requested to
//     submit_review APPROVE and REQUEST_CHANGES, needs_input to
//     request_clarification with the summary as its one question, and
//     blocked to report_blocked.
//
// Each scenario first passes explicit semantic assertions, the facts of
// current legacy behavior that make it meaningful, and only then is its
// transcript compared with, or under -scenario.update recorded as,
// testdata/baseline/<scenario>.golden. The semantic assertions keep a golden
// from silently recording broken behavior.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/legacytarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// legacySetup configures the scenario repository for the legacy
// coordinator: the Developer and Reviewer Agent Profiles and review
// scheduling that waits for the one CI check, with the baseline CI deadline
// and no registration grace. omnigrex:run both starts and resumes work.
var legacySetup = baseline.Setup{
	StartLabel: "omnigrex:run", ResumeLabel: "omnigrex:run",
	Files: map[string]string{
		".omnigrex/team/developer.md": "---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n  edit: allow\n  write: allow\n  bash: allow\n---\nAct as the Developer of the scenario repository.\n",
		".omnigrex/team/reviewer.md":  "---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n---\nAct as the Reviewer of the scenario repository.\n",
		".omnigrex/review-policy.yaml": "version: 1\nreview:\n  start: after_ci\n  ci:\n    selection: explicit\n    timeout: 60m\n    registration-grace: 0s\n" +
			"    checks:\n      - context: " + baseline.CheckName + "\n        source: check\n",
	},
}

const (
	legacyReviewerBot = scenario.ReviewerApp + "[bot]"
	legacyIssue       = 1
	legacyPull        = 2
	legacyBranch      = "omnigrex/issue-1"
	runLabel          = "omnigrex:run"
	developingLabel   = "omnigrex:developing"
	reviewingLabel    = "omnigrex:reviewing"
	prReadyLabel      = "omnigrex:pr-ready"
	needsHumanLabel   = "omnigrex:needs-human"
	waitingForCI      = "omnigrex:waiting-for-ci"
	waitingForInput   = "omnigrex:waiting-for-input"
)

// legacyStateLabels are the mutually exclusive Workflow state labels.
var legacyStateLabels = []string{runLabel, developingLabel, reviewingLabel, prReadyLabel, needsHumanLabel}

var legacyChecks = map[string]func(*testing.T, *scenario.Run){
	"activation-to-pr":               checkActivationToPR,
	"duplicate-binding-delivery":     checkDuplicateBindingDelivery,
	"review-approve":                 checkReviewApprove,
	"changes-requested-loop":         checkChangesRequestedLoop,
	"review-limit-exhausted-handoff": checkReviewLimitExhaustedHandoff,
	"ci-pass-then-review":            checkCIPassThenReview,
	"ci-fail-repair-limit":           checkCIFailRepairLimit,
	"ci-timeout":                     checkCITimeout,
	"stale-review-on-push":           checkStaleReviewOnPush,
	"handoff-and-resume":             checkHandoffAndResume,
	"clarification-round-trip":       checkClarificationRoundTrip,
	"non-user-comment-not-an-answer": checkNonUserCommentNotAnAnswer,
	"closure-mid-activity":           checkClosureMidActivity,
	"blocked-outcome-handoff":        checkBlockedOutcomeHandoff,
	"infra-retry-limit":              checkInfraRetryLimit,
}

func TestLegacyBaseline(t *testing.T) {
	for name := range legacyChecks {
		if !slices.Contains(baseline.Names, name) {
			t.Fatalf("semantic assertions for %q, which is no baseline scenario", name)
		}
	}
	for _, defined := range baseline.Scenarios(legacySetup) {
		t.Run(defined.Name, func(t *testing.T) {
			check, found := legacyChecks[defined.Name]
			if !found {
				t.Fatalf("baseline scenario %q has no semantic assertions on legacy", defined.Name)
			}
			run := scenario.Play(t, defined, legacytarget.New(t))
			check(t, run)
			if t.Failed() {
				t.Fatalf("semantic assertions failed; %s.golden is neither compared nor recorded\ntranscript:\n%s", defined.Name, run.Transcript())
			}
			scenario.AssertGolden(t, defined.Name, run.Transcript())
		})
	}
}

func baselineScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(legacySetup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// turnKind is the Agent Profile, Role, and legacy Stage of an admission.
type turnKind struct{ profile, role, stage string }

var (
	developerTurn = turnKind{baseline.Developer, "DEVELOPER", "implementation"}
	reviewerTurn  = turnKind{baseline.Reviewer, "REVIEWER", "review"}
)

// wantTurns checks the admitted Turns in order and returns the admissions.
func wantTurns(t *testing.T, effects scenario.Effects, want ...turnKind) []scenario.Admission {
	t.Helper()
	got := make([]turnKind, 0, len(effects.Admissions))
	for _, admission := range effects.Admissions {
		got = append(got, turnKind{admission.Profile, admission.Role, admission.Stage})
	}
	if !slices.Equal(got, want) {
		t.Fatalf("admitted Turns = %+v, want %+v", got, want)
	}
	return effects.Admissions
}

// wantInputs checks that admission names every input of want.
func wantInputs(t *testing.T, admission scenario.Admission, index int, want ...scenario.Input) {
	t.Helper()
	for _, input := range want {
		if !slices.ContainsFunc(admission.Inputs, func(got scenario.Input) bool { return reflect.DeepEqual(got, input) }) {
			t.Errorf("admission %d inputs = %+v, want them to include %+v", index+1, admission.Inputs, input)
		}
	}
}

func developerCall(tool string) scriptedagent.Call {
	return scriptedagent.Call{Profile: baseline.Developer, Tool: tool, Status: scriptedagent.Succeeded}
}

func reviewerCall(tool string) scriptedagent.Call {
	return scriptedagent.Call{Profile: baseline.Reviewer, Tool: tool, Status: scriptedagent.Succeeded}
}

func wantCalls(t *testing.T, run *scenario.Run, want ...scriptedagent.Call) {
	t.Helper()
	if got := run.AgentCalls(); !slices.Equal(got, want) {
		t.Errorf("agent calls = %+v, want %+v", got, want)
	}
}

var (
	proposalCalls = []scriptedagent.Call{developerCall(mcp.ToolPublishChanges), developerCall(mcp.ToolOpenPR), developerCall(mcp.ToolRequestReview)}
	fixCalls      = []scriptedagent.Call{developerCall(mcp.ToolPublishChanges), developerCall(mcp.ToolRequestReview)}
	reviewCalls   = []scriptedagent.Call{reviewerCall(mcp.ToolSubmitReview)}
)

func calls(groups ...[]scriptedagent.Call) []scriptedagent.Call { return slices.Concat(groups...) }

func workItem(t *testing.T, effects scenario.Effects) fakegithub.ProjectedIssue {
	t.Helper()
	return issueProjection(t, effects, legacyIssue)
}

// changeProposal returns the one Pull Request, which the Developer App
// opened from the Work Item's branch onto main.
func changeProposal(t *testing.T, effects scenario.Effects) fakegithub.ProjectedPullRequest {
	t.Helper()
	if len(effects.GitHub.PullRequests) != 1 {
		t.Fatalf("Pull Requests = %+v, want exactly the Change Proposal", effects.GitHub.PullRequests)
	}
	pull := effects.GitHub.PullRequests[0]
	if pull.Number != legacyPull || pull.State != "open" || pull.Author != developerBot || pull.Head != legacyBranch || pull.Base != "main" {
		t.Fatalf("Change Proposal = %+v, want open #%d by %s from %s onto main", pull, legacyPull, developerBot, legacyBranch)
	}
	return pull
}

func wantNoChangeProposal(t *testing.T, effects scenario.Effects) {
	t.Helper()
	if len(effects.GitHub.PullRequests) != 0 {
		t.Errorf("Pull Requests = %+v, want none", effects.GitHub.PullRequests)
	}
	for _, mutation := range effects.Mutations {
		if mutation.Method == "PUSH" {
			t.Errorf("mutation %+v, want no push", mutation)
		}
	}
}

// wantState checks that labels carry exactly the state label want, or none
// when want is empty.
func wantState(t *testing.T, where string, labels []string, want string) {
	t.Helper()
	var states []string
	for _, label := range labels {
		if slices.Contains(legacyStateLabels, label) {
			states = append(states, label)
		}
	}
	wantStates := []string{}
	if want != "" {
		wantStates = []string{want}
	}
	if !slices.Equal(states, wantStates) {
		t.Errorf("%s state labels = %v (all labels %v), want %v", where, states, labels, wantStates)
	}
}

func wantLabel(t *testing.T, where string, labels []string, label string, present bool) {
	t.Helper()
	if slices.Contains(labels, label) != present {
		t.Errorf("%s labels = %v, want %s present: %t", where, labels, label, present)
	}
}

// pushes returns the pushes to the Work Item's branch by actor, in order.
func pushes(effects scenario.Effects, actor string) []string {
	var heads []string
	for _, mutation := range effects.Mutations {
		if mutation.Method == "PUSH" && mutation.Actor == actor && mutation.Details["branch"] == legacyBranch {
			heads = append(heads, mutation.Details["after"])
		}
	}
	return heads
}

func wantDistinct(t *testing.T, what string, values []string, count int) {
	t.Helper()
	distinct := slices.Compact(slices.Sorted(slices.Values(values)))
	if len(values) != count || len(distinct) != count || slices.Contains(values, "") {
		t.Fatalf("%s = %v, want %d distinct", what, values, count)
	}
}

func review(state, commit string) fakegithub.ProjectedReview {
	return fakegithub.ProjectedReview{Author: legacyReviewerBot, State: state, CommitID: commit}
}

func wantReviews(t *testing.T, pull fakegithub.ProjectedPullRequest, want ...fakegithub.ProjectedReview) {
	t.Helper()
	if got := pull.Reviews; !slices.Equal(got, want) {
		t.Errorf("reviews = %+v, want %+v", got, want)
	}
}

// mutationMatch selects mutations.
type mutationMatch func(fakegithub.Mutation) bool

// firstAfter is the index of the first mutation after index from that
// matches, or -1.
func firstAfter(effects scenario.Effects, from int, match mutationMatch) int {
	for index := from + 1; index < len(effects.Mutations); index++ {
		if match(effects.Mutations[index]) {
			return index
		}
	}
	return -1
}

// lastOf is the index of the last matching mutation, or -1.
func lastOf(effects scenario.Effects, match mutationMatch) int {
	for index := len(effects.Mutations) - 1; index >= 0; index-- {
		if match(effects.Mutations[index]) {
			return index
		}
	}
	return -1
}

func commentPosted(actor string, number int) mutationMatch {
	return func(mutation fakegithub.Mutation) bool {
		return mutation.Actor == actor && mutation.Method == "POST" && mutation.Path == repositoryPath(fmt.Sprintf("/issues/%d/comments", number))
	}
}

func labelAdded(number int, label string) mutationMatch {
	return func(mutation fakegithub.Mutation) bool {
		return mutation.Method == "POST" && mutation.Path == repositoryPath(fmt.Sprintf("/issues/%d/labels", number)) &&
			slices.Contains(strings.Split(mutation.Details["labels"], ","), label)
	}
}

func labelAddedBy(actor string, number int, label string) mutationMatch {
	added := labelAdded(number, label)
	return func(mutation fakegithub.Mutation) bool { return mutation.Actor == actor && added(mutation) }
}

func labelRemoved(actor string, number int, label string) mutationMatch {
	return func(mutation fakegithub.Mutation) bool {
		return mutation.Actor == actor && mutation.Method == "DELETE" && mutation.Path == repositoryPath(fmt.Sprintf("/issues/%d/labels/%s", number, label))
	}
}

func reviewSubmitted(mutation fakegithub.Mutation) bool {
	return mutation.Actor == legacyReviewerBot && mutation.Method == "POST" && mutation.Path == repositoryPath(fmt.Sprintf("/pulls/%d/reviews", legacyPull))
}

func pullOpened(mutation fakegithub.Mutation) bool {
	return mutation.Actor == developerBot && mutation.Method == "POST" && mutation.Path == repositoryPath("/pulls")
}

func checkRunReported(status, conclusion string) mutationMatch {
	return func(mutation fakegithub.Mutation) bool {
		return strings.HasSuffix(mutation.Path, "/check-runs") && mutation.Details["name"] == baseline.CheckName &&
			mutation.Details["status"] == status && mutation.Details["conclusion"] == conclusion
	}
}

// wantHandoffComments checks that the Developer App posted a Human Handoff
// comment on the Issue, and on the Change Proposal when there is one, after
// mutation index cause.
func wantHandoffComments(t *testing.T, effects scenario.Effects, cause int, onChangeProposal bool) {
	t.Helper()
	if cause < 0 {
		t.Fatal("the cause of the Human Handoff is not in the mutation log")
	}
	if firstAfter(effects, cause, commentPosted(developerBot, legacyIssue)) < 0 {
		t.Errorf("no Human Handoff comment by %s on the Issue after mutation %d", developerBot, cause+1)
	}
	if onChangeProposal && firstAfter(effects, cause, commentPosted(developerBot, legacyPull)) < 0 {
		t.Errorf("no Human Handoff comment by %s on the Change Proposal after mutation %d", developerBot, cause+1)
	}
}

// wantStateOnBoth checks the state label of the Issue and the Change
// Proposal and that no CI wait is shown on either.
func wantStateOnBoth(t *testing.T, effects scenario.Effects, state string, waitingCI bool) {
	t.Helper()
	issue, pull := workItem(t, effects), changeProposal(t, effects)
	wantState(t, "Issue", issue.Labels, state)
	wantState(t, "Change Proposal", pull.Labels, state)
	wantLabel(t, "Issue", issue.Labels, waitingForCI, waitingCI)
	wantLabel(t, "Change Proposal", pull.Labels, waitingForCI, waitingCI)
}

// answerCommentID is the GitHub id of the maintainer's answer comment.
func answerCommentID(t *testing.T, run *scenario.Run) int64 {
	t.Helper()
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event != "issue_comment" || delivery.Action != "created" {
			continue
		}
		var payload struct {
			Comment struct {
				ID   int64  `json:"id"`
				Body string `json:"body"`
				User struct {
					Login string `json:"login"`
				} `json:"user"`
			} `json:"comment"`
		}
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Comment.User.Login == baseline.Maintainer && payload.Comment.Body == baseline.Answer {
			return payload.Comment.ID
		}
	}
	t.Fatal("no answer comment by the maintainer")
	return 0
}

// activation-to-pr: one Developer Turn on the Issue alone opens the Change
// Proposal as the Developer App from omnigrex/issue-1 and hands it to review
// with a summary comment on it. The activation's label reconcile, which the
// label worker converges to the current Workflow state, completes before
// the Turn acts, as in production, where the label worker polls about once
// a second and a Turn takes minutes: the Developer App adds
// omnigrex:developing to the Issue and consumes omnigrex:run before it
// pushes or opens the Change Proposal. The Issue and the Change Proposal
// end reviewing and waiting for CI, which never reports, so no Reviewer
// Turn is admitted.
func checkActivationToPR(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn)
	if want := []scenario.Input{scenario.IssueInput(legacyIssue)}; !reflect.DeepEqual(admissions[0].Inputs, want) {
		t.Errorf("Developer inputs = %+v, want the Issue alone %+v", admissions[0].Inputs, want)
	}
	wantCalls(t, run, proposalCalls...)
	pull := changeProposal(t, effects)
	heads := pushes(effects, developerBot)
	wantDistinct(t, "Developer App pushes", heads, 1)
	if pull.HeadSHA != heads[0] {
		t.Errorf("Change Proposal head = %s, want the Developer's publication %s", pull.HeadSHA, heads[0])
	}
	wantReviews(t, pull)
	if !slices.Contains(pull.Comments, fakegithub.ProjectedComment{Author: developerBot, Class: fakegithub.CommentOmnigrex}) {
		t.Errorf("Change Proposal comments = %+v, want the Developer's marked handoff summary", pull.Comments)
	}
	if issue := workItem(t, effects); issue.State != "open" {
		t.Errorf("Issue state = %q, want open", issue.State)
	}
	wantStateOnBoth(t, effects, reviewingLabel, true)
	firstPush := firstAfter(effects, -1, func(mutation fakegithub.Mutation) bool {
		return mutation.Method == "PUSH" && mutation.Actor == developerBot
	})
	opened := firstAfter(effects, -1, pullOpened)
	developing := firstAfter(effects, -1, labelAddedBy(developerBot, legacyIssue, developingLabel))
	consumed := firstAfter(effects, -1, labelRemoved(developerBot, legacyIssue, runLabel))
	if developing < 0 || consumed < 0 || firstPush < 0 || opened < 0 || developing > firstPush || consumed > firstPush {
		t.Errorf("mutation order: %s added %d, %s removed %d, first push %d, Change Proposal opened %d; want the activation's labels before the Turn's first push",
			developingLabel, developing+1, runLabel, consumed+1, firstPush+1, opened+1)
	}
}

// duplicate-binding-delivery: the duplicate deliveries add nothing; the
// transcript is exactly that of activation-to-pr. They add nothing because
// the webhook inbox deduplicated both replays by delivery ID, not because the
// Workflow absorbed them: the target received the labeled delivery three
// times and accepted it once, and accepted every other delivery once.
func checkDuplicateBindingDelivery(t *testing.T, run *scenario.Run) {
	checkActivationToPR(t, run)
	labeled := labeledDelivery(t, run, runLabel).ID
	accepted := map[string]int{}
	deduplicated := map[string]int{}
	for _, receipt := range run.Receipts() {
		if receipt.Accepted {
			accepted[receipt.DeliveryID]++
		} else {
			deduplicated[receipt.DeliveryID]++
		}
	}
	for _, delivery := range run.GitHub().Deliveries() {
		if accepted[delivery.ID] != 1 {
			t.Errorf("delivery %s (%s.%s) accepted %d times by the inbox, want once; receipts %+v", delivery.ID, delivery.Event, delivery.Action, accepted[delivery.ID], run.Receipts())
		}
	}
	if want := map[string]int{labeled: 2}; labeled == "" || !reflect.DeepEqual(deduplicated, want) {
		t.Errorf("deliveries deduplicated by the inbox = %v, want both replays of the labeled delivery %s; receipts %+v", deduplicated, labeled, run.Receipts())
	}
	reference := scenario.Play(t, baselineScenario(t, "activation-to-pr"), legacytarget.New(t))
	if got, want := run.Transcript(), reference.Transcript(); !bytes.Equal(got, want) {
		t.Errorf("transcript with duplicate deliveries differs from activation-to-pr\nwith duplicates:\n%s\nactivation-to-pr:\n%s", got, want)
	}
	if got, want := run.AgentCalls(), reference.AgentCalls(); !slices.Equal(got, want) {
		t.Errorf("agent calls with duplicate deliveries = %+v, want activation-to-pr's %+v", got, want)
	}
}

// review-approve: once CI passed, one Reviewer Turn on the Change Proposal
// head submits a native approval as the Reviewer App, and the Issue and the
// Change Proposal are PR-ready with no CI wait shown.
func checkReviewApprove(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, reviewerTurn)
	wantCalls(t, run, calls(proposalCalls, reviewCalls)...)
	pull := changeProposal(t, effects)
	wantInputs(t, admissions[1], 1, scenario.IssueInput(legacyIssue), scenario.PullRequestInput(legacyPull, pull.HeadSHA))
	wantReviews(t, pull, review("APPROVED", pull.HeadSHA))
	wantStateOnBoth(t, effects, prReadyLabel, false)
	if issue := workItem(t, effects); issue.State != "open" {
		t.Errorf("Issue state = %q, want open", issue.State)
	}
}

// changes-requested-loop: the Reviewer requests changes on the first head,
// the Developer publishes a second head to the same Change Proposal in a new
// Turn on the reviewed head, and the Reviewer approves the second head.
func checkChangesRequestedLoop(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, reviewerTurn, developerTurn, reviewerTurn)
	wantCalls(t, run, calls(proposalCalls, reviewCalls, fixCalls, reviewCalls)...)
	pull := changeProposal(t, effects)
	heads := pushes(effects, developerBot)
	wantDistinct(t, "Developer App pushes", heads, 2)
	if pull.HeadSHA != heads[1] {
		t.Errorf("Change Proposal head = %s, want the fix %s", pull.HeadSHA, heads[1])
	}
	wantInputs(t, admissions[1], 1, scenario.PullRequestInput(legacyPull, heads[0]))
	wantInputs(t, admissions[2], 2, scenario.PullRequestInput(legacyPull, heads[0]))
	wantInputs(t, admissions[3], 3, scenario.PullRequestInput(legacyPull, heads[1]))
	wantReviews(t, pull, review("CHANGES_REQUESTED", heads[0]), review("APPROVED", heads[1]))
	wantStateOnBoth(t, effects, prReadyLabel, false)
}

// review-limit-exhausted-handoff: three accepted change requests exhaust
// the review limit of three; the third hands the Work Item to a human
// instead of admitting a fourth Developer Turn, with a Human Handoff comment
// on the Issue and the Change Proposal.
func checkReviewLimitExhaustedHandoff(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	wantTurns(t, effects, developerTurn, reviewerTurn, developerTurn, reviewerTurn, developerTurn, reviewerTurn)
	wantCalls(t, run, calls(proposalCalls, reviewCalls, fixCalls, reviewCalls, fixCalls, reviewCalls)...)
	pull := changeProposal(t, effects)
	heads := pushes(effects, developerBot)
	wantDistinct(t, "Developer App pushes", heads, 3)
	wantReviews(t, pull, review("CHANGES_REQUESTED", heads[0]), review("CHANGES_REQUESTED", heads[1]), review("CHANGES_REQUESTED", heads[2]))
	wantStateOnBoth(t, effects, needsHumanLabel, false)
	wantHandoffComments(t, effects, lastOf(effects, reviewSubmitted), true)
}

// ci-pass-then-review: while CI is pending or in progress, review waits
// with omnigrex:waiting-for-ci shown and no Reviewer Turn; once CI passed
// the wait ends and the Reviewer approves the head.
func checkCIPassThenReview(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	wantTurns(t, effects, developerTurn, reviewerTurn)
	wantCalls(t, run, calls(proposalCalls, reviewCalls)...)
	pull := changeProposal(t, effects)
	wantReviews(t, pull, review("APPROVED", pull.HeadSHA))
	want := []fakegithub.ProjectedCheckRun{{HeadSHA: pull.HeadSHA, Name: baseline.CheckName, Status: "completed", Conclusion: "success"}}
	if !slices.Equal(effects.GitHub.CheckRuns, want) {
		t.Errorf("check runs = %+v, want %+v", effects.GitHub.CheckRuns, want)
	}
	waitingShown := firstAfter(effects, -1, func(mutation fakegithub.Mutation) bool {
		return mutation.Actor == developerBot && (labelAdded(legacyIssue, waitingForCI)(mutation) || labelAdded(legacyPull, waitingForCI)(mutation))
	})
	started := firstAfter(effects, -1, checkRunReported("in_progress", ""))
	passed := firstAfter(effects, -1, checkRunReported("completed", "success"))
	waitEnded := firstAfter(effects, passed, func(mutation fakegithub.Mutation) bool {
		return labelRemoved(developerBot, legacyIssue, waitingForCI)(mutation) || labelRemoved(developerBot, legacyPull, waitingForCI)(mutation)
	})
	reviewed := firstAfter(effects, -1, reviewSubmitted)
	if waitingShown < 0 || started < 0 || passed < 0 || waitEnded < 0 || reviewed < 0 ||
		waitingShown > started || started > passed || reviewed < passed {
		t.Errorf("mutation order: CI wait shown %d, CI started %d, CI passed %d, CI wait ended %d, review %d; want the wait shown before CI started and the wait end and the review after CI passed",
			waitingShown+1, started+1, passed+1, waitEnded+1, reviewed+1)
	}
	wantStateOnBoth(t, effects, prReadyLabel, false)
}

// ci-fail-repair-limit: each CI failure returns the Change Proposal to the
// Developer without a review; three repairs are admitted on the failing
// heads, and the fourth failure hands the Work Item to a human.
func checkCIFailRepairLimit(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, developerTurn, developerTurn, developerTurn)
	wantCalls(t, run, calls(proposalCalls, fixCalls, fixCalls, fixCalls)...)
	pull := changeProposal(t, effects)
	heads := pushes(effects, developerBot)
	wantDistinct(t, "Developer App pushes", heads, 4)
	for repair := 1; repair <= 3; repair++ {
		wantInputs(t, admissions[repair], repair, scenario.PullRequestInput(legacyPull, heads[repair-1]))
	}
	var want []fakegithub.ProjectedCheckRun
	for _, head := range heads {
		want = append(want, fakegithub.ProjectedCheckRun{HeadSHA: head, Name: baseline.CheckName, Status: "completed", Conclusion: "failure"})
	}
	if !slices.Equal(effects.GitHub.CheckRuns, want) {
		t.Errorf("check runs = %+v, want one failure on each head %+v", effects.GitHub.CheckRuns, want)
	}
	wantReviews(t, pull)
	wantStateOnBoth(t, effects, needsHumanLabel, false)
	wantHandoffComments(t, effects, lastOf(effects, checkRunReported("completed", "failure")), true)
}

// ci-timeout: CI stays in progress past the deadline; the CI wait ends in a
// Human Handoff without a Reviewer Turn.
func checkCITimeout(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	wantTurns(t, effects, developerTurn)
	wantCalls(t, run, proposalCalls...)
	pull := changeProposal(t, effects)
	want := []fakegithub.ProjectedCheckRun{{HeadSHA: pull.HeadSHA, Name: baseline.CheckName, Status: "in_progress"}}
	if !slices.Equal(effects.GitHub.CheckRuns, want) {
		t.Errorf("check runs = %+v, want %+v", effects.GitHub.CheckRuns, want)
	}
	wantReviews(t, pull)
	wantStateOnBoth(t, effects, needsHumanLabel, false)
	wantHandoffComments(t, effects, lastOf(effects, checkRunReported("in_progress", "")), true)
}

// stale-review-on-push: the approval covers only the first head; the
// maintainer's push takes PR-ready away before a second Reviewer Turn on the
// pushed head approves it.
func checkStaleReviewOnPush(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, reviewerTurn, reviewerTurn)
	wantCalls(t, run, calls(proposalCalls, reviewCalls, reviewCalls)...)
	pull := changeProposal(t, effects)
	developerHeads, humanHeads := pushes(effects, developerBot), pushes(effects, baseline.Maintainer)
	wantDistinct(t, "pushes", append(slices.Clone(developerHeads), humanHeads...), 2)
	if len(humanHeads) != 1 || pull.HeadSHA != humanHeads[0] {
		t.Fatalf("maintainer pushes %v, Change Proposal head %s; want the head to be the maintainer's one push", humanHeads, pull.HeadSHA)
	}
	wantInputs(t, admissions[1], 1, scenario.PullRequestInput(legacyPull, developerHeads[0]))
	wantInputs(t, admissions[2], 2, scenario.PullRequestInput(legacyPull, humanHeads[0]))
	wantReviews(t, pull, review("APPROVED", developerHeads[0]), review("APPROVED", humanHeads[0]))
	pushed := lastOf(effects, func(mutation fakegithub.Mutation) bool {
		return mutation.Method == "PUSH" && mutation.Actor == baseline.Maintainer
	})
	readyRemoved := firstAfter(effects, pushed, labelRemoved(developerBot, legacyIssue, prReadyLabel))
	approved := lastOf(effects, reviewSubmitted)
	if pushed < 0 || readyRemoved < 0 || readyRemoved > approved {
		t.Errorf("mutation order: push %d, %s removed from the Issue %d, second approval %d; want PR-ready taken away after the push and before the second approval",
			pushed+1, prReadyLabel, readyRemoved+1, approved+1)
	}
	wantStateOnBoth(t, effects, prReadyLabel, false)
}

// handoff-and-resume: the blocked Developer hands the Work Item to a human
// with a Human Handoff comment; the maintainer's ordinary comment admits no
// Turn; omnigrex:run admits a Developer Turn on the existing Change Proposal
// head, which publishes a second head and hands it to review. The resume
// label is consumed and the Human Handoff label gone.
func checkHandoffAndResume(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, developerTurn)
	wantCalls(t, run, developerCall(mcp.ToolPublishChanges), developerCall(mcp.ToolOpenPR), developerCall(mcp.ToolReportBlocked),
		developerCall(mcp.ToolPublishChanges), developerCall(mcp.ToolRequestReview))
	pull := changeProposal(t, effects)
	heads := pushes(effects, developerBot)
	wantDistinct(t, "Developer App pushes", heads, 2)
	if pull.HeadSHA != heads[1] {
		t.Errorf("Change Proposal head = %s, want the resumed Developer's publication %s", pull.HeadSHA, heads[1])
	}
	wantInputs(t, admissions[1], 1, scenario.IssueInput(legacyIssue), scenario.PullRequestInput(legacyPull, heads[0]))

	resumed := lastOf(effects, labelAddedBy(baseline.Maintainer, legacyIssue, runLabel))
	opened := firstAfter(effects, -1, pullOpened)
	handoff := firstAfter(effects, opened, commentPosted(developerBot, legacyIssue))
	if opened < 0 || resumed < 0 || handoff < 0 || handoff > resumed {
		t.Errorf("mutation order: Change Proposal opened %d, Human Handoff comment %d, resume label %d; want the Human Handoff comment between them",
			opened+1, handoff+1, resumed+1)
	}
	if firstAfter(effects, resumed, labelRemoved(developerBot, legacyIssue, runLabel)) < 0 {
		t.Errorf("the Developer App did not consume %s after the maintainer resumed", runLabel)
	}
	wantStateOnBoth(t, effects, reviewingLabel, true)
}

// clarification-round-trip: the Developer's question is published on the
// Issue and the Issue waits for input; the maintainer's answer is
// acknowledged, ends the wait, and admits a second Developer Turn that
// receives the answer, assesses it, and opens the Change Proposal.
func checkClarificationRoundTrip(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, developerTurn)
	if want := []scenario.Input{scenario.IssueInput(legacyIssue)}; !reflect.DeepEqual(admissions[0].Inputs, want) {
		t.Errorf("first Developer inputs = %+v, want the Issue alone %+v", admissions[0].Inputs, want)
	}
	wantInputs(t, admissions[1], 1, scenario.IssueInput(legacyIssue), scenario.AnswerInput(answerCommentID(t, run)))
	wantCalls(t, run, developerCall(mcp.ToolRequestClarification), developerCall(mcp.ToolAssessHumanInput),
		developerCall(mcp.ToolResolveClarification), developerCall(mcp.ToolPublishChanges), developerCall(mcp.ToolOpenPR), developerCall(mcp.ToolRequestReview))

	issue := workItem(t, effects)
	want := []fakegithub.ProjectedComment{
		{Author: developerBot, Class: fakegithub.CommentOmnigrex},
		{Author: baseline.Maintainer, Class: fakegithub.CommentUnmarked},
		{Author: developerBot, Class: fakegithub.CommentOmnigrex},
	}
	if len(issue.Comments) < len(want) || !slices.Equal(issue.Comments[:len(want)], want) {
		t.Errorf("Issue comments = %+v, want the question, the answer, and its acknowledgment first %+v", issue.Comments, want)
	}
	waiting := firstAfter(effects, -1, labelAddedBy(developerBot, legacyIssue, waitingForInput))
	answered := firstAfter(effects, -1, commentPosted(baseline.Maintainer, legacyIssue))
	waitEnded := firstAfter(effects, answered, labelRemoved(developerBot, legacyIssue, waitingForInput))
	if waiting < 0 || answered < 0 || waitEnded < 0 || waiting > answered {
		t.Errorf("mutation order: %s shown %d, answer %d, wait ended %d; want the wait shown before the answer and ended after it",
			waitingForInput, waiting+1, answered+1, waitEnded+1)
	}
	if lastOf(effects, labelAdded(legacyPull, waitingForInput)) >= 0 {
		t.Errorf("%s was shown on the Change Proposal; it belongs on the Issue only", waitingForInput)
	}
	wantLabel(t, "Issue", issue.Labels, waitingForInput, false)
	wantStateOnBoth(t, effects, reviewingLabel, true)
}

// non-user-comment-not-an-answer: the answer command of a third-party App's
// bot, which is no Omnigrex App, is no answer: it is neither acknowledged
// nor admits a Turn, and the Issue keeps waiting for input while
// developing.
func checkNonUserCommentNotAnAnswer(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	wantTurns(t, effects, developerTurn)
	wantCalls(t, run, developerCall(mcp.ToolRequestClarification))
	wantNoChangeProposal(t, effects)
	issue := workItem(t, effects)
	want := []fakegithub.ProjectedComment{
		{Author: developerBot, Class: fakegithub.CommentOmnigrex},
		{Author: scenario.ThirdPartyApp + "[bot]", Class: fakegithub.CommentUnmarked},
	}
	if !slices.Equal(issue.Comments, want) {
		t.Errorf("Issue comments = %+v, want the question and the third-party bot's command, unanswered %+v", issue.Comments, want)
	}
	wantState(t, "Issue", issue.Labels, developingLabel)
	wantLabel(t, "Issue", issue.Labels, waitingForInput, true)
}

// closure-mid-activity: the Issue closed while the Developer's Turn was
// live, and legacy handled the closure while the Turn still ran: the
// closure stopped the Turn's mutation admission and its Runtime Process, so
// the Turn's hand-off to review never took effect. After the closure no
// Omnigrex App posts or edits a comment and nothing adds a developing,
// review, CI wait, PR-ready, or needs-human label: the activation's
// developing label was applied before the Turn acted and is only removed
// after the closure; no further Turn is admitted and no review submitted.
// The Workflow settled the closure and removed its labels from the Issue
// and the Change Proposal, which stays open (DIVERGENCES.md, Change
// Proposal left open on closure).
func checkClosureMidActivity(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	wantTurns(t, effects, developerTurn)
	calls := run.AgentCalls()
	if opening := []scriptedagent.Call{developerCall(mcp.ToolPublishChanges), developerCall(mcp.ToolOpenPR)}; len(calls) < 2 || !slices.Equal(calls[:2], opening) {
		t.Errorf("agent calls = %+v, want them to start with the Change Proposal's publication and opening", calls)
	}
	if len(calls) > 2 {
		for _, call := range calls[2:] {
			if call.Status == scriptedagent.Succeeded {
				t.Errorf("agent calls = %+v, want no call after the closure to succeed, %s did", calls, call.Tool)
			}
		}
	}

	issue := workItem(t, effects)
	if issue.State != "closed" {
		t.Errorf("Issue state = %q, want closed", issue.State)
	}
	closed := firstAfter(effects, -1, func(mutation fakegithub.Mutation) bool {
		return mutation.Actor == baseline.Maintainer && mutation.Method == "PATCH" && mutation.Details["state"] == "closed"
	})
	if opened := firstAfter(effects, -1, pullOpened); opened < 0 || closed < opened {
		t.Fatalf("mutation order: Change Proposal opened %d, Issue closed %d; want the closure inside the Turn after the opening", opened+1, closed+1)
	}
	for index := closed + 1; index < len(effects.Mutations); index++ {
		mutation := effects.Mutations[index]
		if mutation.Actor != developerBot && mutation.Actor != legacyReviewerBot {
			continue
		}
		for _, number := range []int{legacyIssue, legacyPull} {
			if commentPosted(mutation.Actor, number)(mutation) {
				t.Errorf("mutation %d %+v posts a comment after the closure (mutation %d)", index+1, mutation, closed+1)
			}
			for _, label := range []string{developingLabel, reviewingLabel, waitingForCI, prReadyLabel, needsHumanLabel} {
				if labelAdded(number, label)(mutation) {
					t.Errorf("mutation %d %+v adds %s after the closure (mutation %d)", index+1, mutation, label, closed+1)
				}
			}
		}
		if mutation.Method == "PATCH" && mutation.Path == repositoryPath("/issues/comments") {
			t.Errorf("mutation %d %+v edits a comment after the closure (mutation %d)", index+1, mutation, closed+1)
		}
		if reviewSubmitted(mutation) {
			t.Errorf("mutation %d %+v submits a review after the closure (mutation %d)", index+1, mutation, closed+1)
		}
	}

	pulls := effects.GitHub.PullRequests
	if len(pulls) != 1 || pulls[0].State != "open" || len(pulls[0].Reviews) != 0 || len(pulls[0].Comments) != 0 {
		t.Fatalf("Pull Requests = %+v, want the one Change Proposal open, without reviews and without a hand-off summary", pulls)
	}
	if len(issue.Comments) != 0 {
		t.Errorf("Issue comments = %+v, want none", issue.Comments)
	}
	for where, labels := range map[string][]string{"Issue": issue.Labels, "Change Proposal": pulls[0].Labels} {
		wantState(t, where, labels, "")
		wantLabel(t, where, labels, waitingForCI, false)
	}
}

// blocked-outcome-handoff: the blocked Developer hands the Work Item to a
// human with one Human Handoff comment on the Issue and no Change Proposal.
func checkBlockedOutcomeHandoff(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn)
	if want := []scenario.Input{scenario.IssueInput(legacyIssue)}; !reflect.DeepEqual(admissions[0].Inputs, want) {
		t.Errorf("Developer inputs = %+v, want the Issue alone %+v", admissions[0].Inputs, want)
	}
	wantCalls(t, run, developerCall(mcp.ToolReportBlocked))
	wantNoChangeProposal(t, effects)
	issue := workItem(t, effects)
	if want := []fakegithub.ProjectedComment{{Author: developerBot, Class: fakegithub.CommentOmnigrex}}; !slices.Equal(issue.Comments, want) {
		t.Errorf("Issue comments = %+v, want the one Human Handoff comment %+v", issue.Comments, want)
	}
	wantState(t, "Issue", issue.Labels, needsHumanLabel)
}

// infra-retry-limit: the crashed Turn is retried once as a second Developer
// Turn on the same inputs; the second crash exhausts the infrastructure
// retry limit and hands the Work Item to a human.
func checkInfraRetryLimit(t *testing.T, run *scenario.Run) {
	effects := run.Effects()
	admissions := wantTurns(t, effects, developerTurn, developerTurn)
	for index, admission := range admissions {
		if want := []scenario.Input{scenario.IssueInput(legacyIssue)}; !reflect.DeepEqual(admission.Inputs, want) {
			t.Errorf("Developer Turn %d inputs = %+v, want the Issue alone %+v", index+1, admission.Inputs, want)
		}
	}
	wantCalls(t, run)
	wantNoChangeProposal(t, effects)
	issue := workItem(t, effects)
	if want := []fakegithub.ProjectedComment{{Author: developerBot, Class: fakegithub.CommentOmnigrex}}; !slices.Equal(issue.Comments, want) {
		t.Errorf("Issue comments = %+v, want the one Human Handoff comment %+v", issue.Comments, want)
	}
	wantState(t, "Issue", issue.Labels, needsHumanLabel)
}

// A stop the legacy coordinator did not cause is no scripted ending: when
// the Runtime Process of a live Turn disappears without a closure, as if an
// operator removed its container, the execution worker's error reaches Step
// and fails the scenario instead of being absorbed like the closure's stop.
func TestLegacyFailsTheStepOnAStopWithoutClosure(t *testing.T) {
	failure := stepFailure(t, stoppingScenario(t, func(*scenario.Run, fakegithub.User) []scriptedagent.Intent {
		return []scriptedagent.Intent{
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting."),
			scriptedagent.Hook(scriptedagent.StopLiveTurn),
		}
	}), legacytarget.New(t))
	if !strings.Contains(failure, scriptedagent.ErrStopped.Error()) {
		t.Fatalf("Step failure = %q, want the unexplained stop %q to fail the Step", failure, scriptedagent.ErrStopped)
	}
}

// The legacy coordinator itself stops a live Turn without any closure: the
// hook moves the clock past the Turn's execution lease and lets the target
// act, so expired-Turn recovery fences the Turn and the stale Runtime
// Process stop worker stops its live process. The Turn has made no GitHub
// mutation yet, so recovery has nothing to reconcile. The target caused
// that stop, but no closure explains it, so the Step fails: only a
// closure's stop is an expected end of a live Turn.
func TestLegacyFailsTheStepWhenItStopsALiveTurnWithoutClosure(t *testing.T) {
	failure := stepFailure(t, stoppingScenario(t, func(run *scenario.Run, _ fakegithub.User) []scriptedagent.Intent {
		return []scriptedagent.Intent{scriptedagent.Hook(func(ctx context.Context) error {
			run.AdvanceClock(24 * time.Hour)
			return run.StepOthers(ctx)
		})}
	}), legacytarget.New(t))
	if !strings.Contains(failure, scriptedagent.ErrStopped.Error()) {
		t.Fatalf("Step failure = %q, want the recovery's stop of the live Turn %q to fail the Step", failure, scriptedagent.ErrStopped)
	}
}

// A closure does not explain a stop that came from outside: the Runtime
// Process of the live Turn disappears, as if an operator removed it, and
// only then does the target handle the Issue's closure. The Workflow is
// closed and its closure barrier records the process stopped, but the
// target did not stop it, so the Step fails.
func TestLegacyFailsTheStepOnAnOutsideStopDuringClosure(t *testing.T) {
	failure := stepFailure(t, stoppingScenario(t, func(run *scenario.Run, maintainer fakegithub.User) []scriptedagent.Intent {
		return []scriptedagent.Intent{
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting."),
			scriptedagent.Hook(func(ctx context.Context) error {
				if err := scriptedagent.StopLiveTurn(ctx); err != nil {
					return err
				}
				if err := run.GitHub().CloseIssue(maintainer, legacyIssue); err != nil {
					return err
				}
				return run.StepOthers(ctx)
			}),
		}
	}), legacytarget.New(t))
	if !strings.Contains(failure, scriptedagent.ErrStopped.Error()) {
		t.Fatalf("Step failure = %q, want the outside stop %q to fail the Step despite the closure", failure, scriptedagent.ErrStopped)
	}
}

// A closure's stop is absorbed only alone: any other failure of the same
// execution, such as a Runtime Process cleanup that fails, still fails the
// Step and shows in its failure.
func TestLegacyFailsTheStepOnAClosureStopWithAnotherFailure(t *testing.T) {
	cleanupFailure := errors.New("PROBE cleanup failed")
	factory := legacytarget.New(t)
	failing := func(environment scenario.Environment) (scenario.Target, error) {
		environment.Agent.FailCleanup(cleanupFailure)
		return factory(environment)
	}
	failure := stepFailure(t, baselineScenario(t, "closure-mid-activity"), failing)
	if !strings.Contains(failure, cleanupFailure.Error()) {
		t.Fatalf("Step failure = %q, want the closure stop's joined cleanup failure %q to fail the Step", failure, cleanupFailure)
	}
}

// stoppingScenario activates the Developer, whose Turn performs the intents
// script returns for the Run and the maintainer and would then hand off to
// review.
func stoppingScenario(t *testing.T, script func(*scenario.Run, fakegithub.User) []scriptedagent.Intent) scenario.Scenario {
	t.Helper()
	return scenario.Scenario{
		Name:  "stop-a-live-turn",
		Files: baselineScenario(t, "activation-to-pr").Files,
		Play: func(run *scenario.Run) {
			maintainer := run.User(baseline.Maintainer, fakegithub.Write)
			issue := run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting.")
			run.Script(baseline.Developer, append(script(run, maintainer), scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))...)
			run.AddLabel(maintainer, issue, legacySetup.StartLabel)
			run.Step()
		},
	}
}

// stepFailure plays played on target and returns the fatal failure of the
// driver, failing the test when the scenario played without one.
func stepFailure(t *testing.T, played scenario.Scenario, target scenario.TargetFactory) string {
	t.Helper()
	recorder := &fatalRecorder{TB: t}
	failure := recorder.failureOf(func() { scenario.Play(recorder, played, target) })
	if failure == "" {
		t.Fatalf("%s played without failing the Step", played.Name)
	}
	return failure
}
