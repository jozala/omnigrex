package configurabletarget_test

// Phase-two slice V5 (plan sections 3.5, 3.9, 3.10, and 3.11; Q4, Q11, Q12,
// Q15, Q16, Q17): human triggers, the activation queue, and resume. The
// scenarios run on every target (memory, and postgres in the integration
// tier) through signed webhooks into the real handler; a scenario that reads
// the Work Item runs on every readable target. They are written from the
// plan before the implementation.
//
// The Definition vocabulary is the one of
// internal/coordinator/definition/v5_test.go, the webhook normalization the
// one of internal/github/webhook/v5_normalize_test.go, and the queue's
// repository API the one of
// internal/coordinator/repository/repositorytest/queue.go.
//
// Expected behaviour of the targets, beside V3's (v3_test.go) and V6's
// (v6_test.go):
//
//   - A human trigger fires only for an actor whose repository permission
//     is at least the trigger's actor policy (write by default; maintain or
//     admin when configured), who is a GitHub User, and who is none of
//     Omnigrex's Apps (Q16). Any other actor's label, command, review, or
//     push causes no Omnigrex effect at all: no activation, no label
//     removal, no comment.
//   - github_label fires when the label is added to the Work Item's Issue,
//     never for a label that was there before (edge-triggered); once the
//     activation starts, or its queued request is dropped, the Developer App
//     removes the label (consumed), so adding it again fires again (V5
//     review fix round 1, D9).
//   - the command of an omnigrex_action fires on a new comment whose first line is
//     "/omnigrex <name>"; it gets no receipt comment (a receipt is the
//     clarification adapter's, D8).
//   - github_pull_request_review and github_push fire on the Work Item's
//     Change Proposal only, and their request carries the reviewed commit or
//     the pushed head as its revision, which is the change_proposal input.
//   - The queue (Q15): at most one activation is active; a request while one
//     is active is queued PENDING in FIFO order behind it, including while
//     the active activation waits for a human answer (V6). A newly queued
//     request for a Stage supersedes an older queued request for that
//     Stage: the older one ends dropped SUPERSEDED, and the new one takes its
//     own place at the end of the queue. At dequeue, a request whose
//     revision is no longer the Change Proposal's head ends dropped
//     STALE_REVISION, and the next one starts. A dropped activation never
//     ran and consumes no Stage budget. A request that would exceed its
//     Stage's budget is refused (BUDGET_EXHAUSTED) and hands off
//     (LIMIT_EXHAUSTED), as V3's events do.
//   - Outside an active Attempt, in Human Handoff or COMPLETED, a trigger
//     without reactivates is ignored; a trigger with reactivates: true
//     starts a new Attempt at its own Stage (Q12).
//   - omnigrex:run, added by an actor with write permission or above while
//     the Work Item is in Human Handoff, resumes the interrupted activation
//     in a new Attempt: the same Stage, the same Participant, a new
//     activation with a fresh budget (budgets are per Attempt, Q11), from
//     the snapshot of the default branch's Definition at that time (Q8). The
//     Developer App removes omnigrex:run (consumed). The interrupted
//     activation is the one the Handoff names, or, for LIMIT_EXHAUSTED, the
//     refused Stage's. While the Attempt is ACTIVE, waiting or not, an
//     authorized omnigrex:run has no effect but its consumption: the
//     Developer App removes it, so no later Human Handoff resumes from a
//     stale label (decision 1 of the V5 tests). On a COMPLETED Attempt it
//     starts a new Attempt (Q28, slice V11, v11_test.go).
//   - After the Work Item's Participant retention was collected, a resume
//     gives the Participant a new identity with a fresh Agent Session, and
//     the resumed Turn receives the Human Handoff record and the Change
//     Proposal as inputs (decision 8 of the V5 tests).
//   - A new Attempt removes every Omnigrex label the previous Attempt
//     projected, under the names the previous Attempt's snapshot and
//     settings gave them, and projects its own (V3 carry-over 3).

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// v5Workflow is v3Workflow whose review Stage also runs on a push to the
// Change Proposal, and starts a new Attempt for one after the Attempt ended:
// stale-review-on-push.
var v5Workflow = strings.Replace(v3Workflow,
	"      - omnigrex_event: fix.published\n",
	"      - omnigrex_event: fix.published\n      - github_push: change_proposal\n        reactivates: true\n", 1)

