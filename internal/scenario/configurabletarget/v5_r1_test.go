package configurabletarget_test

// Phase-two slice V5 review fix round 1: the correctness decisions D1 and D3
// to D12, and the integrity gaps G1, G3, G4, G5, and G8, of
// v5-r1-fixes.md, as scenarios on every readable target. D7 runs on
// PostgreSQL only (v5_r1_retention_integration_test.go), D8 and G6 on the
// composed memory target, which reads the prompt the agent receives
// (v5_r1_prompt_test.go). They are written before the fixes.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// changeProposalBranch is the head branch of the Work Item's Change
// Proposal.
const changeProposalBranch = "omnigrex/w-1"

// humanPush pushes a commit of its own to the Change Proposal's branch as
// user, outside any Turn, and returns its head.
func humanPush(run *scenario.Run, user fakegithub.User, file string) string {
	return run.PushBranch(user, changeProposalBranch, map[string]string{file: "Pushed by a human.\n"})
}

// retrying is a Hook that acts as humans while the Turn is live, and lets
// the target process what they caused, retrying past a delivery whose
// processing failed for a GitHub fault the scenario injected: the webhook
// processor retries such a delivery after its retry delay.
func retrying(run *scenario.Run, act func()) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		act()
		for range 4 {
			err := run.StepOthers(ctx)
			if err == nil || !strings.Contains(err.Error(), "GitHub operation failed") {
				return err
			}
			run.AdvanceClock(2 * time.Second)
		}
		return run.StepOthers(ctx)
	})
}

// stepTolerating steps the Run outside any Turn as Step does, except that
// a delivery whose processing failed for a GitHub fault the scenario
// injected does not fail the test: the webhook processor retries it.
func stepTolerating(t *testing.T, run *scenario.Run) {
	t.Helper()
	for range 4 {
		err := run.StepOthers(t.Context())
		if err == nil {
			return
		}
		if !strings.Contains(err.Error(), "GitHub operation failed") {
			t.Fatal(err)
		}
	}
}

// labelDeliveries returns the issues.labeled deliveries of label, in order.
func labelDeliveries(t *testing.T, run *scenario.Run, label string) []fakegithub.Delivery {
	t.Helper()
	var found []fakegithub.Delivery
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event == "issues" && delivery.Action == "labeled" && slices.Equal(labelsOf(t, delivery), []string{label}) {
			found = append(found, delivery)
		}
	}
	return found
}

// association returns the Work Item's Change Proposal association, if any.
func association(t *testing.T, item repository.WorkItem) (githubprovider.PullRequest, bool) {
	t.Helper()
	if len(item.ChangeProposal) == 0 {
		return githubprovider.PullRequest{}, false
	}
	pull, err := githubprovider.DecodePullRequest(item.ChangeProposal)
	if err != nil {
		t.Fatalf("decode the Change Proposal association: %v", err)
	}
	return pull, true
}

// appToken returns an installation token of the installed App slug.
func appToken(t *testing.T, run *scenario.Run, slug string) (*githubapi.APIClient, string) {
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
	return client, token.Token
}

// workItemMarker is an Omnigrex marker that names the Work Item, as the
// Developer App's Change Proposal body carries it.
func workItemMarker(t *testing.T, workItem string) string {
	t.Helper()
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: "copied"})
	if err != nil {
		t.Fatal(err)
	}
	return marker
}

// handOffWithoutProposal binds the Issue and lets development end without an
// outcome and without opening a Change Proposal, so the Work Item is in Human
// Handoff (NO_OUTCOME) with no Pull Request.
func handOffWithoutProposal(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
	t.Helper()
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
}

// D1: the dequeue stale check compares a queued request's revision with the
// live Change Proposal head, never with the head that the settling
// declaration verified. Development declares published at commit-1, which
// records the association; while its Turn is still live a maintainer
// requests changes on commit-1, which queues human_fix with that revision,
// and then pushes commit-2 to the Change Proposal. When development ends,
// commit-1 is no longer the head: human_fix and the review that
// proposal.published queued at commit-1 are dropped STALE_REVISION without
// running.
func TestTheDequeueStaleCheckUsesTheLiveChangeProposalHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."),
			meanwhile(run, func() {
				run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			}),
			meanwhile(run, func() { humanPush(run, maintainer, "human.txt") }),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		// Scripts for the stale requests, should they run.
		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want development only: human_fix and review were requested at commit-1, which the human's push replaced", stages)
		}
		attempt := mustRead(t, read).Attempts[0]
		for _, stage := range []string{"human_fix", "review"} {
			activations := activationsOf(attempt, stage)
			if len(activations) != 1 || activations[0].State != repository.ActivationEnded || activations[0].Dropped != repository.DropStaleRevision {
				t.Errorf("%s activations = %+v, want one dropped %s at dequeue", stage, activations, repository.DropStaleRevision)
			}
		}
	})
}

