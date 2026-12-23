package configurabletarget_test

// Phase-two slice V10 (plan sections 3.5, 3.8, 3.10, and 3.15 LL5; Q16;
// decisions 0021, 0079, and 0083; orchestrator decisions of 2026-12-11 on
// the V10 brief's open questions 2, 3, 4, 5, 7, and 8): github_label and
// github_command fire on the Work Item's Issue or on its current Change
// Proposal, as the trigger selects with on: change_proposal; label and
// comment actions act on the Issue or, with on: change_proposal, on the
// current Change Proposal, fixed when the action is queued, and are skipped
// without one; and omnigrex:run on the current Change Proposal resumes as on
// the Issue. The current Change Proposal is the association, or else the one
// open Pull Request that the Developer App opened with the Work Item's
// marker from its branch, as for reviews and pushes. Refusals are reported
// on the Issue, and the label is consumed from where it was added.
//
// The tests are written from the plan before the implementation. They pin
// the effect target of the repository, which the readable targets read:
//
//	type Effect struct {
//		...
//		// OnChangeProposal records an action that acts on the Change
//		// Proposal (on: change_proposal); ChangeProposal is the provider's
//		// opaque reference of that Change Proposal, resolved when the
//		// action was queued, or empty when the Work Item had none.
//		OnChangeProposal bool
//		ChangeProposal   json.RawMessage
//	}
//
// The fields are read through their JSON encoding so that the rest of the
// package compiles before they exist.

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// cpFixLabel activates pr_fix on the Change Proposal and issue_fix on
	// the Issue: the target is part of the occurrence.
	cpFixLabel = "work:fix"
	// cpReadyLabel, cpDraftLabel, and cpPublishedLabel are the labels of
	// the V10 actions.
	cpReadyLabel     = "work:ready"
	cpDraftLabel     = "work:draft"
	cpPublishedLabel = "work:published"
	// cpReadyText is the text of the V10 comment actions.
	cpReadyText = "The Change Proposal is ready."
	// humanBranch is the branch of a maintainer's own Pull Request.
	humanBranch = "human/greeting"
)

// v10Stage is a Developer Stage with inputs that the given triggers
// activate, whose publication is reviewed.
func v10Stage(name, inputs, triggers string) string {
	return "  " + name + `:
    profile: developer
    instructions: Address the maintainer's request.
    inputs: ` + inputs + `
    triggers:
` + triggers + `    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`
}

// v10Triggers subscribes Stages to the label work:fix and the command notes
// on the Change Proposal, reactivating, and on the Issue, not reactivating,
// and to the command decide on the Change Proposal for a maintainer.
var v10Triggers = v9Chain(
	v10Stage("pr_fix", "[work_item]", "      - github_label: work:fix\n        on: change_proposal\n        reactivates: true\n") +
		v10Stage("issue_fix", "[work_item]", "      - github_label: work:fix\n") +
		v10Stage("pr_notes", "[comment]", "      - github_command: notes\n        on: change_proposal\n        reactivates: true\n") +
		v10Stage("issue_notes", "[work_item]", "      - github_command: notes\n") +
		v10Stage("decide", "[comment]", "      - github_command: decide\n        on: change_proposal\n        actor: maintain\n        reactivates: true\n"))

// v10Resumable publishes the Change Proposal, which records its
// association, and polishes it in a second Stage that may be blocked.
const v10Resumable = "version: 1\n" + formerDefaultStates + `on_handoff:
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
        actions:
          - omnigrex_event: proposal.published
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
`

// handOffPolish binds the Issue; development publishes the Change Proposal
// and polish is blocked, so the Work Item is in Human Handoff (BLOCKED) with
// its Change Proposal associated.
func handOffPolish(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
	t.Helper()
	scriptProposal(run)
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	item := mustRead(t, read)
	wantHandoff(t, item, handoffBlocked)
	if _, found := association(t, item); !found {
		t.Fatalf("Work Item %+v, want its Change Proposal associated before the Human Handoff", item)
	}
}

// pullRequestLabelsOf returns the labels of the Pull Request number.
func pullRequestLabelsOf(run *scenario.Run, number int) []string {
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Number == number {
			return slices.Clone(pull.Labels)
		}
	}
	return nil
}

// developerCommentsOn returns the bodies of the Developer App's comments on
// the Issue or Pull Request number that contain text.
func developerCommentsOn(t *testing.T, run *scenario.Run, number int, text string) []string {
	t.Helper()
	client, token := developerClient(t, run)
	comments, err := client.ListIssueComments(t.Context(), token, scenario.Owner, scenario.Repository, number)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, comment := range comments {
		if comment.User.Login == developerBot && strings.Contains(comment.Body, text) {
			bodies = append(bodies, comment.Body)
		}
	}
	return bodies
}

// removalsFrom counts the Developer App's removals of label from the Issue
// or Pull Request number.
func removalsFrom(run *scenario.Run, number int, label string) int {
	path := "/repos/acme/widgets/issues/" + strconv.Itoa(number) + "/labels/" + label
	removals := 0
	for _, mutation := range run.Effects().Mutations {
		if mutation.Actor == developerBot && mutation.Method == http.MethodDelete && mutation.Path == path {
			removals++
		}
	}
	return removals
}