// v5ResumeWorkflow is one development Stage whose published outcome ends the
// Attempt, with the legacy Human Handoff comment: handoff-and-resume.
const v5ResumeWorkflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// v5Triggers subscribes Stages to every human trigger kind. development
// starts the Attempt and may wait for an answer; review runs on every
// publication and ends the Attempt; human_fix addresses a human's requested
// changes; notes and polish run on commands (notes also on the label
// work:notes) and publish; redo runs on the label work:redo, also from Human
// Handoff or COMPLETED, or on a command, and ends the Attempt.
const v5Triggers = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
      needs_input:
        kind: needs_human_input
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    status: {github_label: omnigrex:reviewing}
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
  human_fix:
    profile: developer
    instructions: Address the changes a maintainer requested.
    inputs: [work_item, change_proposal]
    triggers:
      - github_pull_request_review: changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: notes
        description: Runs notes.
      - github_label: work:notes
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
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
        actions:
          - omnigrex_event: fix.published
  redo:
    profile: developer
    instructions: Redo the Change Proposal from scratch.
    inputs: [work_item]
    triggers:
      - github_label: work:redo
        reactivates: true
      - omnigrex_action: redo
        description: Runs redo.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

const (
	notesLabel = "work:notes"
	redoLabel  = "work:redo"
	// maintain is the GitHub repository permission between write and
	// admin, which the fake reports as the collaborator's role.
	maintain = fakegithub.Maintain
)

// v5Setup is the setup of V5's baseline scenarios with definition.
func v5Setup(definition string) baseline.Setup {
	return baseline.Setup{
		StartLabel:  bindingLabelX,
		ResumeLabel: legacyStartLabel,
		Files: map[string]string{
			".omnigrex/team/developer.md": developerProfile,
			".omnigrex/team/reviewer.md":  reviewerProfile,
			".omnigrex/workflows/x.yaml":  withStates(noticeOnly(definition), legacyStates),
		},
	}
}

func v5BaselineScenario(t *testing.T, name, definition string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(v5Setup(definition)) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// TestV5Baseline plays stale-review-on-push and handoff-and-resume on every
// target: V5's specified transcripts, with the order of Omnigrex label
// changes and comments within a run of them free (DIVERGENCES entry 6).
// handoff-and-resume is also compared with its legacy golden under the
// reviewed V5 scope rules of v5_parity_test.go; stale-review-on-push is
// compared with its legacy golden on the CI-gated Workflow
// (TestV5StaleReviewOnPushWithTheCIGate), as V4 moved review-approve's.
func TestV5Baseline(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ definition, specified string }{
		"stale-review-on-push": {v5Workflow, v5StaleReviewOnPush},
		"handoff-and-resume":   {v5ResumeWorkflow, v5HandoffAndResume},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.Play(t, v5BaselineScenario(t, name, tc.definition), observedOn(t, target))
				if got, want := v3Scoped(t, "V5 replay", run.Transcript(), nil), v3Scoped(t, "V5 transcript", []byte(tc.specified), nil); string(got) != string(want) {
					t.Errorf("transcript, Omnigrex label changes and comments canonical within each run:\n%s\nwant:\n%s", got, want)
				}
				if name == "handoff-and-resume" {
					compareV5WithLegacyGolden(t, name, run.Transcript())
				}
			})
		})
	}
}

// TestV5StaleReviewOnPushWithTheCIGate plays stale-review-on-push on
// v5GatedOnPush, whose CI gate reproduces the legacy CI ordering: V5's
// specified transcript, and the legacy golden under V4's scope rules, with
// the check runs compared in place. The push starts Attempt 2 at the CI
// gate, a github_checks Stage, which has no Participant.
func TestV5StaleReviewOnPushWithTheCIGate(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run := scenario.Play(t, v5BaselineScenario(t, "stale-review-on-push", v5GatedOnPush), observedOn(t, target))
		if got, want := v3Scoped(t, "V5 replay", run.Transcript(), nil), v3Scoped(t, "V5 transcript", []byte(v5GatedStaleReviewOnPush), nil); string(got) != string(want) {
			t.Errorf("transcript, Omnigrex label changes and comments canonical within each run:\n%s\nwant:\n%s", got, want)
		}
		compareV5WithLegacyGolden(t, "stale-review-on-push", run.Transcript())
	})
}