// D1 (nit): a reactivation applies the same stale check before it starts. The
// Attempt is COMPLETED; a maintainer pushes twice to the Change Proposal
// before Omnigrex processes either push. review, which reactivates on a
// push, starts a new Attempt for the first push, whose head commit-2 is no
// longer the Change Proposal's head when it is processed: that request is
// dropped, and review runs once, at the live head.
func TestAReactivationOfAStaleRevisionDoesNotRun(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5Workflow))
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}

		scriptApproval(run)
		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		first := humanPush(run, maintainer, "first.txt")
		live := humanPush(run, maintainer, "second.txt")
		run.Step()
		settle(run)

		if stages := admittedStages(run)[admitted:]; !slices.Equal(stages, []string{"review"}) {
			t.Errorf("admitted Stages after the pushes = %q, want review once: the first push's request is stale", stages)
		}
		item := mustRead(t, read)
		var ran []repository.Activation
		for _, attempt := range item.Attempts[1:] {
			for _, activation := range attempt.Activations {
				if activation.Revision == first && activation.Outcome != "" {
					t.Errorf("activation %+v of the first push's head %s ran, want it dropped as stale", activation, first)
				}
				if activation.Stage == "review" && activation.Outcome != "" {
					ran = append(ran, activation)
				}
			}
		}
		if len(ran) != 1 || ran[0].Head != live {
			t.Errorf("review activations that ran after the pushes = %+v, want one at the live head %s; Attempts %+v", ran, live, item.Attempts[1:])
		}
	})
}

// D3: a human trigger that the budget refuses records its occurrence in the
// save that hands the Attempt off, so a delivery of it that is processed
// again is recognised as already processed: it neither reactivates nor
// hands off again, and only its label's consumption is retried. redo
// reactivates; its budget is 1. A second work:redo while redo runs is
// refused (LIMIT_EXHAUSTED), and the removal of that label fails once, so
// the delivery is retried in Human Handoff; GitHub then redelivers it too.
// Neither starts a new Attempt, and the label is consumed.
func TestARetriedBudgetRefusalChangesNothingMore(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run, meanwhile(run, func() { run.AddLabel(maintainer, issue, redoLabel) }))
		scriptPublication(run, "Redid the greeting.", retrying(run, func() {
			run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodDelete, Path: "/repos/acme/widgets/issues/1/labels/" + redoLabel, Status: http.StatusBadGateway, Times: 1,
			})
			run.AddLabel(maintainer, issue, redoLabel)
		}))
		// A script for a new Attempt, should the retry start one.
		scriptPublication(run, "Redid the greeting again.")
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		deliveries := labelDeliveries(t, run, redoLabel)
		if len(deliveries) != 2 {
			t.Fatalf("work:redo deliveries = %d, want two", len(deliveries))
		}
		run.Redeliver(deliveries[1].ID)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "redo" {
			t.Errorf("Handoff = %+v, want the refused redo", attempt.Handoff)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "redo"}) {
			t.Errorf("admitted Stages = %q, want no Turn after the refusal", stages)
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, redoLabel) {
			t.Errorf("Issue labels = %q, want the refused %s consumed by the retry", labels, redoLabel)
		}
		if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
			t.Errorf("on_handoff comments = %q, want one: the retry hands off nothing again", bodies)
		}
	})
}