// wantConsumedFrom checks that the Developer App removed label from the
// Issue or Pull Request number once and from no other.
func wantConsumedFrom(t *testing.T, run *scenario.Run, what string, number int, label string) {
	t.Helper()
	for _, other := range []int{workItem, pullRequest, 3} {
		want := 0
		if other == number {
			want = 1
		}
		if got := removalsFrom(run, other, label); got != want {
			t.Errorf("%s: the Developer App removed %s from #%d %d times, want %d: consumed from where it was added", what, label, other, got, want)
		}
	}
	if number == pullRequest && slices.Contains(pullRequestLabelsOf(run, pullRequest), label) {
		t.Errorf("%s: Pull Request labels = %q, want %s consumed", what, pullRequestLabelsOf(run, pullRequest), label)
	}
}

// effectTarget returns the target of the effect, read through its JSON
// encoding: whether it acts on the Change Proposal, and the reference of
// that Change Proposal.
func effectTarget(t *testing.T, effect repository.Effect) (bool, json.RawMessage) {
	t.Helper()
	encoded, err := json.Marshal(effect)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	onChangeProposal, found := fields["OnChangeProposal"]
	if !found {
		t.Fatalf("repository.Effect %s has no OnChangeProposal: the effect does not record its target", encoded)
	}
	reference, found := fields["ChangeProposal"]
	if !found {
		t.Fatalf("repository.Effect %s has no ChangeProposal: the effect does not record the Change Proposal it acts on", encoded)
	}
	var on bool
	if err := json.Unmarshal(onChangeProposal, &on); err != nil {
		t.Fatal(err)
	}
	var raw json.RawMessage
	if string(reference) != "null" {
		// A json.RawMessage field encodes its content as is.
		raw = reference
	}
	return on, raw
}

// wantOnPullRequest checks that the effect acts on the Change Proposal
// Pull Request #2.
func wantOnPullRequest(t *testing.T, what string, effect repository.Effect) {
	t.Helper()
	on, reference := effectTarget(t, effect)
	if !on || len(reference) == 0 {
		t.Errorf("%s: effect %+v, want it on the Change Proposal with its reference", what, effect)
		return
	}
	pull, err := githubprovider.DecodePullRequest(reference)
	if err != nil || pull.Number != pullRequest || pull.ID == 0 {
		t.Errorf("%s: effect Change Proposal %s (%+v, %v), want Pull Request #2", what, reference, pull, err)
	}
}

// resumed is what a resume from Human Handoff gave the resumed Turn, and
// what it cost.
type resumed struct {
	prompt     string
	admissions []scenario.Admission
	reads      map[string]int
	refusals   []string
}

// resumeFrom hands the Work Item off with handOff, lets Users and an App
// comment on the Issue and on the Change Proposal, and resumes it with
// omnigrex:run added to the Issue or Pull Request where. It checks that
// the resumed activation is a new activation of the interrupted Stage on
// its Participant, which completes Attempt 2.
func resumeFrom(t *testing.T, target readableTarget, definition string, handOff func(*testing.T, *scenario.Run, fakegithub.User, int, workItemReader), where int) (resumed, *scenario.Run, workItemReader) {
	t.Helper()
	run, maintainer, issue, read := v5Run(t, target, definition)
	handOff(t, run, maintainer, issue, read)
	run.AdvanceClock(time.Minute)
	run.Comment(maintainer, issue, "Use English; the greeting is for everyone.")
	run.Comment(maintainer, pullRequest, "The file name greeting.txt is fine.")
	run.Comment(run.User("bob", fakegithub.Read), pullRequest, "Maybe add a second line later.")
	run.BotComment(scenario.ThirdPartyApp, pullRequest, "ci-helper: the build passed.")
	scriptPublication(run, "Wrote the greeting in English.")
	reads := phaseReads(run, func() {
		run.AddLabel(maintainer, where, legacyStartLabel)
		run.Step()
		settle(run)
	})
	item := mustRead(t, read)
	if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %s, want Attempt 2 resumed by omnigrex:run on #%d and COMPLETED", described(item.Attempts), where)
	}
	interrupted := item.Attempts[0].Activations[len(item.Attempts[0].Activations)-1]
	if again := item.Attempts[1].Activations[0]; again.Stage != interrupted.Stage || again.Participant != interrupted.Participant || again.ID == interrupted.ID {
		t.Errorf("resumed activation %+v, want a new activation of the interrupted %+v on its Participant", again, interrupted)
	}
	prompts := profilePrompts(run, baseline.Developer)
	return resumed{prompt: prompts[len(prompts)-1], admissions: run.Effects().Admissions, reads: reads}, run, read
}