// v5Run starts a readable Run of definition with the default settings.
func v5Run(t *testing.T, target readableTarget, definition string) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	return readableRun(t, target, workflowFile(definition))
}

// meanwhile is a Hook that acts as humans while the Turn is live, and lets
// the target process what they caused.
func meanwhile(run *scenario.Run, act func()) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		act()
		return run.StepOthers(ctx)
	})
}

// scriptPublication scripts a Developer Turn that publishes to the Change
// Proposal and declares published.
func scriptPublication(run *scenario.Run, summary string, hooks ...scriptedagent.Intent) {
	intents := append(slices.Clone(hooks), scriptedagent.PublishChanges(summary), scriptedagent.Finish(baseline.OutcomePublished, summary))
	run.Script(baseline.Developer, intents...)
}

func scriptApproval(run *scenario.Run, hooks ...scriptedagent.Intent) {
	run.Script(baseline.Reviewer, append(slices.Clone(hooks), scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))...)
}

// appMutations counts the mutations by any App so far.
func appMutations(run *scenario.Run) int {
	count := 0
	for _, mutation := range run.Effects().Mutations {
		if strings.HasSuffix(mutation.Actor, "[bot]") && mutation.Actor != "github-actions[bot]" {
			count++
		}
	}
	return count
}

// wantNothingMoreFrom checks that what act causes has no Omnigrex effect:
// no admission and no mutation by an App, and the Work Item unchanged.
func wantNothingMoreFrom(t *testing.T, run *scenario.Run, read workItemReader, what string, act func()) {
	t.Helper()
	admissions, mutations, before := len(run.Effects().Admissions), appMutations(run), mustRead(t, read)
	act()
	run.Step()
	settle(run)
	if got := len(run.Effects().Admissions); got != admissions {
		t.Errorf("%s: admissions grew from %d to %d, want no Turn", what, admissions, got)
	}
	if got := appMutations(run); got != mutations {
		t.Errorf("%s: App mutations grew from %d to %d, want no Omnigrex effect", what, mutations, got)
	}
	after := mustRead(t, read)
	if len(after.Attempts) != len(before.Attempts) || len(after.Attempts[len(after.Attempts)-1].Activations) != len(before.Attempts[len(before.Attempts)-1].Activations) {
		t.Errorf("%s: Attempts %+v, want them as before %+v", what, after.Attempts, before.Attempts)
	}
}

// handOffDevelopment binds the Issue and lets development end without an
// outcome after it opened the Change Proposal, so the Work Item is in Human
// Handoff (NO_OUTCOME).
func handOffDevelopment(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
	t.Helper()
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
}

// redirect-reactivation: in Human Handoff, a trigger without reactivates is
// ignored, and a reactivating trigger of another Stage starts a new Attempt
// at that Stage (Q12). The new Attempt removes the Human Handoff label and
// consumes the trigger label; its Stage's outcome completes it.
func TestRedirectReactivation(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		handOffDevelopment(t, run, maintainer, issue, read)

		wantNothingMoreFrom(t, run, read, "a non-reactivating label in Human Handoff", func() { run.AddLabel(maintainer, issue, notesLabel) })
		wantNothingMoreFrom(t, run, read, "a non-reactivating command in Human Handoff", func() { run.Comment(maintainer, issue, "/omnigrex polish") })

		scriptPublication(run, "Redid the greeting.")
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "redo"}) {
			t.Fatalf("admitted Stages = %q, want development, then redo in the new Attempt", stages)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want Attempt 1 in Human Handoff and Attempt 2 COMPLETED", item.Attempts)
		}
		second := item.Attempts[1]
		if second.Number != 2 || len(second.Activations) != 1 || second.Activations[0].Stage != "redo" || second.Activations[0].Outcome != baseline.OutcomePublished {
			t.Errorf("Attempt 2 = %+v, want one redo activation, ended published", second)
		}
		if second.Activations[0].Participant != item.Attempts[0].Activations[0].Participant {
			t.Errorf("redo Participant %q, development Participant %q, want the one developer Participant", second.Activations[0].Participant, item.Attempts[0].Activations[0].Participant)
		}
		labels := issueLabelsOf(run)
		if !slices.Contains(labels, completedLabel) || slices.Contains(labels, humanHandoffLabel) || slices.Contains(labels, redoLabel) {
			t.Errorf("Issue labels = %q, want COMPLETED, without the Human Handoff label and the consumed %s", labels, redoLabel)
		}
		if !slices.Contains(labels, notesLabel) {
			t.Errorf("Issue labels = %q, want the ignored %s left as the human added it", labels, notesLabel)
		}
	})
}