// D4: the Handoff records the interrupted activation, the one ACTIVE when
// the Attempt handed off, and omnigrex:run restarts its Stage. Development
// published, which started review; development's label action then failed
// for good (EFFECT_FAILED) before review's Turn was submitted. The resume
// restarts review, not development. When no activation was active or queued,
// such as after the Attempt's ending outcome, the resume restarts the Stage
// that owned the failed effect.
func TestAResumeAfterAnEffectFailureRestartsTheInterruptedActivation(t *testing.T) {
	t.Parallel()
	const maxTries = 8
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(effectFailureWorkflow))
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: maxTries,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffEffectFailed)
		review := activationsOf(attempt, "review")
		if len(review) != 1 {
			t.Fatalf("activations = %+v, want review started before the effect failed", attempt.Activations)
		}

		// Scripts for either Stage the resume may restart.
		scriptPublication(run, "Published the greeting again.")
		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || len(item.Attempts[1].Activations) == 0 {
			t.Fatalf("Attempts = %+v, want the resumed Attempt 2", item.Attempts)
		}
		if resumed := item.Attempts[1].Activations[0]; resumed.Stage != "review" {
			t.Errorf("resumed activation = %+v, want review, the activation the effect failure interrupted", resumed)
		}
		if stages := admittedStages(run)[admitted:]; !slices.Equal(stages, []string{"review"}) {
			t.Errorf("admitted Stages after the resume = %q, want review only", stages)
		}
	})
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(labelActions))
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: maxTries,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		wantHandoff(t, mustRead(t, read), repository.HandoffEffectFailed)

		scriptPublication(run, "Published the greeting again.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "development" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want Attempt 2 restarting development, the Stage of the failed effect, and COMPLETED", item.Attempts)
		}
	})
}

// D5: a Human Handoff of an activation whose Turn is unfinished stops the
// Turn, and refuses the Turn's mutations from then on; omnigrex:run is
// refused, with a receipt comment, until the Turn is finished. notes has the
// default budget of 1: a /omnigrex notes while polish runs, after notes ran,
// hands off (LIMIT_EXHAUSTED). The polish Turn then tries to publish and to
// comment, and the maintainer adds omnigrex:run: neither the publication nor
// the comment reaches GitHub, and no Attempt 2 starts while the Turn is live.
// Once it is finished, omnigrex:run restarts polish, the activation the
// refusal interrupted, not the refused notes, whose trigger is not replayed
// (V5 review fix round 2, E4).
func TestAHandoffStopsTheRunningTurnAndRefusesItsMutationsAndTheResume(t *testing.T) {
	t.Parallel()
	const late = "A comment from the handed-off Turn."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var head string
		var whileLive repository.WorkItem
		var receipts []string
		scriptProposal(run,
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex polish") }))
		scriptPublication(run, "Added the release notes.")
		// The handed-off polish Turn outlasts its stop, which has not landed
		// when it publishes and comments.
		run.Script(baseline.Developer,
			scriptedagent.OutlastStop(),
			scriptedagent.Hook(func(context.Context) error {
				head = pullRequestHead(run)
				return nil
			}),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			meanwhile(run, func() { run.AddLabel(maintainer, issue, legacyStartLabel) }),
			scriptedagent.Hook(func(ctx context.Context) error {
				item, err := read(ctx)
				whileLive, receipts = item, developerComments(t, run, legacyStartLabel)
				return err
			}),
			scriptedagent.PublishChanges("Polished the greeting after the handoff."),
			scriptedagent.Comment(late),
			scriptedagent.Finish(baseline.OutcomePublished, "Polished the greeting."))
		// The resumed polish' script, which a resume while the handed-off
		// Turn is live would take too early.
		scriptPublication(run, "Polished the greeting in Attempt 2.")
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if len(whileLive.Attempts) != 1 || whileLive.Attempts[0].State != repository.AttemptHumanHandoff {
			t.Fatalf("Attempts while the handed-off Turn was live = %+v, want Attempt 1 in Human Handoff and no Attempt 2", whileLive.Attempts)
		}
		handoff, polish := whileLive.Attempts[0].Handoff, activationsOf(whileLive.Attempts[0], "polish")
		if handoff == nil || handoff.Stage != "notes" || len(polish) != 1 || handoff.Interrupted != polish[0].ID {
			t.Errorf("Handoff = %+v, want the refused notes and the interrupted polish %+v", handoff, polish)
		}
		if len(receipts) != 1 {
			t.Errorf("Developer App comments on omnigrex:run while the Turn was live = %q, want one receipt refusing the resume", receipts)
		}
		if got := pullRequestHead(run); got != head {
			t.Errorf("Change Proposal head = %s, want %s: the handed-off Turn's publication is refused", got, head)
		}
		if bodies := developerComments(t, run, late); len(bodies) != 0 {
			t.Errorf("Developer App comments %q, want the handed-off Turn's comment refused", bodies)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 {
			t.Fatalf("Attempts = %+v, want only Attempt 1 before the Turn finished", item.Attempts)
		}
		stopped := slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool {
			return effect.Kind == "stop_turn"
		})
		if !stopped {
			t.Errorf("effects = %+v, want a stop_turn effect for the handed-off polish Turn", item.Effects)
		}

		if slices.Contains(issueLabelsOf(run), legacyStartLabel) {
			run.RemoveLabel(maintainer, issue, legacyStartLabel)
			run.Step()
		}
		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		item = mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "polish" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want Attempt 2 restarting the interrupted polish and COMPLETED", item.Attempts)
		}
		if stages := admittedStages(run)[admitted:]; !slices.Equal(stages, []string{"polish", "review"}) {
			t.Errorf("admitted Stages after the resume = %q, want polish and review: the refused notes is not replayed", stages)
		}
	})
}