// run-on-change-proposal-resumes (decision 0021, LL5, Q11, Q12): omnigrex:run
// on the current Change Proposal by a write-or-above actor resumes the Work
// Item in Human Handoff exactly as on the Issue: the same Stage on the same
// Participant, the same admissions, and the resumed Turn's prompt, with
// V9's resume context, the same, and it costs the Issue resume's reads
// (TestAResumeFromTheChangeProposalCostsTheIssuesReads). The label is
// removed from the Pull Request, never from the Issue.
func TestRunOnChangeProposalResumes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		definition string
		handOff    func(*testing.T, *scenario.Run, fakegithub.User, int, workItemReader)
	}{
		// The Change Proposal is associated.
		"associated": {v10Resumable, handOffPolish},
		// Development opened the Change Proposal and ended without an
		// outcome: the open Pull Request is current, unassociated (open
		// question 2), and the resume adopts it.
		"adoptable": {v5ResumeWorkflow, handOffDevelopment},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				onIssue, issueRun, _ := resumeFrom(t, target, tc.definition, tc.handOff, workItem)
				onPull, pullRun, read := resumeFrom(t, target, tc.definition, tc.handOff, pullRequest)
				if stableIDs(onPull.prompt) != stableIDs(onIssue.prompt) {
					t.Errorf("the prompt of the Turn resumed from the Change Proposal:\n%s\nwant the Issue resume's:\n%s", onPull.prompt, onIssue.prompt)
				}
				if !reflect.DeepEqual(onPull.admissions, onIssue.admissions) {
					t.Errorf("admissions of the resume from the Change Proposal = %+v, want the Issue resume's %+v", onPull.admissions, onIssue.admissions)
				}
				wantConsumedFrom(t, pullRun, "omnigrex:run on the Change Proposal", pullRequest, legacyStartLabel)
				wantConsumedFrom(t, issueRun, "omnigrex:run on the Issue", workItem, legacyStartLabel)
				if pull, found := association(t, mustRead(t, read)); !found || pull.Number != pullRequest {
					t.Errorf("Change Proposal association = (%+v, %t), want Pull Request #2", pull, found)
				}
				if labels := issueLabelsOf(pullRun); !slices.Equal(labels, issueLabelsOf(issueRun)) {
					t.Errorf("Issue labels = %q, want the Issue resume's %q", labels, issueLabelsOf(issueRun))
				}
			})
		})
	}
}

// run-on-change-proposal-resumes, refusals (open question 8): what refuses
// omnigrex:run on the Issue refuses it on the current Change Proposal, with
// the same report on the Issue and nothing on the Pull Request, and the
// label is consumed from the Pull Request.
func TestRunOnChangeProposalIsRefusedAsOnTheIssue(t *testing.T) {
	t.Parallel()
	for name, play := range map[string]func(t *testing.T, target readableTarget, where int) (*scenario.Run, string, []string){
		"a closed Issue": func(t *testing.T, target readableTarget, where int) (*scenario.Run, string, []string) {
			run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
			handOffDevelopment(t, run, maintainer, issue, read)
			run.CloseIssue(maintainer, issue)
			run.Step()
			settle(run)
			scriptPublication(run, "Published the greeting again.")
			run.AddLabel(maintainer, where, legacyStartLabel)
			run.Step()
			settle(run)
			if item := mustRead(t, read); len(item.Attempts) != 1 {
				t.Errorf("Attempts = %s, want no Attempt 2 of a closed Issue", described(item.Attempts))
			}
			return run, mustRead(t, read).ID, developerComments(t, run, refusedAttempt)
		},
		"a finishing Turn": func(t *testing.T, target readableTarget, where int) (*scenario.Run, string, []string) {
			run, maintainer, issue, read := v5Run(t, target, v5Triggers)
			var receipts []string
			scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
			run.Script(baseline.Developer,
				scriptedagent.OutlastStop(),
				meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
				meanwhile(run, func() { run.AddLabel(maintainer, where, legacyStartLabel) }),
				scriptedagent.Hook(func(context.Context) error {
					receipts = developerComments(t, run, refusedAttempt)
					return nil
				}),
				scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
			scriptPublication(run, "Redid the greeting.")
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			return run, mustRead(t, read).ID, receipts
		},
		"merged work": func(t *testing.T, target readableTarget, where int) (*scenario.Run, string, []string) {
			run, maintainer, issue, read := v5Run(t, target, v5Fixing)
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The maintainer asked for two languages."))
			run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			run.Step()
			settle(run)
			run.MergePullRequest(maintainer, pullRequest)
			run.Step()
			scriptPublication(run, "Addressed the requested changes.")
			run.AddLabel(maintainer, where, legacyStartLabel)
			run.Step()
			settle(run)
			return run, mustRead(t, read).ID, developerComments(t, run, refusedAttempt)
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				_, issueRunItem, onIssue := play(t, target, workItem)
				run, pullRunItem, onPull := play(t, target, pullRequest)
				if len(onIssue) != 1 || !strings.Contains(onIssue[0], "workflow="+issueRunItem+" ") {
					t.Fatalf("refusals of omnigrex:run on the Issue = %q, want one that its marker reports for the Work Item %s", onIssue, issueRunItem)
				}
				wantRefusals(t, "omnigrex:run on the Change Proposal", onPull, []string{strings.ReplaceAll(onIssue[0], issueRunItem, pullRunItem)})
				if posted := developerCommentsOn(t, run, pullRequest, refusedAttempt); len(posted) != 0 {
					t.Errorf("refusals on the Pull Request = %q, want them on the Issue only", posted)
				}
				wantConsumedFrom(t, run, "the refused omnigrex:run", pullRequest, legacyStartLabel)
			})
		})
	}
}

