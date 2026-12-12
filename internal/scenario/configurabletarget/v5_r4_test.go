package configurabletarget_test

// Phase-two slice V5 review fix round 4, on the readable targets: K1 (a
// Change Proposal that a Turn without an association adopted becomes an
// association with the Pull Request's refs), K3 (one refusal per closed
// Change Proposal), K4 (the wording of a continuation that works on an
// adopted Change Proposal), and the integrity gaps (e)-(h). They are
// written before the fixes; the pins hold on the current code and fail
// under the mutation each names.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// v5AskingCIGate is v4Workflow whose development may wait for an answer.
var v5AskingCIGate = strings.Replace(v4Workflow,
	"          - omnigrex_event: proposal.published\n  ci:",
	"          - omnigrex_event: proposal.published\n      needs_input:\n        kind: needs_human_input\n  ci:", 1)

// askOnAnOpenedProposal binds the Issue; development opens Pull Request #2
// and waits for an answer, which records no association. It returns the
// head of #2 then.
func askOnAnOpenedProposal(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) string {
	t.Helper()
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	item := mustRead(t, read)
	if len(item.Waits) != 1 || !item.Waits[0].Open() {
		t.Fatalf("Work Item = %+v, want development waiting", item)
	}
	if _, found := association(t, item); found {
		t.Fatal("development recorded an association, want none while it waits")
	}
	head := pullRequestHead(run)
	if head == "" {
		t.Fatal("development opened no Pull Request #2")
	}
	return head
}

// answerWithPublication scripts the continuation, which assesses the answer,
// runs hooks, publishes, and declares published, and answers the question.
// The continuation runs on the answer's Step; the clock does not move, so a
// CI gate that the publication starts has its whole deadline ahead.
func answerWithPublication(run *scenario.Run, maintainer fakegithub.User, issue int, hooks ...scriptedagent.Intent) {
	intents := []scriptedagent.Intent{scriptedagent.AssessInput("The maintainer chose English.")}
	intents = append(intents, hooks...)
	intents = append(intents, scriptedagent.PublishChanges("Wrote the greeting in English."), scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.Script(baseline.Developer, intents...)
	run.Comment(maintainer, issue, baseline.Answer)
	run.Step()
}

// wantAssociationRefs checks that the Work Item's association is Pull
// Request #2 with the refs open_pr records (V4 D2): the head ref
// omnigrex/issue-1, the base ref main, and the base repository.
func wantAssociationRefs(t *testing.T, item repository.WorkItem) {
	t.Helper()
	adopted, found := association(t, item)
	if !found || adopted.Number != pullRequest || adopted.HeadRef != branch || adopted.BaseRef != "main" || adopted.BaseRepositoryID != repositoryID {
		t.Errorf("association = %+v (%t), want Pull Request #%d with head ref %s, base ref main, and base repository %d",
			adopted, found, pullRequest, branch, repositoryID)
	}
}

// K1: a Change Proposal that a Turn without an association adopted becomes
// an association with the Pull Request's refs, as open_pr's does, so the CI
// gate polls it normally. Development of v5AskingCIGate opens Pull Request
// #2 and waits for an answer; its continuation, which adopted #2, publishes
// and declares published. The association records #2's head ref, base ref,
// and base repository; ci passes on the check run's success, review
// approves, and the Attempt completes, with no CHECKS_UNREADABLE handoff.
func TestAnAdoptedChangeProposalBecomesAnAssociationWithItsRefs(t *testing.T) {
	t.Parallel()
	if v5AskingCIGate == v4Workflow {
		t.Fatal("the Workflow's development has no outcome to extend")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5AskingCIGate))
		askOnAnOpenedProposal(t, run, maintainer, issue, read)
		answerWithPublication(run, maintainer, issue)
		wantAssociationRefs(t, mustRead(t, read))

		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		settle(run)
		item := mustRead(t, read)
		attempt := item.Attempts[0]
		if len(item.Attempts) != 1 || attempt.State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 1 COMPLETED", described(item.Attempts))
		}
		if ci := activationsOf(attempt, "ci"); len(ci) != 1 || ci[0].Outcome != "passed" {
			t.Errorf("ci activations = %+v, want one that passed", ci)
		}
		if review := activationsOf(attempt, "review"); len(review) != 1 || review[0].Outcome != baseline.OutcomeApproved {
			t.Errorf("review activations = %+v, want one approved", review)
		}
		wantAssociationRefs(t, item)
	})
}