// D5: the Reviewer's native review is a mutation of its Turn like any other:
// once a handoff ended the review activation, the review Turn's
// submit_review submits no review.
func TestAHandoffRefusesTheRunningReviewersReview(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		scriptPublication(run, "Added the release notes.")
		run.Script(baseline.Reviewer,
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			scriptedagent.Review(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."),
			scriptedagent.Finish(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		for _, mutation := range run.Effects().Mutations {
			if mutation.Actor == scenario.ReviewerApp+"[bot]" && mutation.Method == http.MethodPost && strings.HasSuffix(mutation.Path, "/reviews") {
				t.Errorf("Reviewer App mutation %+v, want no review from the handed-off review Turn", mutation)
			}
		}
	})
}

// pullRequestHead returns the head of the Change Proposal, Pull Request #2.
func pullRequestHead(run *scenario.Run) string {
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Number == pullRequest {
			return pull.HeadSHA
		}
	}
	return ""
}

// v5Fixing is a Workflow whose development publishes without ending the
// Attempt or activating a Stage, so the Attempt stays ACTIVE with nothing
// active, and whose human_fix runs on a maintainer's changes request, works
// on the Change Proposal, and may wait for an answer.
const v5Fixing = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  human_fix:
    profile: developer
    instructions: Address the changes a maintainer requested.
    inputs: [work_item, change_proposal]
    triggers:
      - github_pull_request_review: changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`

// D6: the head is frozen per Turn request at its first submission, not per
// activation. human_fix starts at the reviewed commit-1, pushes commit-2, and
// asks; the continuation after the answer works on commit-2, the head the
// earlier Turn pushed, not on commit-1.
func TestAContinuationWorksOnTheHeadItsActivationPushed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Fixing)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		run.Script(baseline.Developer,
			scriptedagent.PublishChanges("Wrote the greeting in English."),
			scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Waits) != 1 || !item.Waits[0].Open() {
			t.Fatalf("Work Item = %+v, want human_fix waiting", item)
		}

		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.PublishChanges("Kept the greeting in English."),
			scriptedagent.Finish(baseline.OutcomePublished, "Addressed the requested changes."))
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)

		want := []string{
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
			"profile=developer role=DEVELOPER stage=human_fix inputs=[issue #1, pull_request #2 at commit-1]",
			"profile=developer role=DEVELOPER stage=human_fix inputs=[issue #1, pull_request #2 at commit-2, answer-1]",
		}
		if lines := admissionLines(t, run); !slices.Equal(lines, want) {
			t.Errorf("admissions = %q, want %q: the continuation works on the head its activation pushed", lines, want)
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
	})
}

// D6: a closed Change Proposal is not worked on. Development declares
// published, and a maintainer closes the Pull Request before review starts:
// review's request hands the Attempt off with cause CHANGE_PROPOSAL_CHANGED
// instead of running a Turn on the closed Change Proposal.
func TestARequestOnAClosedChangeProposalHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v3Workflow))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."),
			scriptedagent.Hook(func(context.Context) error { return run.GitHub().ClosePullRequest(maintainer, pullRequest) }),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want no review of the closed Change Proposal", stages)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil {
			t.Fatalf("Attempts = %+v, want Attempt 1 in Human Handoff", item.Attempts)
		}
		// V5 review fix round 2, H2: the cause is the CI gate's for a changed
		// Change Proposal, which names no effect, and the detail says why.
		review := activationsOf(item.Attempts[0], "review")
		want := repository.Handoff{
			Cause: repository.HandoffChangeProposalChanged, Detail: "Pull Request #2 was closed. No Turn works on it.",
		}
		if handoff := *item.Attempts[0].Handoff; handoff.Cause != want.Cause || handoff.Detail != want.Detail || handoff.Effect != "" || len(review) != 1 || handoff.Activation != review[0].ID {
			t.Errorf("Handoff of the closed Change Proposal = %+v, want %s on review with the detail %q and no effect", handoff, want.Cause, want.Detail)
		}
	})
}

// D9: a trigger label is consumed once its activation starts (plan section
// 3.5), and also when its queued request is superseded. work:notes, added
// while development runs, queues notes and stays on the Issue while it is
// queued; /omnigrex notes then supersedes that request, which consumes the
// label. The command's request runs.
func TestATriggerLabelIsConsumedWhenItsActivationStartsOrIsDropped(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var queued, superseded []string
		var pending repository.WorkItem
		scriptProposal(run,
			meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }),
			scriptedagent.Hook(func(ctx context.Context) error {
				item, err := read(ctx)
				pending, queued = item, issueLabelsOf(run)
				return err
			}),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			scriptedagent.Hook(func(context.Context) error {
				superseded = issueLabelsOf(run)
				return nil
			}))
		var duringNotes []string
		scriptPublication(run, "Added the release notes.", scriptedagent.Hook(func(context.Context) error {
			duringNotes = issueLabelsOf(run)
			return nil
		}))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if notes := activationsOf(pending.Attempts[0], "notes"); len(notes) != 1 || notes[0].State != repository.ActivationPending {
			t.Fatalf("notes activations while development ran = %+v, want one PENDING", notes)
		}
		if !slices.Contains(queued, notesLabel) {
			t.Errorf("Issue labels while notes was queued = %q, want %s kept until its activation starts", queued, notesLabel)
		}
		if slices.Contains(superseded, notesLabel) || slices.Contains(duringNotes, notesLabel) {
			t.Errorf("Issue labels after the supersession %q and while notes ran %q, want %s consumed", superseded, duringNotes, notesLabel)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "notes", "review"}) {
			t.Errorf("admitted Stages = %q, want notes once", stages)
		}
	})
}

// v5Redo is a Workflow whose development ends the Attempt and whose redo
// runs on the label work:redo; reactivating makes the trigger reactivate.
func v5Redo(reactivating bool) string {
	trigger := "      - github_label: work:redo\n"
	if reactivating {
		trigger += "        reactivates: true\n"
	}
	return "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
  redo:
    profile: developer
    instructions: Redo the Change Proposal from scratch.
    inputs: [work_item]
    triggers:
` + trigger + `    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`
}

