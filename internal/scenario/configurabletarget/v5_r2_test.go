package configurabletarget_test

// Phase-two slice V5 review fix round 2: the decisions E1 to E5, the
// round-2 nits that change behaviour, and the integrity items H1 and H3 and
// test gaps of v5-r2-fixes.md, as scenarios on every readable target. E1's
// failed submission, the redelivered queued label, and D7d's failed save
// run on the composed memory target (v5_r2_composed_test.go); the stopping
// CHECK on PostgreSQL (internal/store); D11c's wiring in cmd/omnigrex. They
// are written before the fixes.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// refusedAttempt is the text of the Developer App's comment that reports a
// new Attempt that did not start.
const refusedAttempt = "did not start a new Attempt"

// effectsOf returns the Work Item's effects of kind.
func effectsOf(item repository.WorkItem, kind string) []repository.Effect {
	var found []repository.Effect
	for _, effect := range item.Effects {
		if effect.Kind == kind {
			found = append(found, effect)
		}
	}
	return found
}

// labelRemovalOf returns the Work Item's effect that removes label, if any.
func labelRemovalOf(item repository.WorkItem, label string) (repository.Effect, bool) {
	index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool {
		return effect.Kind == "github_label_remove" && effect.Value == label
	})
	if index < 0 {
		return repository.Effect{}, false
	}
	return item.Effects[index], true
}

// described renders Attempts with their Handoffs and activations, for a
// failure message.
func described(attempts []repository.Attempt) string {
	var parts []string
	for _, attempt := range attempts {
		part := fmt.Sprintf("Attempt %d %s", attempt.Number, attempt.State)
		if handoff := attempt.Handoff; handoff != nil {
			part += fmt.Sprintf(" (%s, stage %q, interrupted %q: %s)", handoff.Cause, handoff.Stage, handoff.Interrupted, handoff.Detail)
		}
		for _, activation := range attempt.Activations {
			part += fmt.Sprintf(" [%s %s %s%s]", activation.ID, activation.Stage, activation.State, activation.Dropped)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// reading is a Hook that reads the Work Item while the Turn is live into
// into.
func reading(read workItemReader, into *repository.WorkItem) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		item, err := read(ctx)
		*into = item
		return err
	})
}

// supersedingPolish is the Hooks of a Turn during which work:polish queues
// polish, and /omnigrex polish then supersedes that request, whose label's
// removal fails times times: the removal backs off, or fails for good.
func supersedingPolish(run *scenario.Run, maintainer fakegithub.User, issue, times int) []scriptedagent.Intent {
	return []scriptedagent.Intent{
		meanwhile(run, func() { run.AddLabel(maintainer, issue, polishLabel) }),
		meanwhile(run, func() {
			run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodDelete, Path: "/repos/acme/widgets/issues/1/labels/" + polishLabel, Status: http.StatusBadGateway, Times: times,
			})
			run.Comment(maintainer, issue, "/omnigrex polish")
		}),
	}
}

// E1: the stop of a handed-off Turn never waits behind an effect that is
// backing off. notes runs; work:polish queues polish, /omnigrex polish
// supersedes that request, and the removal of work:polish fails, so it
// backs off for a minute. A second /omnigrex notes is refused by notes'
// budget and hands off while the notes Turn runs: its stop_turn has run
// before the backed-off removal is due again.
func TestAHandoffStopDoesNotWaitBehindABackingOffEffect(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5LabelledPolish)
		var handedOff repository.WorkItem
		var at time.Time
		scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		// The handed-off notes Turn outlasts its stop, so that the test reads
		// the Work Item after the stop ran.
		intents := append([]scriptedagent.Intent{scriptedagent.OutlastStop()}, supersedingPolish(run, maintainer, issue, 3)...)
		intents = append(intents,
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			reading(read, &handedOff),
			scriptedagent.Hook(func(context.Context) error {
				at = run.Now()
				return nil
			}),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
		run.Script(baseline.Developer, intents...)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if len(handedOff.Attempts) != 1 || handedOff.Attempts[0].State != repository.AttemptHumanHandoff {
			t.Fatalf("Attempts after the refused /omnigrex notes = %s, want Attempt 1 in Human Handoff", described(handedOff.Attempts))
		}
		removal, found := labelRemovalOf(handedOff, polishLabel)
		if !found || removal.State != repository.EffectPending || !removal.NotBefore.After(at) {
			t.Fatalf("the removal of %s = %+v (%t), want it PENDING and backing off when the Attempt handed off", polishLabel, removal, found)
		}
		stops := effectsOf(handedOff, "stop_turn")
		if len(stops) != 1 || stops[0].State != repository.EffectDone {
			t.Errorf("stop_turn effects while the removal backed off = %+v, want one DONE: the stop does not wait behind it", stops)
		}
	})
}