// unauthorized-command-ignored: a trigger command fires only for a User with
// write permission (Q16; an action has no actor policy, UI-Q11). A read-only
// collaborator's command, a third-party App's, and an Omnigrex App's are
// ignored with no receipt and no Turn; the maintainer's notes command and a
// maintain collaborator's redo command run.
func TestUnauthorizedCommandIgnored(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		reader := run.User("bob", fakegithub.Read)
		scriptProposal(run, meanwhile(run, func() {
			run.Comment(reader, issue, "/omnigrex notes")
			run.BotComment(scenario.ThirdPartyApp, issue, "/omnigrex notes")
			run.BotComment(scenario.DeveloperApp, issue, "/omnigrex notes")
			run.BotComment(scenario.ReviewerApp, issue, "/omnigrex polish")
			run.Comment(reader, issue, "/omnigrex redo")
		}))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want development and review only: every command was unauthorized", stages)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 2 {
			t.Errorf("Attempts = %+v, want one COMPLETED Attempt with the development and review activations only", item.Attempts)
		}
		for _, body := range developerComments(t, run, "") {
			if !strings.HasPrefix(body, "/omnigrex ") {
				t.Errorf("Developer App comment %q, want no receipt or reply to an unauthorized command", body)
			}
		}
	})
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		carol := run.User("carol", maintain)
		scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		scriptPublication(run, "Added the release notes.", meanwhile(run, func() { run.Comment(carol, issue, "/omnigrex redo") }))
		scriptPublication(run, "Redid the greeting.")
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "notes", "redo"}) {
			t.Errorf("admitted Stages = %q, want development, the maintainer's notes, and the maintain collaborator's redo, which ends the Attempt", stages)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
		}
	})
}

// queued-same-stage-superseded: three commands arrive while development
// runs: notes, polish, and notes again. The second notes request supersedes
// the first, which never runs and consumes no budget, and takes its own place
// at the end of the queue; development's proposal.published queues review
// behind them. Each publication's fix.published queues review again, which
// supersedes the queued review of the previous head. The Stages run in
// order: development, polish, notes, and review once, at the last head.
func TestQueuedSameStageSuperseded(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run, meanwhile(run, func() {
			run.Comment(maintainer, issue, "/omnigrex notes")
			run.Comment(maintainer, issue, "/omnigrex polish")
			run.Comment(maintainer, issue, "/omnigrex notes")
		}))
		scriptPublication(run, "Polished the greeting.")
		scriptPublication(run, "Added the release notes.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "polish", "notes", "review"}) {
			t.Fatalf("admitted Stages = %q, want development, polish, notes, and review, in that order", stages)
		}
		if lines := admissionLines(t, run); !strings.HasSuffix(lines[3], "stage=review inputs=[issue #1, pull_request #2 at commit-3]") {
			t.Errorf("review admission = %q, want the Change Proposal at the last head, commit-3", lines[3])
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
		}
		var ran, never []string
		for _, activation := range item.Attempts[0].Activations {
			if activation.State != repository.ActivationEnded {
				t.Errorf("activation %+v of the COMPLETED Attempt, want it ENDED", activation)
			}
			if activation.Outcome != "" {
				ran = append(ran, activation.Stage)
			} else {
				never = append(never, activation.Stage)
			}
		}
		if !slices.Equal(ran, []string{"development", "polish", "notes", "review"}) {
			t.Errorf("activations with an outcome = %q, want development, polish, notes, and review in that order", ran)
		}
		slices.Sort(never)
		if !slices.Equal(never, []string{"notes", "review", "review"}) {
			t.Errorf("activations that never ran = %q, want the first notes request and the reviews of commit-1 and commit-2, superseded", never)
		}
	})
}