// D10: for a finished Attempt, a trigger's reactivates is evaluated against
// the Definition at the current default branch, the one the new Attempt
// would snapshot, not against the finished Attempt's snapshot. A maintainer
// who makes work:redo reactivating after the Attempt COMPLETED gets a new
// Attempt; one who removes reactivates gets none, and the label stays.
func TestAFinishedAttemptMatchesTriggersOnTheDefaultBranchDefinition(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ before, after bool }{
		"reactivates added":   {false, true},
		"reactivates removed": {true, false},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v5Redo(tc.before))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
					t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
				}
				run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": v5Redo(tc.after)})

				scriptPublication(run, "Redid the greeting.")
				run.AddLabel(maintainer, issue, redoLabel)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				if tc.after {
					if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "redo" || item.Attempts[1].State != repository.AttemptCompleted {
						t.Errorf("Attempts = %+v, want Attempt 2 at redo, COMPLETED: the default branch's work:redo reactivates", item.Attempts)
					}
					return
				}
				if len(item.Attempts) != 1 {
					t.Errorf("Attempts = %+v, want no Attempt 2: the default branch's work:redo no longer reactivates", item.Attempts)
				}
				if labels := issueLabelsOf(run); !slices.Contains(labels, redoLabel) {
					t.Errorf("Issue labels = %q, want the ignored %s left alone", labels, redoLabel)
				}
			})
		})
	}
}

// D11: a /omnigrex command that no Stage subscribes to keeps the collaboration
// feedback it got before V5, and a command line with more than one space
// after /omnigrex is the same trigger command as with one.
func TestAnUnknownCommandGetsTheCollaborationFeedback(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var feedback []string
		scriptProposal(run,
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex frobnicate") }),
			scriptedagent.Hook(func(context.Context) error {
				feedback = developerComments(t, run, "/omnigrex steer")
				return nil
			}),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex  notes") }))
		scriptPublication(run, "Added the release notes.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if len(feedback) != 1 || !strings.Contains(feedback[0], "Please include a short target") {
			t.Errorf("Developer App feedback to /omnigrex frobnicate = %q, want the collaboration feedback of an invalid command", feedback)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "notes", "review"}) {
			t.Errorf("admitted Stages = %q, want notes for /omnigrex  notes", stages)
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
	})
}