// K1: the adopted association's refs are those of the read that adopted
// the Pull Request, never of a later read. A maintainer retargets Pull
// Request #2 onto release while the adopting continuation runs; the
// association still records the base ref main, so ci's first read finds
// the Change Proposal changed and hands off with cause
// CHANGE_PROPOSAL_CHANGED, as it does for a Change Proposal open_pr opened
// (V4 D2). review never runs.
func TestARetargetDuringTheAdoptingContinuationHandsTheGateOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5AskingCIGate))
		askOnAnOpenedProposal(t, run, maintainer, issue, read)
		answerWithPublication(run, maintainer, issue, retarget(run, maintainer))
		wantAssociationRefs(t, mustRead(t, read))

		// The check stays pending, so no outcome decides ci before the
		// Change Proposal's verification does.
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		item := mustRead(t, read)
		attempt := wantHandoff(t, item, handoffChangeProposalChanged)
		if ci := activationsOf(attempt, "ci"); len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID || ci[0].Outcome != "" {
			t.Errorf("Handoff %+v, ci activations %+v: want the one ci activation handed off without an outcome", attempt.Handoff, ci)
		}
		for _, stage := range admittedStages(run) {
			if stage != "development" {
				t.Errorf("admitted Stages = %q, want no Turn after development", admittedStages(run))
				break
			}
		}
		wantAssociationRefs(t, item)
	})
}

// K3: a reactivating trigger on a closed association is refused with one
// comment per closed Change Proposal and reason, not one per delivery.
// Review of v5Workflow reactivates on a push to the Change Proposal; Attempt
// 1 completes on Pull Request #2, which a maintainer closes. Two pushes to
// omnigrex/issue-1 start no Attempt, and one comment says the Pull Request
// is closed.
func TestRepeatedPushesOnAClosedChangeProposalAreRefusedOnce(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Workflow)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()

		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		humanPush(run, maintainer, "human.txt")
		run.Step()
		humanPush(run, maintainer, "human-again.txt")
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "closed", "")
	})
}

// K4: a continuation that works on the Change Proposal it adopted is told
// so in words that fit a continuation. Development of v5Triggers, which
// takes no change_proposal input, opens Pull Request #2 and waits; its
// continuation's prompt names #2 at the head it works on, and does not say
// that interrupted work left it.
func TestAContinuationIsToldOfTheChangeProposalItAdopted(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		head := askOnAnOpenedProposal(t, run, maintainer, issue, read)
		scriptApproval(run)
		answerWithPublication(run, maintainer, issue)
		settle(run)

		prompts := profilePrompts(run, baseline.Developer)
		if len(prompts) != 2 {
			t.Fatalf("Developer prompts = %d, want the asking Turn's and the continuation's", len(prompts))
		}
		continuation := prompts[1]
		if want := fmt.Sprintf("Pull Request #%d at head %s", pullRequest, head); !strings.Contains(continuation, want) {
			t.Errorf("continuation prompt = %q, want it to name the Change Proposal it works on, %q", continuation, want)
		}
		if strings.Contains(continuation, "interrupted work") {
			t.Errorf("continuation prompt = %q, want no word of interrupted work: nothing interrupted it", continuation)
		}
	})
}

// wantNotSaying checks that no Developer App refusal says text.
func wantNotSaying(t *testing.T, run *scenario.Run, text string) {
	t.Helper()
	for _, refusal := range developerComments(t, run, refusedAttempt) {
		if strings.Contains(refusal, text) {
			t.Errorf("Developer App refusal = %q, want it not to say %q", refusal, text)
		}
	}
}

// (e) (pin, V5 r3 F2): a push on a merged association is refused with the
// merged comment, even when the branch's Pull Requests no longer show the
// merge. Attempt 1 of v5Workflow completes on Pull Request #2, which a
// maintainer merges; the maintainer renames the merged branch and pushes a
// new omnigrex/issue-1, so the Pull Requests of omnigrex/issue-1 are none.
// The push, to the association's head ref, is refused because #2 was
// merged, not as closed. Pins against reading the merged association as
// closed and against leaving it to the branch's merged check (r4 integrity
// (e)).
func TestAPushOnAMergedAssociationIsRefusedAsMerged(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Workflow)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		run.MergePullRequest(maintainer, pullRequest)
		run.RenameBranch(maintainer, changeProposalBranch, "greeting-merged")
		run.Step()

		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		humanPush(run, maintainer, "human.txt")
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, fmt.Sprintf("Pull Request #%d, was merged", pullRequest), "")
		wantNotSaying(t, run, "closed")
	})
}