// A maintainer's changes-requested review queues human_fix with the reviewed
// commit as its revision while development still runs. When development
// publishes again before it ends, the queued request's revision is no longer
// the Change Proposal's head: at dequeue it is dropped, it never runs, and
// review of the new head runs next (Q15). Without the second publication the
// same request runs, with the Change Proposal at the reviewed commit.
func TestAQueuedRequestOfAStaleRevisionIsDroppedAtDequeue(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			meanwhile(run, func() {
				run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			}),
			scriptedagent.PublishChanges("Wrote the greeting in English."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages = %q, want development and review: the stale human_fix request never runs", stages)
		}
		if lines := admissionLines(t, run); !strings.HasSuffix(lines[1], "inputs=[issue #1, pull_request #2 at commit-2]") {
			t.Errorf("review admission = %q, want the Change Proposal at commit-2", lines[1])
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
		}
		fix := slices.IndexFunc(item.Attempts[0].Activations, func(activation repository.Activation) bool { return activation.Stage == "human_fix" })
		if fix < 0 || item.Attempts[0].Activations[fix].State != repository.ActivationEnded || item.Attempts[0].Activations[fix].Outcome != "" {
			t.Errorf("activations = %+v, want the human_fix request ENDED without having run", item.Attempts[0].Activations)
		}
	})
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(v5Triggers))
		scriptProposal(run, meanwhile(run, func() {
			run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		}))
		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		want := []string{
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
			"profile=developer role=DEVELOPER stage=human_fix inputs=[issue #1, pull_request #2 at commit-1]",
			"profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]",
		}
		if lines := admissionLines(t, run); !slices.Equal(lines, want) {
			t.Errorf("admissions = %q, want %q: the current request runs at the reviewed commit, and review of commit-1 is superseded", lines, want)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	})
}

// Omnigrex ignores the events it caused (Q16): a label an Omnigrex App adds,
// a review the Reviewer App submits outside a Turn, and the Developer App's
// own publications, which push to the Change Proposal's branch, fire no
// trigger, though the Stages subscribe to them and both Apps have write
// permission on the repository (V5 review fix round 1, G1).
func TestOmnigrexAuthoredTriggersAreIgnored(t *testing.T) {
	t.Parallel()
	pushWorkflow := strings.Replace(v5Triggers,
		"      - omnigrex_event: fix.published\n",
		"      - omnigrex_event: fix.published\n      - github_push: change_proposal\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, pushWorkflow)
		for _, app := range []string{scenario.DeveloperApp, scenario.ReviewerApp} {
			if err := run.GitHub().AddAppCollaborator(app, fakegithub.Write); err != nil {
				t.Fatal(err)
			}
		}
		scriptProposal(run, meanwhile(run, func() {
			addLabelAsApp(t, run, scenario.DeveloperApp, issue, notesLabel)
			addLabelAsApp(t, run, scenario.ReviewerApp, issue, redoLabel)
			if err := reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewRequestChanges, "Please use English."); err != nil {
				t.Errorf("review as the Reviewer App: %v", err)
			}
		}))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want development and review once: no Omnigrex-caused event is a trigger", stages)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 2 {
			t.Errorf("Attempts = %+v, want one Attempt with two activations", item.Attempts)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, notesLabel) || !slices.Contains(labels, redoLabel) {
			t.Errorf("Issue labels = %q, want the App's labels left alone, never consumed as triggers", labels)
		}
	})
}