// run-on-change-proposal-resumes, the other cases (decision 0021, Q11, Q16,
// V11): a read-only actor's omnigrex:run on the Change Proposal is ignored
// and the label stays; on an ACTIVE Attempt it is only consumed; on a
// COMPLETED Attempt it starts Attempt 2 at the Stage of workflow.started;
// and on a Pull Request that is not the Work Item's current Change Proposal,
// though it carries the Work Item's marker, it does nothing.
func TestRunOnChangeProposalOutsideAResume(t *testing.T) {
	t.Parallel()
	t.Run("by a read-only actor", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v10Resumable)
			handOffPolish(t, run, maintainer, issue, read)
			bob := run.User("bob", fakegithub.Read)
			wantNothingMoreFrom(t, run, read, "a read-only actor's omnigrex:run on the Change Proposal", func() {
				run.AddLabel(bob, pullRequest, legacyStartLabel)
			})
			if labels := pullRequestLabelsOf(run, pullRequest); !slices.Contains(labels, legacyStartLabel) {
				t.Errorf("Pull Request labels = %q, want the read-only actor's omnigrex:run left", labels)
			}
		})
	})
	t.Run("on an ACTIVE Attempt", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
			scriptProposal(run, meanwhile(run, func() { run.AddLabel(maintainer, pullRequest, legacyStartLabel) }))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			item := mustRead(t, read)
			if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 1 {
				t.Errorf("Attempts = %s, want the one COMPLETED Attempt with its one activation", described(item.Attempts))
			}
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
				t.Errorf("admitted Stages = %q, want development only", stages)
			}
			wantConsumedFrom(t, run, "omnigrex:run on the Change Proposal of an ACTIVE Attempt", pullRequest, legacyStartLabel)
		})
	})
	t.Run("on a COMPLETED Attempt", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
			completeWalkingSkeleton(t, run, maintainer, issue, read)
			scriptPublication(run, "Improved the greeting.")
			run.AddLabel(maintainer, pullRequest, legacyStartLabel)
			run.Step()
			settle(run)
			item := mustRead(t, read)
			if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
				t.Fatalf("Attempts = %s, want Attempt 2 started by omnigrex:run on the Change Proposal and COMPLETED", described(item.Attempts))
			}
			if activation := item.Attempts[1].Activations[0]; activation.Stage != "development" || activation.Trigger != "workflow.started" {
				t.Errorf("Attempt 2 activation = %+v, want development by workflow.started", activation)
			}
			wantConsumedFrom(t, run, "omnigrex:run on the Change Proposal of a COMPLETED Attempt", pullRequest, legacyStartLabel)
		})
	})
	t.Run("on a Pull Request that is not the current Change Proposal", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v10Resumable)
			handOffPolish(t, run, maintainer, issue, read)
			other := openCopiedPullRequest(t, run, maintainer, read)
			scriptPublication(run, "Wrote the greeting in English.")
			wantNothingMoreFrom(t, run, read, "omnigrex:run on a Pull Request with a copied marker", func() {
				run.AddLabel(maintainer, other, legacyStartLabel)
			})
			if labels := pullRequestLabelsOf(run, other); !slices.Contains(labels, legacyStartLabel) {
				t.Errorf("labels of Pull Request #%d = %q, want omnigrex:run left on a Pull Request that is not the Change Proposal", other, labels)
			}
		})
	})
}

// openCopiedPullRequest opens a maintainer's Pull Request from humanBranch
// with the Work Item's marker copied into its body, and returns its number.
func openCopiedPullRequest(t *testing.T, run *scenario.Run, maintainer fakegithub.User, read workItemReader) int {
	t.Helper()
	run.PushBranch(maintainer, humanBranch, map[string]string{"human.txt": "Hello from a human.\n"})
	number, err := run.GitHub().OpenPullRequest(maintainer, humanBranch, "main", "Another greeting", "Copied.\n\n"+workItemMarker(t, mustRead(t, read).ID))
	if err != nil {
		t.Fatal(err)
	}
	run.Step()
	return number
}