// v5Reactivating is v5Triggers whose human_fix also reactivates.
var v5Reactivating = strings.Replace(v5Triggers,
	"      - github_pull_request_review: changes_requested\n",
	"      - github_pull_request_review: changes_requested\n        reactivates: true\n", 1)

// D12: github_push and github_pull_request_review match only the Work Item's
// associated Change Proposal. In Human Handoff before any Change Proposal
// was associated, a maintainer's push to omnigrex/w-1 reactivates
// nothing, though review reactivates on a push; nor does a changes request
// on a Pull Request that a human opened on omnigrex/w-1 with the Work
// Item's marker copied into it, though human_fix reactivates on one.
func TestPushAndReviewTriggersNeedTheAssociatedChangeProposal(t *testing.T) {
	t.Parallel()
	t.Run("push", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, v3Files(v5Workflow))
			handOffWithoutProposal(t, run, maintainer, issue, read)
			scriptApproval(run)
			wantNothingMoreFrom(t, run, read, "a push without an associated Change Proposal", func() { humanPush(run, maintainer, "human.txt") })
		})
	})
	t.Run("review", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Reactivating)
			handOffWithoutProposal(t, run, maintainer, issue, read)
			humanPush(run, maintainer, "human.txt")
			number, err := run.GitHub().OpenPullRequest(maintainer, changeProposalBranch, "main", "Add a greeting", "Copied.\n\n"+workItemMarker(t, mustRead(t, read).ID))
			if err != nil {
				t.Fatal(err)
			}
			run.Step()
			scriptPublication(run, "Addressed the requested changes.")
			wantNothingMoreFrom(t, run, read, "a review of a Pull Request that is not the associated Change Proposal", func() {
				run.SubmitReview(maintainer, number, githubapi.ReviewRequestChanges, "Please use English.")
			})
		})
	})
}

// G1: no actor but a GitHub User fires a trigger, whatever its permission,
// and none of Omnigrex's Apps does, even one that a delivery reports as a
// User. The Developer and Reviewer Apps, a third-party App, and an
// Organization have write permission; their labels and commands are
// ignored, and so is a labeled event whose sender is the Developer App's
// bot account reported with type User.
func TestTriggersOfWritePermittedNonUsersAndOmnigrexAppsAreIgnored(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5LabelledPolish)
		for _, app := range []string{scenario.DeveloperApp, scenario.ReviewerApp, scenario.ThirdPartyApp} {
			if err := run.GitHub().AddAppCollaborator(app, fakegithub.Write); err != nil {
				t.Fatal(err)
			}
		}
		organization := run.GitHub().AddOrganization("acme-org", fakegithub.Write)
		scriptProposal(run, meanwhile(run, func() {
			addLabelAsApp(t, run, scenario.ThirdPartyApp, issue, notesLabel)
			run.BotComment(scenario.ThirdPartyApp, issue, "/omnigrex polish")
			if err := run.GitHub().AddLabel(organization, issue, redoLabel); err != nil {
				t.Error(err)
			}
			if err := run.GitHub().Comment(organization, issue, "/omnigrex polish"); err != nil {
				t.Error(err)
			}
			addLabelAsApp(t, run, scenario.DeveloperApp, issue, polishLabel)
		}), meanwhile(run, func() { deliverAsUser(t, run, polishLabel) }))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want development and review only", stages)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 2 {
			t.Errorf("Attempts = %+v, want one Attempt with two activations", item.Attempts)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, notesLabel) || !slices.Contains(labels, redoLabel) || !slices.Contains(labels, polishLabel) {
			t.Errorf("Issue labels = %q, want the labels of the Apps and the Organization left alone", labels)
		}
	})
}

// polishLabel is the label on which v5LabelledPolish's polish also runs.
const polishLabel = "work:polish"

// v5LabelledPolish is v5Triggers whose polish also runs on the label
// work:polish.
var v5LabelledPolish = strings.Replace(v5Triggers,
	"      - omnigrex_action: polish\n        description: Runs polish.\n",
	"      - omnigrex_action: polish\n        description: Runs polish.\n      - github_label: work:polish\n", 1)