// github_label is edge-triggered and consumed (Q4): a label that was on the
// Issue before it was bound fires nothing and stays; a label added while the
// Attempt runs fires once and is removed by the Developer App, so adding it
// again fires again; a label from an actor below the policy stays and fires
// nothing.
func TestATriggerLabelIsEdgeTriggeredAndConsumed(t *testing.T) {
	t.Parallel()
	twice := strings.Replace(v5Triggers,
		"    instructions: Add release notes to the Change Proposal.\n",
		"    instructions: Add release notes to the Change Proposal.\n    max_activations_per_attempt: 2\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := v5Run(t, target, twice)
		run.AddLabel(maintainer, issue, notesLabel)
		run.Step()
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want no notes for a label present before the binding", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, notesLabel) {
			t.Errorf("Issue labels = %q, want the earlier %s left alone", labels, notesLabel)
		}
	})
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, twice)
		var duringNotes []string
		scriptProposal(run, meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }))
		scriptPublication(run, "Added the release notes.", meanwhile(run, func() {
			duringNotes = issueLabelsOf(run)
			run.AddLabel(maintainer, issue, notesLabel)
		}))
		scriptPublication(run, "Updated the release notes.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if slices.Contains(duringNotes, notesLabel) {
			t.Errorf("Issue labels while notes ran = %q, want %s consumed", duringNotes, notesLabel)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "notes", "notes", "review"}) {
			t.Errorf("admitted Stages = %q, want notes once per addition of the label", stages)
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, notesLabel) {
			t.Errorf("Issue labels = %q, want %s consumed", labels, notesLabel)
		}
		removals := 0
		for _, mutation := range run.Effects().Mutations {
			if mutation.Actor == developerBot && mutation.Method == http.MethodDelete && strings.HasSuffix(mutation.Path, "/labels/"+notesLabel) {
				removals++
			}
		}
		if removals != 2 {
			t.Errorf("Developer App removals of %s = %d, want one per firing", notesLabel, removals)
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
	})
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := v5Run(t, target, twice)
		reader := run.User("bob", fakegithub.Read)
		scriptProposal(run, meanwhile(run, func() { run.AddLabel(reader, issue, notesLabel) }))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want no notes for a read-only collaborator's label", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, notesLabel) {
			t.Errorf("Issue labels = %q, want the unauthorized %s left alone", labels, notesLabel)
		}
	})
}

// omnigrex:run resumes only a Work Item in Human Handoff, and only for an
// actor with write permission or above, closing the legacy actor-check gap
// (DIVERGENCES entry 3): a read-only collaborator's omnigrex:run has no
// effect at all and stays (Q16); the maintainer's resumes the interrupted
// development activation in Attempt 2, on the developer Participant, and is
// consumed.
func TestTheResumeLabelResumesTheHandoffForAnAuthorizedActor(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		reader := run.User("bob", fakegithub.Read)
		handOffDevelopment(t, run, maintainer, issue, read)

		wantNothingMoreFrom(t, run, read, "a read-only omnigrex:run", func() { run.AddLabel(reader, issue, legacyStartLabel) })
		if labels := issueLabelsOf(run); !slices.Contains(labels, legacyStartLabel) {
			t.Errorf("Issue labels = %q, want the unauthorized omnigrex:run left alone", labels)
		}
		run.RemoveLabel(maintainer, issue, legacyStartLabel)
		run.Step()

		scriptPublication(run, "Wrote the greeting in English.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want Attempt 2 COMPLETED after the resume", item.Attempts)
		}
		interrupted, resumed := item.Attempts[0].Activations[0], item.Attempts[1].Activations[0]
		if resumed.Stage != interrupted.Stage || resumed.Participant != interrupted.Participant || resumed.ID == interrupted.ID {
			t.Errorf("resumed activation %+v, interrupted %+v, want a new activation of the same Stage and Participant", resumed, interrupted)
		}
		if item.Attempts[0].Handoff == nil || item.Attempts[0].Handoff.Activation != interrupted.ID {
			t.Errorf("Attempt 1 Handoff = %+v, want it to name the interrupted activation", item.Attempts[0].Handoff)
		}
		if labels := issueLabelsOf(run); !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want COMPLETED and the binding label: omnigrex:run consumed, the Human Handoff label gone", labels)
		}
	})
}