// label-on-change-proposal-starts-stage (Q16, open question 4): a
// github_label trigger that selects the Change Proposal fires on the current
// Pull Request, not on the Issue, and its label is consumed from the Pull
// Request, whether its request waited in the queue or started at once; the
// same label on the Issue activates the Issue's Stage.
func TestLabelOnChangeProposalStartsStage(t *testing.T) {
	t.Parallel()
	t.Run("queued behind development", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := v5Run(t, target, v10Triggers)
			scriptProposal(run, meanwhile(run, func() { run.AddLabel(maintainer, pullRequest, cpFixLabel) }))
			scriptPublication(run, "Addressed the request.")
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "pr_fix", "review"}) {
				t.Errorf("admitted Stages = %q, want development, pr_fix, and review", stages)
			}
			wantConsumedFrom(t, run, "work:fix on the Change Proposal", pullRequest, cpFixLabel)
		})
	})
	t.Run("reactivating a COMPLETED Attempt", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v10Triggers)
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			scriptPublication(run, "Addressed the request.")
			scriptApproval(run)
			run.AddLabel(maintainer, pullRequest, cpFixLabel)
			run.Step()
			settle(run)
			item := mustRead(t, read)
			if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "pr_fix" || item.Attempts[1].State != repository.AttemptCompleted {
				t.Fatalf("Attempts = %s, want Attempt 2 at pr_fix, COMPLETED", described(item.Attempts))
			}
			wantConsumedFrom(t, run, "work:fix on the Change Proposal", pullRequest, cpFixLabel)
		})
	})
	t.Run("the same label on the Issue", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := v5Run(t, target, v10Triggers)
			scriptProposal(run, meanwhile(run, func() { run.AddLabel(maintainer, issue, cpFixLabel) }))
			scriptPublication(run, "Addressed the request.")
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "issue_fix", "review"}) {
				t.Errorf("admitted Stages = %q, want development, issue_fix, and review", stages)
			}
			wantConsumedFrom(t, run, "work:fix on the Issue", workItem, cpFixLabel)
		})
	})
}

// command-on-change-proposal-starts-stage (Q16, Q17): a github_command
// trigger that selects the Change Proposal fires on a new comment on the
// current Pull Request, and the comment's text reaches the Stage as V9's
// comment input, reported, never as a command line; the same command on the
// Issue activates the Issue's Stage.
func TestCommandOnChangeProposalStartsStage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		where  int
		stages []string
	}{
		"on the Change Proposal": {pullRequest, []string{"development", "pr_notes", "review"}},
		"on the Issue":           {workItem, []string{"development", "issue_notes", "review"}},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, _ := v5Run(t, target, v10Triggers)
				scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, tc.where, "/omnigrex notes\n"+v9Note) }))
				scriptPublication(run, "Added the release notes.")
				scriptApproval(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantBound(t, run)
				settle(run)
				if stages := admittedStages(run); !slices.Equal(stages, tc.stages) {
					t.Fatalf("admitted Stages = %q, want %q", stages, tc.stages)
				}
				if tc.where != pullRequest {
					return
				}
				prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "Developer")
				wantReported(t, "the Change Proposal command's text", prompt, v9Note)
				for _, line := range strings.Split(prompt, "\n") {
					if strings.HasPrefix(strings.TrimSpace(line), "/omnigrex") {
						t.Errorf("the pr_notes prompt has the command line %q, want the command's text reported", line)
					}
				}
			})
		})
	}
}

// unauthorized-command-on-change-proposal-ignored (Q16): a command or label
// on the Change Proposal by an actor below its trigger's actor policy, or by
// a non-User, does nothing and posts nothing, on the Pull Request or on the
// Issue; the same command by a maintainer reactivates.
func TestUnauthorizedCommandOnChangeProposalIgnored(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v10Triggers)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)
		if err := run.GitHub().AddAppCollaborator(scenario.ThirdPartyApp, fakegithub.Write); err != nil {
			t.Fatal(err)
		}
		bob := run.User("bob", fakegithub.Read)
		organization := run.GitHub().AddOrganization("acme-org", fakegithub.Write)
		scriptPublication(run, "Applied the decision.")
		scriptApproval(run)
		for what, act := range map[string]func(){
			"a read-only actor's command":     func() { run.Comment(bob, pullRequest, "/omnigrex notes\nPlease.") },
			"a read-only actor's label":       func() { run.AddLabel(bob, pullRequest, cpFixLabel) },
			"an Organization's command":       func() { orgComment(t, run, organization, "/omnigrex notes") },
			"a writer's command for maintain": func() { run.Comment(maintainer, pullRequest, "/omnigrex decide\nShip it.") },
		} {
			wantNothingMoreFrom(t, run, read, what+" on the Change Proposal", act)
		}
		wantNothingFromApp(t, run, read, "a third-party App's command on the Change Proposal", func() {
			run.BotComment(scenario.ThirdPartyApp, pullRequest, "/omnigrex notes")
		})
		carol := run.User("carol", maintain)
		run.Comment(carol, pullRequest, "/omnigrex decide\nShip it.")
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "decide" {
			t.Errorf("Attempts = %s, want a maintainer's decide on the Change Proposal to start Attempt 2 at decide", described(item.Attempts))
		}
	})
}

// wantNothingFromApp is wantNothingMoreFrom for what an App does itself:
// act's own one App mutation is the only one.
func wantNothingFromApp(t *testing.T, run *scenario.Run, read workItemReader, what string, act func()) {
	t.Helper()
	admissions, mutations, before := len(run.Effects().Admissions), appMutations(run), mustRead(t, read)
	act()
	run.Step()
	settle(run)
	if got := len(run.Effects().Admissions); got != admissions {
		t.Errorf("%s: admissions grew from %d to %d, want no Turn", what, admissions, got)
	}
	if got := appMutations(run); got != mutations+1 {
		t.Errorf("%s: App mutations grew from %d to %d, want only the App's own one", what, mutations, got)
	}
	after := mustRead(t, read)
	if len(after.Attempts) != len(before.Attempts) || len(after.Attempts[len(after.Attempts)-1].Activations) != len(before.Attempts[len(before.Attempts)-1].Activations) {
		t.Errorf("%s: Attempts %s, want them as before %s", what, described(after.Attempts), described(before.Attempts))
	}
}