// E2: a Turn whose activation a Human Handoff ended asks no clarification:
// request_clarification is refused unless the Turn's activation is ACTIVE
// and runs this Turn request. A second /omnigrex notes hands off while
// notes runs; the notes Turn then asks a question, which never reaches the
// Issue.
func TestAHandedOffTurnCannotAskForClarification(t *testing.T) {
	t.Parallel()
	const question = "A question from the handed-off Turn."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		run.Script(baseline.Developer,
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			scriptedagent.Ask("q1", question),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		for _, comment := range issueComments(t, run) {
			if strings.Contains(comment.Body, question) {
				t.Errorf("comment by %s %q, want no question from the handed-off Turn", comment.User.Login, comment.Body)
			}
		}
	})
}

// v5GatedFix is v4Workflow, the change loop with its CI gate, with
// human_fix, which addresses a maintainer's requested changes.
var v5GatedFix = v4Workflow + `  human_fix:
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
`

// E3: a request queued while ci waits is checked against the live head
// when ci's outcome dequeues it. During the CI wait at commit-1 a maintainer
// requests changes on commit-1, which queues human_fix with that revision,
// and pushes commit-2; ci evaluates commit-2 instead, and passes. human_fix
// is dropped STALE_REVISION and review runs at commit-2.
func TestARequestQueuedDuringTheCIWaitIsStaleAfterAPush(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5GatedFix))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		pushed := humanPush(run, maintainer, "human.txt")
		run.Step()
		// Scripts for human_fix, should it run, and for review.
		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		reportCheck(t, run, "ci", "completed", "success")
		settle(run)

		attempt := mustRead(t, read).Attempts[0]
		fix := activationsOf(attempt, "human_fix")
		if len(fix) != 1 || fix[0].State != repository.ActivationEnded || fix[0].Dropped != repository.DropStaleRevision {
			t.Errorf("human_fix activations = %+v, want one dropped %s: it was requested at commit-1, which the push replaced", fix, repository.DropStaleRevision)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want development and review only", stages)
		}
		if review := activationsOf(attempt, "review"); len(review) != 1 || review[0].Revision != pushed {
			t.Errorf("review activations = %+v, want one at the pushed head %s", review, pushed)
		}
	})
}

// v5IdleNotes is a Workflow whose development publishes without activating
// a Stage, so the Attempt stays ACTIVE with nothing active, and whose notes
// runs on /omnigrex notes, with a budget of 1 and an on_limit_exhausted
// hook; notes' done ends the Attempt.
const v5IdleNotes = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [work_item]
    on_limit_exhausted:
      - github_comment: The release notes reached their limit.
    triggers:
      - omnigrex_action: notes
        description: Runs notes.
    outcomes:
      published:
        kind: change_proposal_published
      done:
        kind: change_proposal_published
        ends_attempt: true