// resumeRemovals counts the Developer App's removals of omnigrex:run.
func resumeRemovals(run *scenario.Run) int {
	removals := 0
	for _, mutation := range run.Effects().Mutations {
		if mutation.Actor == developerBot && mutation.Method == http.MethodDelete && strings.HasSuffix(mutation.Path, "/labels/"+legacyStartLabel) {
			removals++
		}
	}
	return removals
}

// wantOnlyConsumed checks that the omnigrex:run that act adds has no effect
// but its consumption (decision 1 of the V5 tests): no Turn, the Work Item's
// Attempts and activations as before, and the Developer App's one removal
// of the label as the only Omnigrex mutation.
func wantOnlyConsumed(t *testing.T, run *scenario.Run, read workItemReader, what string, act func()) {
	t.Helper()
	admissions, mutations, removals, before := len(run.Effects().Admissions), appMutations(run), resumeRemovals(run), mustRead(t, read)
	act()
	run.Step()
	settle(run)
	if got := len(run.Effects().Admissions); got != admissions {
		t.Errorf("%s: admissions grew from %d to %d, want no Turn", what, admissions, got)
	}
	if got, removed := appMutations(run), resumeRemovals(run); removed != removals+1 || got != mutations+1 {
		t.Errorf("%s: App mutations grew from %d to %d with %d removals of omnigrex:run, want only the label's removal", what, mutations, got, removed-removals)
	}
	if labels := issueLabelsOf(run); slices.Contains(labels, legacyStartLabel) {
		t.Errorf("%s: Issue labels = %q, want omnigrex:run consumed", what, labels)
	}
	after := mustRead(t, read)
	if len(after.Attempts) != len(before.Attempts) {
		t.Fatalf("%s: Attempts %+v, want them as before %+v", what, after.Attempts, before.Attempts)
	}
	for index, attempt := range after.Attempts {
		if attempt.State != before.Attempts[index].State || len(attempt.Activations) != len(before.Attempts[index].Activations) {
			t.Errorf("%s: Attempt %+v, want it as before %+v", what, attempt, before.Attempts[index])
		}
	}
}

// v5ClarifyingResume is v5ResumeWorkflow whose development may wait for an
// answer (V6).
var v5ClarifyingResume = v5ResumeWorkflow + "      needs_input:\n        kind: needs_human_input\n"

// omnigrex:run on an ACTIVE Attempt (decision 1 of the V5 tests), whether
// its activation runs a Turn or waits for an answer, has no effect but its
// consumption, so no later Human Handoff resumes from a stale label. The
// wait stays open and answerable. On the COMPLETED Attempt it starts a new
// one (Q28): run-on-completed-starts-new-attempt in v11_test.go.
func TestTheResumeLabelOutsideHumanHandoffIsOnlyConsumed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ClarifyingResume)
		var during []string
		removalsDuring := 0
		run.Script(baseline.Developer,
			meanwhile(run, func() { run.AddLabel(maintainer, issue, legacyStartLabel) }),
			scriptedagent.Hook(func(context.Context) error {
				during, removalsDuring = issueLabelsOf(run), resumeRemovals(run)
				return nil
			}),
			scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if item := mustRead(t, read); len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 || len(item.Waits) != 1 || !item.Waits[0].Open() {
			t.Fatalf("Work Item = %+v, want one Attempt whose development activation waits", item)
		}
		if slices.Contains(during, legacyStartLabel) || removalsDuring != 1 {
			t.Errorf("Issue labels while development ran = %q after %d removals, want omnigrex:run consumed once", during, removalsDuring)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want development only", stages)
		}

		wantOnlyConsumed(t, run, read, "omnigrex:run while development waits", func() { run.AddLabel(maintainer, issue, legacyStartLabel) })
		if item := mustRead(t, read); len(item.Waits) != 1 || !item.Waits[0].Open() {
			t.Fatalf("Waits = %+v, want development's wait still open", item.Waits)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, waitingLabel) {
			t.Errorf("Issue labels = %q, want the wait still projected", labels)
		}

		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development"}) {
			t.Errorf("admitted Stages = %q, want the answered development continued", stages)
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
	})
}