// orgComment comments on the Pull Request as the Organization.
func orgComment(t *testing.T, run *scenario.Run, organization fakegithub.User, body string) {
	t.Helper()
	if err := run.GitHub().Comment(organization, pullRequest, body); err != nil {
		t.Fatal(err)
	}
}

// v10OwnLabel is v10Triggers whose development adds the label work:fix,
// which pr_fix triggers on, to the Change Proposal it published.
var v10OwnLabel = strings.Replace(v10Triggers,
	"          - omnigrex_event: proposal.published\n",
	"          - omnigrex_event: proposal.published\n          - github_label_add: work:fix\n            on: change_proposal\n", 1)

// omnigrex-authored-change-proposal-events-ignored (Q14, Q16): labels and
// comments that Omnigrex's Apps put on the Change Proposal, also with write
// permission and also by V10's own actions, never fire a trigger or resume.
func TestOmnigrexAuthoredChangeProposalEventsIgnored(t *testing.T) {
	t.Parallel()
	t.Run("labels and commands of the Apps", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v10Triggers)
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			for _, app := range []string{scenario.DeveloperApp, scenario.ReviewerApp} {
				if err := run.GitHub().AddAppCollaborator(app, fakegithub.Write); err != nil {
					t.Fatal(err)
				}
			}
			scriptPublication(run, "Added the release notes.")
			scriptApproval(run)
			wantNothingFromApp(t, run, read, "the Developer App's label", func() { addLabelAsApp(t, run, scenario.DeveloperApp, pullRequest, cpFixLabel) })
			wantNothingFromApp(t, run, read, "the Developer App's command", func() { run.BotComment(scenario.DeveloperApp, pullRequest, "/omnigrex notes") })
			wantNothingFromApp(t, run, read, "the Reviewer App's command", func() { run.BotComment(scenario.ReviewerApp, pullRequest, "/omnigrex notes") })
			run.Comment(maintainer, pullRequest, "/omnigrex notes\n"+v9Note)
			run.Step()
			settle(run)
			if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "pr_notes" {
				t.Errorf("Attempts = %s, want the maintainer's notes on the Change Proposal to start Attempt 2 at pr_notes", described(item.Attempts))
			}
		})
	})
	t.Run("the label of V10's own action", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := v5Run(t, target, v10OwnLabel)
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			if labels := pullRequestLabelsOf(run, pullRequest); !slices.Contains(labels, cpFixLabel) {
				t.Fatalf("Pull Request labels = %q, want the action's work:fix", labels)
			}
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Errorf("admitted Stages = %q, want no pr_fix of Omnigrex's own label", stages)
			}
		})
	})
	t.Run("an App's omnigrex:run in Human Handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v10Resumable)
			handOffPolish(t, run, maintainer, issue, read)
			if err := run.GitHub().AddAppCollaborator(scenario.DeveloperApp, fakegithub.Write); err != nil {
				t.Fatal(err)
			}
			scriptPublication(run, "Wrote the greeting in English.")
			wantNothingFromApp(t, run, read, "the Developer App's omnigrex:run on the Change Proposal", func() {
				addLabelAsApp(t, run, scenario.DeveloperApp, pullRequest, legacyStartLabel)
			})
			run.RemoveLabel(maintainer, pullRequest, legacyStartLabel)
			run.AddLabel(maintainer, pullRequest, legacyStartLabel)
			run.Step()
			settle(run)
			if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
				t.Errorf("Attempts = %s, want the maintainer's omnigrex:run on the Change Proposal to resume", described(item.Attempts))
			}
		})
	})
}

// v10Summary is the Developer's declaration, which the comment actions
// append: a secret that the default redaction hides, a mention, and a
// command line, which the neutral rendering of V8 defuses.
var v10Summary = secretSummary + "\nThanks @bob for the idea.\n/omnigrex notes"

// v10Actions acts on the Change Proposal and on the Issue, in this order,
// when development publishes.
const v10Actions = "version: 1\n" + formerDefaultStates + `stages:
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
        actions:
          - github_label_add: work:ready
            on: change_proposal
          - github_comment:
              text: The Change Proposal is ready.
              include_agent_output: true
            on: change_proposal
          - github_label_remove: work:draft
            on: change_proposal
          - github_comment:
              text: The Change Proposal is ready.
              include_agent_output: true
          - github_label_add: work:published
`