// deliverAsUser delivers the last labeled event of label again, under a new
// delivery ID, with its sender reported as a User of the same identity.
func deliverAsUser(t *testing.T, run *scenario.Run, label string) {
	t.Helper()
	deliveries := labelDeliveries(t, run, label)
	if len(deliveries) == 0 {
		t.Fatalf("no labeled delivery of %s", label)
	}
	delivery := deliveries[len(deliveries)-1]
	var payload map[string]any
	if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	sender, _ := payload["sender"].(map[string]any)
	if sender == nil || !strings.HasSuffix(fmt.Sprint(sender["login"]), "[bot]") {
		t.Fatalf("sender of %s = %v, want an App's bot account", delivery.ID, payload["sender"])
	}
	sender["type"] = "User"
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if status := run.Deliver(fakegithub.Delivery{ID: "d0000000-0000-4000-8000-999999999999", Event: delivery.Event, Action: delivery.Action, Payload: encoded}); status >= http.StatusBadRequest {
		t.Fatalf("deliver the relabeled event: HTTP %d", status)
	}
}

// v5Polishing is a Workflow in which polish runs on a command and publishes
// without an event, while development's publication queues review.
const v5Polishing = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: polish
        description: Runs polish.
    outcomes:
      published:
        kind: change_proposal_published
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// G3 (decision 4 of the V5 tests): the stale check applies to emitted
// events and to human requests alike. Development's proposal.published,
// emitted at commit-1, queues review behind a polish requested while
// development ran; polish publishes commit-2, so review is dropped
// STALE_REVISION. And a changes request on commit-1 that arrives while no
// activation is active, after a human pushed commit-2, is dropped against
// the live head.
func TestStaleRequestsOfEmittedEventsAndOfAnIdleAttemptAreDropped(t *testing.T) {
	t.Parallel()
	t.Run("emitted event", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Polishing)
			scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex polish") }))
			scriptPublication(run, "Polished the greeting.")
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)

			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "polish"}) {
				t.Errorf("admitted Stages = %q, want no review of commit-1 after polish published commit-2", stages)
			}
			review := activationsOf(mustRead(t, read).Attempts[0], "review")
			if len(review) != 1 || review[0].Dropped != repository.DropStaleRevision || review[0].Revision == "" {
				t.Errorf("review activations = %+v, want one at commit-1, dropped %s", review, repository.DropStaleRevision)
			}
		})
	})
	t.Run("idle Attempt", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Fixing)
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)

			scriptPublication(run, "Addressed the requested changes.")
			run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			humanPush(run, maintainer, "human.txt")
			run.Step()
			settle(run)

			if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
				t.Errorf("admitted Stages = %q, want no human_fix of the replaced commit-1", stages)
			}
			fix := activationsOf(mustRead(t, read).Attempts[0], "human_fix")
			if len(fix) != 1 || fix[0].Dropped != repository.DropStaleRevision {
				t.Errorf("human_fix activations = %+v, want one dropped %s", fix, repository.DropStaleRevision)
			}
		})
	})
}

// G4: a human trigger over its Stage's budget runs the Stage's
// on_limit_exhausted hook, and the Handoff names the refused Stage, which
// omnigrex:run restarts in Attempt 2 when the refusal interrupted no
// activation (decision 6 of the V5 tests). The Attempt is ACTIVE with
// nothing active after notes published when a second /omnigrex notes
// arrives. A refusal while another activation is ACTIVE restarts that
// activation instead (V5 review fix round 2, E4,
// TestAHandoffStopsTheRunningTurnAndRefusesItsMutationsAndTheResume).
func TestAHumanTriggerOverItsBudgetRunsTheLimitHookAndResumesTheRefusedStage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5IdleNotes)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		scriptPublication(run, "Added the release notes.")
		run.Comment(maintainer, issue, "/omnigrex notes")
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptActive || slices.ContainsFunc(item.Attempts[0].Activations, func(activation repository.Activation) bool {
			return activation.State != repository.ActivationEnded
		}) {
			t.Fatalf("Attempts = %+v, want Attempt 1 ACTIVE with nothing active after notes", item.Attempts)
		}
		run.Comment(maintainer, issue, "/omnigrex notes")
		run.Step()
		settle(run)

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "notes" || attempt.Handoff.Interrupted != "" {
			t.Errorf("Handoff = %+v, want it to name the refused notes and no interrupted activation", attempt.Handoff)
		}
		if bodies := developerComments(t, run, "The release notes reached their limit."); len(bodies) != 1 {
			t.Errorf("on_limit_exhausted comments = %q, want one", bodies)
		}

		run.Script(baseline.Developer, scriptedagent.PublishChanges("Added the release notes again."), scriptedagent.Finish("done", "Added the release notes again."))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "notes" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want Attempt 2 restarting notes, COMPLETED", item.Attempts)
		}
	})
}