// A human trigger while the active activation waits for an answer queues
// behind it (recommended answer to the V6 interplay question): the command
// gets no receipt, the wait stays open and answerable, and the queued Stage
// runs after the answered activation ends, before review.
func TestATriggerDuringAWaitQueuesBehindIt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		comments := len(developerComments(t, run, ""))

		run.Comment(maintainer, issue, "/omnigrex notes")
		run.Step()
		settle(run)
		if got := len(developerComments(t, run, "")); got != comments {
			t.Errorf("Developer App comments grew from %d to %d, want no receipt for a trigger command", comments, got)
		}
		item := mustRead(t, read)
		if len(item.Waits) != 1 || !item.Waits[0].Open() {
			t.Fatalf("Waits = %+v, want development's wait still open", item.Waits)
		}
		activations := item.Attempts[0].Activations
		if len(activations) != 2 || activations[0].State != repository.ActivationActive || activations[1].Stage != "notes" || activations[1].State != repository.ActivationPending {
			t.Fatalf("activations = %+v, want the waiting development ACTIVE and notes PENDING behind it", activations)
		}
		if stages := admittedStages(run); len(stages) != 1 {
			t.Errorf("admitted Stages = %q, want no Turn while development waits", stages)
		}

		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		scriptPublication(run, "Added the release notes.")
		scriptApproval(run)
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development", "notes", "review"}) {
			t.Errorf("admitted Stages = %q, want development continued after the answer, then notes, then review", stages)
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
	})
}

// A resumed Attempt snapshots the default branch's Definition at resume time
// (Q8), not Attempt 1's: the maintainer's Definition change during Human
// Handoff applies to Attempt 2, whose status label is the new one.
func TestAResumedAttemptUsesTheDefaultBranchDefinition(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		handOffDevelopment(t, run, maintainer, issue, read)
		changed := strings.Replace(v5ResumeWorkflow, "status: {github_label: omnigrex:developing}", "status: {github_label: work:resumed}", 1)
		commit := run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": changed})

		var during []string
		scriptPublication(run, "Wrote the greeting in English.", scriptedagent.Hook(func(context.Context) error {
			during = issueLabelsOf(run)
			return nil
		}))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 {
			t.Fatalf("Attempts = %+v, want the resumed Attempt 2", item.Attempts)
		}
		if item.Attempts[1].SourceCommit != commit || item.Attempts[1].Definition == item.Attempts[0].Definition {
			t.Errorf("Attempt 2 snapshot = (%s, %s), want the changed Definition of %s, not Attempt 1's %s", item.Attempts[1].Definition, item.Attempts[1].SourceCommit, commit, item.Attempts[0].Definition)
		}
		if !slices.Contains(during, "work:resumed") || slices.Contains(during, developingLabel) {
			t.Errorf("Issue labels during the resumed Turn = %q, want the new status label work:resumed only", during)
		}
	})
}

// Budgets are per Attempt (Q11): the review loop's third change request
// exhausts review_fix's budget of 2 and hands off (LIMIT_EXHAUSTED); the
// maintainer's omnigrex:run resumes the refused review_fix in Attempt 2 with
// a fresh budget, and the loop finishes there.
func TestAResumedAttemptHasFreshBudgets(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v3Workflow))
		scriptLoop(run, slices.Repeat([]string{baseline.OutcomeChangesRequested}, 3), 2)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)

		scriptPublication(run, "Addressed the third review.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		want := []string{"development", "review", "review_fix", "review", "review_fix", "review", "review_fix", "review"}
		if stages := admittedStages(run); !slices.Equal(stages, want) {
			t.Fatalf("admitted Stages = %q, want %q: review_fix resumed with a fresh budget", stages, want)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted || item.Attempts[1].Activations[0].Stage != "review_fix" {
			t.Errorf("Attempts = %+v, want Attempt 2 starting at review_fix and COMPLETED", item.Attempts)
		}
		if labels := issueLabelsOf(run); !slices.Equal(labels, []string{"omnigrex:pr-ready", bindingLabelX}) {
			t.Errorf("Issue labels = %q, want the COMPLETED label and the binding label", labels)
		}
	})
}