// actions-on-change-proposal (plan section 3.8, Q14, open question 3):
// github_label_add, github_comment, and github_label_remove with the Change
// Proposal target act on the current Pull Request, in declared order with
// the Issue's actions, idempotently under the effect's key: a call whose
// response is lost after GitHub applied it is not applied again. The
// comment on the Pull Request carries the Omnigrex marker and is rendered
// as the same comment on the Issue is, by V8's neutral rendering with its
// default redaction. Each effect records its target and the Change Proposal
// it was queued for.
func TestActionsOnChangeProposal(t *testing.T) {
	t.Parallel()
	const labels = "/repos/acme/widgets/issues/2/labels"
	for name, fault := range map[string]*fakegithub.Fault{
		"without faults": nil,
		"a label addition whose response is lost": {
			Method: http.MethodPost, Path: labels, Body: cpReadyLabel, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		},
		"a comment whose response is lost": {
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/2/comments", Body: cpReadyText, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		},
		"a label removal whose response is lost": {
			Method: http.MethodDelete, Path: labels + "/" + cpDraftLabel, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v10Actions)
				var hits func() int
				if fault != nil {
					hits = run.GitHub().InjectFault(*fault)
				}
				run.Script(baseline.Developer,
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
					meanwhile(run, func() { run.AddLabel(maintainer, pullRequest, cpDraftLabel) }),
					scriptedagent.Finish(baseline.OutcomePublished, v10Summary))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantBound(t, run)
				settle(run)

				wantEffectSequence(t, run, append(slices.Clone(publication),
					`POST /repos/acme/widgets/issues/2/labels labels="work:ready"`,
					`POST /repos/acme/widgets/issues/2/comments class="omnigrex"`,
					`DELETE /repos/acme/widgets/issues/2/labels/work:draft labels="work:draft"`,
					`POST /repos/acme/widgets/issues/1/comments class="omnigrex"`,
					`POST /repos/acme/widgets/issues/1/labels labels="work:published"`,
				))
				if got := pullRequestLabelsOf(run, pullRequest); !slices.Equal(got, []string{cpReadyLabel}) {
					t.Errorf("Pull Request labels = %q, want work:ready only", got)
				}
				onPull, onIssue := developerCommentsOn(t, run, pullRequest, cpReadyText), developerComments(t, run, cpReadyText)
				if len(onPull) != 1 || len(onIssue) != 1 {
					t.Fatalf("comments %q on the Pull Request and %q on the Issue, want one each", onPull, onIssue)
				}
				if !strings.Contains(onPull[0], "<!-- omnigrex:v1 ") {
					t.Errorf("the Pull Request comment %q, want it to carry the Omnigrex marker", onPull[0])
				}
				if published(onPull[0]) != published(onIssue[0]) {
					t.Errorf("the Pull Request comment:\n%s\nwant it rendered as the Issue's:\n%s", published(onPull[0]), published(onIssue[0]))
				}
				if strings.Contains(onPull[0], scenario.ProviderAPIKey) {
					t.Errorf("the Pull Request comment %q, want the secret redacted", onPull[0])
				}
				if hits != nil && hits() != 1 {
					t.Errorf("the fault was hit %d times, want once: the scenario must exercise it", hits())
				}

				item := mustRead(t, read)
				for _, effect := range item.Effects {
					if effect.State != repository.EffectDone {
						t.Errorf("effect %+v, want DONE", effect)
					}
				}
				_, ready := effectOf(t, item, "github_label_add", cpReadyLabel)
				wantOnPullRequest(t, "github_label_add work:ready", ready)
				_, draft := effectOf(t, item, "github_label_remove", cpDraftLabel)
				wantOnPullRequest(t, "github_label_remove work:draft", draft)
				_, onTheIssue := effectOf(t, item, "github_label_add", cpPublishedLabel)
				if on, reference := effectTarget(t, onTheIssue); on || len(reference) != 0 {
					t.Errorf("github_label_add work:published effect target (%t, %s), want the Issue", on, reference)
				}
				comments := 0
				for _, effect := range item.Effects {
					if effect.Kind != "github_comment" {
						continue
					}
					comments++
					if on, _ := effectTarget(t, effect); on && comments != 1 || !on && comments != 2 {
						t.Errorf("github_comment effect %d %+v, want the first on the Change Proposal and the second on the Issue", comments, effect)
					}
				}
			})
		})
	}
}

// v10Skipped is the walking skeleton whose development may finish without
// a Change Proposal, with an action on the Change Proposal that may not
// fail, before an action on the Issue.
var v10Skipped = strings.Replace(walkingSkeleton, "        ends_attempt: true\n",
	"        ends_attempt: true\n      nothing_to_change:\n        kind: done\n        ends_attempt: true\n        actions:\n"+
		"          - github_label_add: work:ready\n            on: change_proposal\n            ignore_failure: false\n"+
		"          - github_comment: Nothing needed to change.\n", 1)

// change-proposal-action-without-proposal-skipped (plan section 3.8,
// decided 2026-12-11): an action on the Change Proposal while the Work Item
// has none ends SKIPPED, consumes no retries, never hands off, also without
// ignore_failure, and the actions after it run.
func TestChangeProposalActionWithoutProposalSkipped(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v10Skipped)
		run.Script(baseline.Developer, scriptedagent.Finish("nothing_to_change", "The greeting already exists."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)
		wantSkipped(t, run, mustRead(t, read))
	})
}