// G5: a resume adopts only the one open Pull Request of omnigrex/w-1
// that the Developer App opened with the Work Item's marker. A closed one,
// a Developer App's one with another Work Item's marker, and a maintainer's
// one with the Work Item's marker copied are not adopted: the Work Item has
// no Change Proposal association after the resume.
func TestAResumeAdoptsOnlyTheDeveloperAppsOpenMarkedPullRequest(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, read workItemReader){
		"closed": func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, _ workItemReader) {
			if err := run.GitHub().ClosePullRequest(maintainer, pullRequest); err != nil {
				t.Fatal(err)
			}
		},
		"with another Work Item's marker": func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, _ workItemReader) {
			humanPush(run, maintainer, "human.txt")
			client, token := appToken(t, run, scenario.DeveloperApp)
			if _, err := client.OpenPullRequest(t.Context(), token, scenario.Owner, scenario.Repository, githubapi.OpenPullRequestRequest{
				Title: "Add a greeting", Body: "Another Work Item's.", Head: changeProposalBranch, Base: "main",
				IssueNumber: workItem, Marker: workItemMarker(t, "00000000-0000-4000-8000-000000000001"),
			}); err != nil {
				t.Fatal(err)
			}
		},
		"by a maintainer": func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, read workItemReader) {
			humanPush(run, maintainer, "human.txt")
			if _, err := run.GitHub().OpenPullRequest(maintainer, changeProposalBranch, "main", "Add a greeting", "Copied.\n\n"+workItemMarker(t, mustRead(t, read).ID)); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
				if name == "closed" {
					handOffDevelopment(t, run, maintainer, issue, read)
				} else {
					handOffWithoutProposal(t, run, maintainer, issue, read)
				}
				prepare(t, run, maintainer, read)
				run.Step()

				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Still blocked."))
				run.AddLabel(maintainer, issue, legacyStartLabel)
				run.Step()
				settle(run)
				item := mustRead(t, read)
				if len(item.Attempts) != 2 {
					t.Fatalf("Attempts = %+v, want the resumed Attempt 2", item.Attempts)
				}
				if adopted, found := association(t, item); found {
					t.Errorf("Change Proposal association = %+v, want none adopted", adopted)
				}
			})
		})
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		handOffDevelopment(t, run, maintainer, issue, read)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Still blocked."))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		if adopted, found := association(t, mustRead(t, read)); !found || adopted.Number != pullRequest {
			t.Errorf("Change Proposal association = %+v (%t), want the Developer App's open marked Pull Request #%d adopted", adopted, found, pullRequest)
		}
	})
}

// G8: a trigger label whose removal failed when its activation started is
// removed by the removal's retry, and a GitHub redelivery of its delivery,
// which intake deduplicates by delivery ID, creates no second request. notes
// runs once, its label is consumed, and the Attempt has one notes
// activation. A label is no longer removed while its delivery is processed
// (D9), so no processor retry of such a delivery reaches the occurrence
// guard, requested(), here: TestARetriedBudgetRefusalChangesNothingMore
// covers that guard through a refused request, whose label is removed while
// its delivery is processed, and v5_r2_composed_test.go through a queued
// one (V5 review fix round 2).
func TestARetriedTriggerAfterAFailedLabelRemovalRequestsOnce(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodDelete, Path: "/repos/acme/widgets/issues/1/labels/" + notesLabel, Status: http.StatusBadGateway, Times: 1,
		})
		scriptProposal(run, retrying(run, func() { run.AddLabel(maintainer, issue, notesLabel) }), scriptedagent.Hook(func(ctx context.Context) error {
			for _, delivery := range labelDeliveries(t, run, notesLabel) {
				run.Redeliver(delivery.ID)
			}
			return run.StepOthers(ctx)
		}))
		scriptPublication(run, "Added the release notes.")
		scriptPublication(run, "Added the release notes twice.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "notes", "review"}) {
			t.Errorf("admitted Stages = %q, want notes once", stages)
		}
		item := mustRead(t, read)
		if notes := activationsOf(item.Attempts[0], "notes"); len(notes) != 1 {
			t.Errorf("notes activations = %+v, want one request for the one labeled occurrence", notes)
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, notesLabel) {
			t.Errorf("Issue labels = %q, want %s consumed after the retry", labels, notesLabel)
		}
		if item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
	})
}