`

// E5: a new Attempt does not carry an association whose Pull Request was
// closed without being merged: it works as when the Work Item has none.
// human_fix addresses a changes request on the associated Pull Request #2
// and ends without an outcome; a maintainer closes #2. The resumed human_fix
// works on no Change Proposal, opens a new one, which becomes the
// association, and completes the Attempt.
func TestAResumeDoesNotCarryAClosedChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Fixing)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The maintainer asked for two languages."))
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()

		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting in English."),
			scriptedagent.Finish(baseline.OutcomePublished, "Opened a new Change Proposal."))
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "human_fix" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 2 restarting human_fix, COMPLETED", described(item.Attempts))
		}
		if lines := admissionLines(t, run)[admitted:]; len(lines) != 1 || strings.Contains(lines[0], "pull_request #2") {
			t.Errorf("admissions after the resume = %q, want one human_fix without the closed Pull Request #2", lines)
		}
		if adopted, found := association(t, item); !found || adopted.Number == pullRequest {
			t.Errorf("Change Proposal association = %+v (%t), want the new Pull Request, not the closed #%d", adopted, found, pullRequest)
		}
	})
}

// E5: a reactivation does not carry a closed association either. The
// Attempt COMPLETED on Pull Request #2, which a maintainer then closes;
// work:redo starts Attempt 2 at redo, which opens a new Change Proposal and
// completes.
func TestAReactivationDoesNotCarryAClosedChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Redo(true))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()

		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Redo the greeting", "Redoes the greeting from scratch."),
			scriptedagent.Finish(baseline.OutcomePublished, "Redid the greeting."))
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "redo" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 2 at redo, COMPLETED", described(item.Attempts))
		}
		if adopted, found := association(t, item); !found || adopted.Number == pullRequest {
			t.Errorf("Change Proposal association = %+v (%t), want the new Pull Request, not the closed #%d", adopted, found, pullRequest)
		}
	})
}

// E5: a resume whose associated Pull Request was merged is refused, with a
// comment that says the Change Proposal was merged, and omnigrex:run is
// consumed.
func TestAResumeOfAMergedChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, keptOpen(v5Fixing))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The maintainer asked for two languages."))
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		run.MergePullRequest(maintainer, pullRequest)
		run.Step()

		scriptPublication(run, "Addressed the requested changes.")
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Errorf("Attempts = %s, want no Attempt 2 on the merged Change Proposal", described(item.Attempts))
		}
		if got := len(run.Effects().Admissions); got != admitted {
			t.Errorf("admissions grew from %d to %d, want no Turn", admitted, got)
		}
		if bodies := developerComments(t, run, "merged"); len(bodies) != 1 {
			t.Errorf("Developer App comments on the merge = %q, want one refusing the resume because the Change Proposal was merged", bodies)
		}
		if slices.Contains(issueLabelsOf(run), legacyStartLabel) {
			t.Errorf("Issue labels = %q, want %s consumed", issueLabelsOf(run), legacyStartLabel)
		}
	})
}

// gateTimedOut binds the Issue on v4Workflow, lets development publish, and
// lets ci's deadline pass without a check run, so the Work Item is in Human
// Handoff (CHECKS_TIMED_OUT) with the Change Proposal open.
func gateTimedOut(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
	t.Helper()
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
	run.Step()
	settle(run)
	wantHandoff(t, mustRead(t, read), repository.HandoffChecksTimedOut)
}

// H3: a resume of a Handoff at the CI gate restarts ci in Attempt 2: an
// activation that holds no Participant and runs no Turn, which evaluates
// the Change Proposal's live head; its passed check starts review, whose
// approval completes the Attempt.
func TestAResumeAtTheCIGateEvaluatesTheChecksAgain(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		gateTimedOut(t, run, maintainer, issue, read)

		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || len(item.Attempts[1].Activations) != 1 {
			t.Fatalf("Attempts = %s, want Attempt 2 with its one ci activation", described(item.Attempts))
		}
		if ci := item.Attempts[1].Activations[0]; ci.Stage != "ci" || ci.Participant != "" || ci.Checks == nil || ci.Checks.Head != proposalHead(t, run) {
			t.Errorf("resumed activation = %+v, want ci, without a Participant, evaluating the live head %s", ci, proposalHead(t, run))
		}
		if got := len(run.Effects().Admissions); got != admitted {
			t.Errorf("admissions grew from %d to %d, want no Turn for ci", admitted, got)
		}
		reportCheck(t, run, "ci", "completed", "success")
		settle(run)

		item = mustRead(t, read)
		if item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempt 2 = %+v, want COMPLETED after ci passed and review approved", item.Attempts[1])
		}
		if stages := admittedStages(run)[admitted:]; !slices.Equal(stages, []string{"review"}) {
			t.Errorf("admitted Stages after the resume = %q, want review only", stages)
		}
	})
}

// H3 and E5: a resume of a Handoff at the CI gate whose Change Proposal is
// no longer open is refused with a comment, and omnigrex:run is consumed.
func TestAResumeAtTheCIGateWithoutAnOpenChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		gateTimedOut(t, run, maintainer, issue, read)
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()

		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Errorf("Attempts = %s, want no Attempt 2 without an open Change Proposal", described(item.Attempts))
		}
		if bodies := developerComments(t, run, "no open Change Proposal"); len(bodies) != 1 {
			t.Errorf("Developer App comments = %q, want one refusing the resume of ci", bodies)
		}
		if slices.Contains(issueLabelsOf(run), legacyStartLabel) {
			t.Errorf("Issue labels = %q, want %s consumed", issueLabelsOf(run), legacyStartLabel)
		}
	})
}

// H1: an adopted Change Proposal's association records the refs the CI
// gate verifies it against. Development opens Pull Request #2 and ends
// without an outcome; omnigrex:run resumes development, which adopts #2 and
// publishes to it; ci reads its checks, which pass, and review completes the
// Attempt.
func TestAnAdoptedChangeProposalPassesTheCIGate(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		handOffDevelopment(t, run, maintainer, issue, read)

		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		reportCheck(t, run, "ci", "completed", "success")
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want Attempt 2 COMPLETED after ci passed on the adopted Change Proposal", described(item.Attempts))
		}
		adopted, found := association(t, item)
		if !found || adopted.Number != pullRequest || adopted.HeadRef != changeProposalBranch || adopted.BaseRef != "main" || adopted.BaseRepositoryID == 0 {
			t.Errorf("Change Proposal association = %+v (%t), want #%d with its head and base refs and base repository", adopted, found, pullRequest)
		}
	})
}

// Round-2 nit: a reactivation, like a resume, starts no new Attempt while
// the Turn that the Human Handoff stopped is still finishing; it is refused
// with a receipt comment. Once the Turn finished, work:redo reactivates.
func TestAReactivationWaitsForTheStoppedTurn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var whileLive repository.WorkItem
		var receipts []string
		scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		// The handed-off notes Turn outlasts its stop, which has not landed
		// when work:redo is added.
		run.Script(baseline.Developer,
			scriptedagent.OutlastStop(),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			meanwhile(run, func() { run.AddLabel(maintainer, issue, redoLabel) }),
			scriptedagent.Hook(func(ctx context.Context) error {
				item, err := read(ctx)
				whileLive, receipts = item, developerComments(t, run, refusedAttempt)
				return err
			}),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
		// redo's script, which a reactivation while the Turn is live would
		// take too early.
		scriptPublication(run, "Redid the greeting.")
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if len(whileLive.Attempts) != 1 || whileLive.Attempts[0].State != repository.AttemptHumanHandoff {
			t.Errorf("Attempts while the handed-off Turn was live = %s, want Attempt 1 in Human Handoff and no Attempt 2", described(whileLive.Attempts))
		}
		if len(receipts) != 1 {
			t.Errorf("Developer App comments on work:redo while the Turn was live = %q, want one receipt refusing the reactivation", receipts)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Fatalf("Attempts = %s, want no Attempt 2 before work:redo is added again", described(item.Attempts))
		}

		if slices.Contains(issueLabelsOf(run), redoLabel) {
			run.RemoveLabel(maintainer, issue, redoLabel)
			run.Step()
		}
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "redo" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want Attempt 2 at redo, COMPLETED, once the Turn finished", described(item.Attempts))
		}
	})
}

// Round-2 nit (D9): the trigger label of a queued request is consumed when
// the request ends with its Attempt: through a Human Handoff, and through
// the outcome that ends the Attempt.
func TestTheLabelOfAQueuedRequestIsConsumedWhenItsAttemptEnds(t *testing.T) {
	t.Parallel()
	t.Run("handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Triggers)
			var queued []string
			run.Script(baseline.Developer,
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
				meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }),
				scriptedagent.Hook(func(context.Context) error {
					queued = issueLabelsOf(run)
					return nil
				}),
				scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)

			attempt := wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
			if notes := activationsOf(attempt, "notes"); len(notes) != 1 || notes[0].Outcome != "" {
				t.Fatalf("notes activations = %+v, want one that never ran", notes)
			}
			if !slices.Contains(queued, notesLabel) {
				t.Fatalf("Issue labels while notes was queued = %q, want %s kept", queued, notesLabel)
			}
			if labels := issueLabelsOf(run); slices.Contains(labels, notesLabel) {
				t.Errorf("Issue labels after the Human Handoff = %q, want %s consumed with its ended request", labels, notesLabel)
			}
		})
	})
	t.Run("ending outcome", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Triggers)
			scriptProposal(run)
			scriptApproval(run, meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)

			item := mustRead(t, read)
			if item.Attempts[0].State != repository.AttemptCompleted {
				t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
			}
			if notes := activationsOf(item.Attempts[0], "notes"); len(notes) != 1 || notes[0].Outcome != "" {
				t.Fatalf("notes activations = %+v, want one that never ran", notes)
			}
			if labels := issueLabelsOf(run); slices.Contains(labels, notesLabel) {
				t.Errorf("Issue labels after the Attempt completed = %q, want %s consumed with its ended request", labels, notesLabel)
			}
		})
	})
}

// Round-2 nit (D10): a reactivating trigger whose new Attempt cannot start
// because the default branch's Definitions do not load is refused with a
// comment that explains why, and its label is consumed.
func TestAReactivationOnAnInvalidDefaultBranchIsRefusedWithAComment(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Redo(true))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": "version: 1\nstages: [\n"})

		scriptPublication(run, "Redid the greeting.")
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)

		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Errorf("Attempts = %s, want no Attempt 2 from an invalid default branch", described(item.Attempts))
		}
		if bodies := developerComments(t, run, refusedAttempt); len(bodies) != 1 {
			t.Errorf("Developer App comments = %q, want one explaining why work:redo started no Attempt", bodies)
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, redoLabel) {
			t.Errorf("Issue labels = %q, want the refused %s consumed", labels, redoLabel)
		}
	})
}

// Round-2 nit (D12): a review that fires on the Change Proposal that only
// adoption found records it as the Work Item's association in the same
// save. Development opened Pull Request #2 and has not declared an outcome
// when a maintainer requests changes on it: once human_fix is queued, the
// association is #2.
func TestATriggerOnAnAdoptedChangeProposalRecordsTheAssociation(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var queued repository.WorkItem
		scriptProposal(run,
			meanwhile(run, func() {
				run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			}),
			reading(read, &queued))
		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if fix := activationsOf(queued.Attempts[0], "human_fix"); len(fix) != 1 || fix[0].State != repository.ActivationPending {
			t.Fatalf("human_fix activations while development ran = %+v, want one PENDING", fix)
		}
		if adopted, found := association(t, queued); !found || adopted.Number != pullRequest {
			t.Errorf("Change Proposal association once human_fix was queued = %+v (%t), want the adopted #%d", adopted, found, pullRequest)
		}
	})
}

// D1d: the request of an event that an outcome emits with its verified head
// is checked at dequeue against the live head, read for it. Development
// declares published at commit-1, a maintainer pushes commit-2 while its
// Turn is live, and the Turn ends: review, requested by proposal.published
// at commit-1, is dropped STALE_REVISION.
func TestAnEmittedRequestIsCheckedAgainstTheLiveHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."),
			meanwhile(run, func() { humanPush(run, maintainer, "human.txt") }),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want no review of commit-1, which the push replaced", stages)
		}
		review := activationsOf(mustRead(t, read).Attempts[0], "review")
		if len(review) != 1 || review[0].Dropped != repository.DropStaleRevision {
			t.Errorf("review activations = %+v, want one dropped %s", review, repository.DropStaleRevision)
		}
	})
}

// D4c: an activation that ends without an outcome is the one its Handoff
// interrupted, though another request is queued behind it. Development ends
// without an outcome while notes is queued; omnigrex:run restarts
// development, not notes.
func TestAnEndingWithoutOutcomeInterruptsItsOwnActivation(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
			scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		if development := activationsOf(attempt, "development"); attempt.Handoff.Interrupted != development[0].ID {
			t.Errorf("Handoff = %+v, want it to name development, which ended without an outcome, as interrupted", attempt.Handoff)
		}

		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "development" {
			t.Errorf("Attempts = %s, want Attempt 2 restarting development", described(item.Attempts))
		}
	})
}

// D4d: the activation a resume restarts receives the triggering event of
// the activation the Handoff interrupted, not of the one that owned the
// failed effect. Development published, which started review; development's
// label action then failed for good. The resumed review takes
// proposal.published, which triggered the interrupted review, as its event
// input.
func TestAResumedActivationTakesTheInterruptedActivationsEvent(t *testing.T) {
	t.Parallel()
	const maxTries = 8
	withEvent := strings.Replace(effectFailureWorkflow,
		"    inputs: [work_item, change_proposal]\n    status: {github_label: omnigrex:reviewing}\n",
		"    inputs: [work_item, change_proposal, event]\n    status: {github_label: omnigrex:reviewing}\n", 1)
	if withEvent == effectFailureWorkflow {
		t.Fatal("the Workflow's review has no inputs to extend")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(withEvent))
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

		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		lines := admissionLines(t, run)[admitted:]
		if len(lines) != 1 || !strings.Contains(lines[0], "stage=review") || !strings.Contains(lines[0], "event proposal.published from development") {
			t.Errorf("admissions after the resume = %q, want review with proposal.published as its event input", lines)
		}
	})
}

// D12c and D12g: a review triggers only on the Work Item's Change Proposal.
// Before an association, that is the Pull Request a resume would adopt: a
// changes request on another Pull Request of the Work Item's branch, which
// a maintainer opened with the Work Item's marker copied, is ignored. Once
// the association is recorded, a changes request on a second Pull Request
// that the Developer App opened with the Work Item's marker is ignored too.
func TestAReviewOfAnotherPullRequestOfTheBranchIsIgnored(t *testing.T) {
	t.Parallel()
	t.Run("before the association", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Reactivating)
			handOffDevelopment(t, run, maintainer, issue, read)
			run.PushBranch(maintainer, "release", map[string]string{"release.txt": "A release branch.\n"})
			number, err := run.GitHub().OpenPullRequest(maintainer, changeProposalBranch, "release", "Add a greeting", "Copied.\n\n"+workItemMarker(t, mustRead(t, read).ID))
			if err != nil {
				t.Fatal(err)
			}
			run.Step()
			scriptPublication(run, "Addressed the requested changes.")
			wantNothingMoreFrom(t, run, read, "a review of a Pull Request other than the adoptable one", func() {
				run.SubmitReview(maintainer, number, githubapi.ReviewRequestChanges, "Please use English.")
			})
		})
	})
	t.Run("after the association", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Reactivating)
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
				t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
			}
			run.PushBranch(maintainer, "release", map[string]string{"release.txt": "A release branch.\n"})
			client, token := appToken(t, run, scenario.DeveloperApp)
			second, err := client.OpenPullRequest(t.Context(), token, scenario.Owner, scenario.Repository, githubapi.OpenPullRequestRequest{
				Title: "Add a greeting to the release", Body: "Backports the greeting.", Head: changeProposalBranch, Base: "release",
				IssueNumber: workItem, Marker: workItemMarker(t, mustRead(t, read).ID),
			})
			if err != nil {
				t.Fatal(err)
			}
			run.Step()
			scriptPublication(run, "Addressed the requested changes.")
			wantNothingMoreFrom(t, run, read, "a review of a second marked Pull Request of the Developer App", func() {
				run.SubmitReview(maintainer, second.Number, githubapi.ReviewRequestChanges, "Please use English.")
			})
		})
	})
}