// wantSkipped checks the Work Item of v10Skipped after development found
// nothing to change.
func wantSkipped(t *testing.T, run *scenario.Run, item repository.WorkItem) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
		t.Fatalf("Attempts = %s, want the one Attempt COMPLETED without a Human Handoff", described(item.Attempts))
	}
	_, skipped := effectOf(t, item, "github_label_add", cpReadyLabel)
	// Fix round 1 (integrity nit 5): a SKIPPED effect never acts, so it
	// has no try.
	if skipped.State != repository.EffectSkipped || skipped.Tries != 0 || skipped.IgnoreFailure {
		t.Errorf("effect %+v, want it SKIPPED without a try, though it may not fail", skipped)
	}
	if on, reference := effectTarget(t, skipped); !on || len(reference) != 0 {
		t.Errorf("effect target (%t, %s), want the Change Proposal, which the Work Item did not have", on, reference)
	}
	_, comment := effectOf(t, item, "github_comment", "Nothing needed to change.")
	if comment.State != repository.EffectDone {
		t.Errorf("effect %+v, want the Issue comment after the skipped action DONE", comment)
	}
	if bodies := developerComments(t, run, "Nothing needed to change."); len(bodies) != 1 {
		t.Errorf("Issue comments = %q, want the one of the action after the skipped one", bodies)
	}
	for _, mutation := range run.Effects().Mutations {
		if strings.Contains(mutation.Path, "/labels") && mutation.Details["labels"] == cpReadyLabel {
			t.Errorf("mutation %+v, want no label work:ready anywhere", mutation)
		}
	}
	if labels := issueLabelsOf(run); !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
		t.Errorf("Issue labels = %q, want COMPLETED, without a Human Handoff", labels)
	}
}

// The skipped action is logged (plan section 3.8): a line of the
// coordinator's log names the skip, the action's kind, and the missing
// Change Proposal.
func TestASkippedChangeProposalActionIsLogged(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v10Skipped))
	run.Script(baseline.Developer, scriptedagent.Finish("nothing_to_change", "The greeting already exists."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantBound(t, run)
	settle(run)
	wantSkipped(t, run, composedWorkItem(t, composed))
	skip, changeProposal := regexp.MustCompile(`(?i)skip`), regexp.MustCompile(`(?i)change.?proposal`)
	logged.mutex.Lock()
	lines := logged.buffer.String()
	logged.mutex.Unlock()
	for line := range strings.Lines(lines) {
		if skip.MatchString(line) && changeProposal.MatchString(line) && strings.Contains(line, "github_label_add") {
			return
		}
	}
	t.Errorf("the coordinator's log has no line that names the skipped github_label_add without a Change Proposal:\n%s", lines)
}

// v10ProposalInputs subscribes Stages that require the change_proposal
// input to the label work:fix and the command notes on the Change Proposal.
var v10ProposalInputs = v9Chain(
	v10Stage("pr_fix", "[work_item, change_proposal]", "      - github_label: work:fix\n        on: change_proposal\n        reactivates: true\n") +
		v10Stage("pr_notes", "[comment, change_proposal]", "      - github_command: notes\n        on: change_proposal\n        reactivates: true\n"))

// Orchestrator decision of 2026-12-12 on the V10 test author's question 2:
// a trigger on the Change Proposal provides the change_proposal input, the
// current Change Proposal it fired on at its live head, as an emitted
// event's does: the Turn's admission and prompt name Pull Request #2 at
// the head it had when the label or command arrived.
func TestAChangeProposalTriggerSuppliesTheChangeProposalInput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stage string
		act   func(run *scenario.Run, maintainer fakegithub.User)
	}{
		"a label": {"pr_fix", func(run *scenario.Run, maintainer fakegithub.User) { run.AddLabel(maintainer, pullRequest, cpFixLabel) }},
		"a command": {"pr_notes", func(run *scenario.Run, maintainer fakegithub.User) {
			run.Comment(maintainer, pullRequest, "/omnigrex notes\n"+v9Note)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v10ProposalInputs)
				scriptProposal(run)
				scriptApproval(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantBound(t, run)
				settle(run)
				head := changeProposal(t, run.Effects()).HeadSHA
				scriptPublication(run, "Addressed the request.")
				scriptApproval(run)
				tc.act(run, maintainer)
				run.Step()
				settle(run)
				if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != tc.stage {
					t.Fatalf("Attempts = %s, want Attempt 2 at %s", described(item.Attempts), tc.stage)
				}
				admissions := run.Effects().Admissions
				index := slices.IndexFunc(admissions, func(admission scenario.Admission) bool { return admission.Stage == tc.stage })
				if index < 0 {
					t.Fatalf("admissions = %+v, want one of %s", admissions, tc.stage)
				}
				want := scenario.Input{Kind: scenario.InputPullRequest, Number: pullRequest, Commit: head}
				if !slices.Contains(admissions[index].Inputs, want) {
					t.Errorf("%s inputs = %+v, want the Change Proposal %+v it fired on", tc.stage, admissions[index].Inputs, want)
				}
				prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "Developer")
				if line := "- Change Proposal: Pull Request #2 at head " + head + "."; !strings.Contains(prompt, line) {
					t.Errorf("the %s prompt lacks %q:\n%s", tc.stage, line, prompt)
				}
			})
		})
	}
}