// (f) (pin, V5 r3 F3): a reactivating review of a closed association is
// refused as a push is, in words that name the review. human_fix of
// v5Reactivating reactivates on a changes request; Attempt 1 completes on
// Pull Request #2. A maintainer requests changes on #2 and closes it before
// the review is processed: the review starts no Attempt, and one comment
// says #2 was closed, so the review starts no Stage on it. Pins against the
// review wording (r4 integrity (f)).
func TestAReactivatingReviewOnAClosedChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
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

		scriptPublication(run, "Addressed the requested changes.")
		admitted := len(run.Effects().Admissions)
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, fmt.Sprintf("Pull Request #%d, was closed without being merged, so the review starts no Stage", pullRequest), "")
	})
}

// v5Triage is one development Stage, and triage, which runs on the
// Reviewer Profile, whose Role cannot open a Pull Request, takes no
// change_proposal, and runs on the label work:triage, also from Human
// Handoff.
const v5Triage = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
  triage:
    profile: reviewer
    instructions: Triage the Issue.
    inputs: [issue]
    triggers:
      - github_label: work:triage
        reactivates: true
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

const triageLabel = "work:triage"

// (g) (pin, V5 r3 N2): the refusal of a Stage whose Role cannot open a
// Pull Request applies only to a Stage that takes change_proposal.
// Development ends without an outcome and without a Change Proposal; the
// reactivating work:triage starts Attempt 2 at triage, a Reviewer Stage
// without change_proposal, whose Turn runs. Pins against refusing every
// Stage whose Role cannot open a Pull Request (r4 integrity (g)).
func TestAReactivatedStageWithoutTheChangeProposalInputIsNotRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triage)
		handOffWithoutProposal(t, run, maintainer, issue, read)

		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue needs more detail."))
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, triageLabel)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "triage" {
			t.Fatalf("Attempts = %s, want Attempt 2 at triage", described(item.Attempts))
		}
		if admissions := run.Effects().Admissions; len(admissions) != admitted+1 || admissions[admitted].Stage != "triage" {
			t.Errorf("admissions after work:triage = %+v, want the triage Turn", admissions[admitted:])
		}
		if refusals := developerComments(t, run, refusedAttempt); len(refusals) != 0 {
			t.Errorf("Developer App refusals = %q, want none", refusals)
		}
	})
}

// (h) (pin, Q20): a Work Item whose branch has two open Pull Requests that
// the Developer App opened with its marker adopts neither, since neither is
// the one Change Proposal. Development opens Pull Request #2 onto main and
// ends without an outcome; the Developer App opens a second marked Pull
// Request from omnigrex/issue-1 onto release. omnigrex:run starts Attempt
// 2 with no association, and its Turn works on the branch as a Work Item
// without an open Change Proposal, naming neither Pull Request as its
// Change Proposal. Pins against adopting the first of several (r4
// integrity (h)).
func TestTwoOpenMarkedPullRequestsAreNotAdopted(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		handOffDevelopment(t, run, maintainer, issue, read)
		head := pullRequestHead(run)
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

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Still blocked."))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		if len(item.Attempts) != 2 {
			t.Fatalf("Attempts = %s, want the resumed Attempt 2", described(item.Attempts))
		}
		if adopted, found := association(t, item); found {
			t.Errorf("Change Proposal association = %+v, want none adopted of two open marked Pull Requests", adopted)
		}
		prompts := profilePrompts(run, baseline.Developer)
		if len(prompts) != 2 {
			t.Fatalf("Developer prompts = %d, want the interrupted and the resumed Turn's", len(prompts))
		}
		resumed := prompts[1]
		if !strings.Contains(resumed, "branch "+changeProposalBranch+" already exists at head "+head) {
			t.Errorf("resumed prompt = %q, want the branch %s at head %s, without an open Change Proposal", resumed, changeProposalBranch, head)
		}
		for _, number := range []int{pullRequest, second.Number} {
			if named := fmt.Sprintf("Pull Request #%d at head", number); strings.Contains(resumed, named) {
				t.Errorf("resumed prompt = %q, want it not to name %q as its Change Proposal", resumed, named)
			}
		}
	})
}
