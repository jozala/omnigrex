package configurabletarget_test

// Phase-two slice V7 fix round 2, after the merge of V5 (human triggers,
// queue, resume): the reconciliation of V7's Issue close and reopen with
// V5's model (decisions M1-M13 of the round), on every readable target.
// They are written before the reconciliation; a test of behaviour the
// merged code already has is a pin, and fails under the mutation its
// report names.
//
// Expected behaviour, beside V5's and V7's:
//
//   - A binding after the Issue was reopened starts the next Attempt through
//     V5's one new-Attempt path (M1): it carries an association whose Pull
//     Request is open, drops one that was closed without being merged and
//     adopts the one open Pull Request of the Work Item's branch that the
//     Developer App opened with the Work Item's marker, with its refs, or
//     works on the existing branch at its head. An association or a branch
//     Pull Request that was merged refuses the rebind with V5's merged
//     comment, once per delivery (M10, M12).
//   - A dormant Work Item is restarted by a binding, omnigrex:run, or a
//     reactivating trigger, which clear Dormant; a restart without a Human
//     Handoff begins at the Stage of workflow.started. A closed Issue
//     refuses every human trigger with a comment (M6).
//   - Every new Attempt retires the clarification rounds of the earlier
//     ones (M7).
//   - The refusal of a trigger on a closed Change Proposal is reported once
//     per Attempt (M11).
//   - The closure consumes the trigger labels of the queued requests it
//     ends (M13), and stops the running activation's Turn (M4).
//   - A retry keeps the head its Turn request froze (M3).

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// closeAndReopen closes the Issue, lets the closure take effect, and
// reopens it: the Work Item is dormant.
func closeAndReopen(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)
	run.ReopenIssue(maintainer, issue)
	run.Step()
	settle(run)
}

// rebind removes the binding label and adds it again, as a maintainer
// restarts a dormant Work Item, and lets the target settle.
func rebind(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.RemoveLabel(maintainer, issue, bindingLabelX)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
}

// openThenClose scripts a Developer Turn that opens the Change Proposal
// and, while the Turn is live, has the maintainer close the Issue: the
// Attempt is cancelled before its outcome, so the Work Item associates no
// Change Proposal, and the Turn is stopped.
func openThenClose(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		meanwhile(run, func() { run.CloseIssue(maintainer, issue) }),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
}

// wantRebound checks that the Work Item is no longer dormant and its
// Attempt 2, started by the rebind with workflow.started, COMPLETED
// without a Human Handoff.
func wantRebound(t *testing.T, item repository.WorkItem) {
	t.Helper()
	if item.Dormant || item.Closed {
		t.Errorf("Work Item dormant %t closed %t, want neither once the rebind started Attempt 2", item.Dormant, item.Closed)
	}
	if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted || item.Attempts[1].Handoff != nil {
		t.Fatalf("Attempts = %s, want the rebound Attempt 2 COMPLETED without a Human Handoff", described(item.Attempts))
	}
	if first := item.Attempts[1].Activations[0]; first.Stage != "development" || first.Trigger != "workflow.started" {
		t.Errorf("Attempt 2 starts with %+v, want development by workflow.started", first)
	}
}

// developerPullRequests counts the Pull Requests the Developer App opened.
func developerPullRequests(run *scenario.Run) int {
	opened := 0
	for _, mutation := range run.Effects().Mutations {
		if mutation.Actor == developerBot && mutation.Method == "POST" && mutation.Path == "/repos/acme/widgets/pulls" {
			opened++
		}
	}
	return opened
}

// I1 / M1: a rebind after the reopen carries the association whose Pull
// Request is still open. Attempt 1 completes on Pull Request #2; the Issue
// is closed and reopened, and the rebound Attempt 2 publishes to #2 again,
// continuing its head, and completes on it: the association keeps its
// refs, and no second Pull Request is opened.
func TestARebindAfterTheReopenCarriesTheOpenChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		closeAndReopen(run, maintainer, issue)
		head := pullRequestHead(run)
		pushed := len(branchPushes(run, changeProposalBranch))

		scriptPublication(run, "Published the greeting again.")
		rebind(run, maintainer, issue)

		item := mustRead(t, read)
		wantRebound(t, item)
		wantAssociationRefs(t, item)
		if opened := developerPullRequests(run); opened != 1 {
			t.Errorf("the Developer App opened %d Pull Requests, want only #%d", opened, pullRequest)
		}
		if pushes := branchPushes(run, changeProposalBranch); len(pushes) != pushed+1 || pushes[pushed]["before"] != head {
			t.Errorf("pushes of %s = %v, want the rebound Turn's publication to continue #%d's head %s", changeProposalBranch, pushes, pullRequest, head)
		}
	})
}

// I1 / M1 (V5 r2 E5): a rebind after the reopen does not carry an
// association whose Pull Request was closed without being merged; it works
// on the existing branch at its head. Attempt 1 completes on Pull Request
// #2, which a maintainer closes with the Issue. The rebound Turn checks out
// the branch head, continues it, opens a new Pull Request, and completes
// Attempt 2 on it: no Human Handoff for the closed #2.
func TestARebindAfterTheReopenDoesNotCarryAClosedChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		head := pullRequestHead(run)
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		closeAndReopen(run, maintainer, issue)
		pushed := len(branchPushes(run, changeProposalBranch))

		run.Script(baseline.Developer,
			scriptedagent.PublishChanges("Wrote the greeting again."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting again."),
			scriptedagent.Finish(baseline.OutcomePublished, "Opened a new Change Proposal."))
		rebind(run, maintainer, issue)

		item := mustRead(t, read)
		wantRebound(t, item)
		if adopted, found := association(t, item); !found || adopted.Number == pullRequest {
			t.Errorf("association = %+v (%t), want the new Pull Request, not the closed #%d", adopted, found, pullRequest)
		}
		if checkouts := run.AgentCheckouts(); len(checkouts) != 2 || checkouts[1] != head {
			t.Errorf("Turn checkouts = %q, want the rebound Turn to check out the branch head %s", checkouts, head)
		}
		if pushes := branchPushes(run, changeProposalBranch); len(pushes) <= pushed || pushes[pushed]["before"] != head {
			t.Errorf("pushes of %s = %v, want the rebound Turn's first publication to continue head %s", changeProposalBranch, pushes, head)
		}
	})
}

// I1 / M1 (Q20, V5 r4 K1): a rebind after the reopen of a Work Item without
// an association adopts the one open Pull Request of its branch. The
// Developer's Turn opens Pull Request #2, and the Issue is closed before it
// declares its outcome. The rebound Turn publishes to #2 and declares
// published: #2 becomes the association with its refs, and no second Pull
// Request is opened.
func TestARebindAfterTheReopenAdoptsTheBranchsOpenChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		openThenClose(run, maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if _, found := association(t, mustRead(t, read)); found {
			t.Fatal("the cancelled Attempt associated a Change Proposal, want none: the scenario must leave #2 to adopt")
		}
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)

		scriptPublication(run, "Published the greeting to the open Change Proposal.")
		rebind(run, maintainer, issue)

		item := mustRead(t, read)
		wantRebound(t, item)
		wantAssociationRefs(t, item)
		if opened := developerPullRequests(run); opened != 1 {
			t.Errorf("the Developer App opened %d Pull Requests, want only #%d", opened, pullRequest)
		}
	})
}

// M10 and M12: a rebind after the reopen of a Work Item whose associated
// Pull Request was merged starts no Attempt. It is refused with V5's
// merged comment, which says to open a new Issue; a redelivery of the
// binding label posts no second comment.
func TestARebindAfterTheReopenOfAMergedChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(keptOpen(walkingSkeleton)))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.MergePullRequest(maintainer, pullRequest)
		run.Step()
		closeAndReopen(run, maintainer, issue)

		scriptPublication(run, "Published the greeting again.")
		admitted := len(run.Effects().Admissions)
		rebind(run, maintainer, issue)
		wantMergedRefusal(t, run, read, admitted)
	})
}

// M10 and M12: the same for a Work Item without an association whose
// branch's Pull Request was merged. The Developer's Turn opens Pull
// Request #2, and the Issue is closed before it declares its outcome; a
// maintainer merges #2 and reopens the Issue.
func TestARebindAfterTheReopenOfAMergedBranchPullRequestIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		openThenClose(run, maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.MergePullRequest(maintainer, pullRequest)
		run.Step()
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)

		scriptPublication(run, "Published the greeting again.")
		admitted := len(run.Effects().Admissions)
		rebind(run, maintainer, issue)
		wantMergedRefusal(t, run, read, admitted)
	})
}

// wantMergedRefusal checks that the rebind started no Attempt 2 and no
// Turn, that one Developer App comment refuses it because the Change
// Proposal was merged and says to open a new Issue, that the binding label
// stays on the Issue (V7 r3 T3), and that a redelivery of the rebind's
// binding label posts no other comment (M12).
func wantMergedRefusal(t *testing.T, run *scenario.Run, read workItemReader, admitted int) {
	t.Helper()
	if item := mustRead(t, read); len(item.Attempts) != 1 {
		t.Errorf("Attempts = %s, want no Attempt 2 on merged work", described(item.Attempts))
	}
	if got := len(run.Effects().Admissions); got != admitted {
		t.Errorf("admissions grew from %d to %d, want no Turn on merged work", admitted, got)
	}
	refusals := developerComments(t, run, "merged")
	if len(refusals) != 1 || !strings.Contains(refusals[0], refusedAttempt) || !strings.Contains(refusals[0], "Open a new Issue") {
		t.Fatalf("Developer App comments on the merge = %q, want one refusing the new Attempt because the Change Proposal was merged", refusals)
	}
	// The refused rebind leaves its binding label on the Issue (V7 r3 T3).
	if !slices.Contains(issueLabelsOf(run), bindingLabelX) {
		t.Errorf("Issue labels = %q, want the refused rebind's %s kept", issueLabelsOf(run), bindingLabelX)
	}
	deliveries := labelDeliveries(t, run, bindingLabelX)
	run.Redeliver(deliveries[len(deliveries)-1].ID)
	run.Step()
	settle(run)
	if again := developerComments(t, run, "merged"); len(again) != 1 {
		t.Errorf("Developer App comments on the merge after the redelivery = %q, want the one refusal only", again)
	}
	if item := mustRead(t, read); len(item.Attempts) != 1 {
		t.Errorf("Attempts after the redelivery = %s, want no Attempt 2", described(item.Attempts))
	}
}

// M6: omnigrex:run restarts a dormant Work Item whose last Attempt the
// closure cancelled, which has no Human Handoff to resume: Attempt 2 begins
// at development, the Stage of workflow.started, clears Dormant, consumes
// omnigrex:run, and completes.
func TestOmnigrexRunRestartsADormantCancelledWorkItemAtWorkflowStarted(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		openThenClose(run, maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)
		if item := mustRead(t, read); !item.Dormant || item.Attempts[0].State != attemptCancelled {
			t.Fatalf("Work Item dormant %t with Attempts %s, want it dormant after the cancelled Attempt 1", item.Dormant, described(item.Attempts))
		}

		scriptPublication(run, "Published the greeting.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if item.Dormant {
			t.Error("the Work Item is still dormant, want omnigrex:run to clear Dormant")
		}
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "development" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 2 at development, COMPLETED", described(item.Attempts))
		}
		if slices.Contains(issueLabelsOf(run), legacyStartLabel) {
			t.Errorf("Issue labels = %q, want %s consumed", issueLabelsOf(run), legacyStartLabel)
		}
	})
}

// M6: omnigrex:run resumes a dormant Work Item whose last Attempt is in
// Human Handoff, at the Stage the Handoff interrupted, and clears Dormant.
// Development ends without an outcome; the Issue is closed, which leaves
// the handed-off Attempt as it is, and reopened.
func TestOmnigrexRunResumesADormantHandedOffWorkItem(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		handOffDevelopment(t, run, maintainer, issue, read)
		closeAndReopen(run, maintainer, issue)
		if item := mustRead(t, read); !item.Dormant || item.Attempts[0].State != repository.AttemptHumanHandoff {
			t.Fatalf("Work Item dormant %t with Attempts %s, want it dormant with Attempt 1 in Human Handoff", item.Dormant, described(item.Attempts))
		}

		scriptPublication(run, "Wrote the greeting in English.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if item.Dormant {
			t.Error("the Work Item is still dormant, want omnigrex:run to clear Dormant")
		}
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "development" || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want Attempt 2 resuming development, COMPLETED", described(item.Attempts))
		}
	})
}

// M6: a reactivating trigger restarts a dormant Work Item at its own Stage
// and clears Dormant, whether the closure cancelled its last Attempt or
// left it COMPLETED.
func TestAReactivatingTriggerRestartsADormantWorkItem(t *testing.T) {
	t.Parallel()
	for name, play := range map[string]func(run *scenario.Run, maintainer fakegithub.User, issue int){
		"COMPLETED": func(run *scenario.Run, maintainer fakegithub.User, issue int) {
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			closeAndReopen(run, maintainer, issue)
		},
		"CANCELLED": func(run *scenario.Run, maintainer fakegithub.User, issue int) {
			openThenClose(run, maintainer, issue)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			run.ReopenIssue(maintainer, issue)
			run.Step()
			settle(run)
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v5Redo(true))
				play(run, maintainer, issue)
				if item := mustRead(t, read); !item.Dormant || item.Attempts[0].State != repository.AttemptState(name) {
					t.Fatalf("Work Item dormant %t with Attempts %s, want it dormant with Attempt 1 %s", item.Dormant, described(item.Attempts), name)
				}

				scriptPublication(run, "Redid the greeting.")
				run.AddLabel(maintainer, issue, redoLabel)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				if item.Dormant {
					t.Error("the Work Item is still dormant, want the reactivating trigger to clear Dormant")
				}
				if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "redo" || item.Attempts[1].State != repository.AttemptCompleted {
					t.Errorf("Attempts = %s, want Attempt 2 at redo, COMPLETED", described(item.Attempts))
				}
			})
		})
	}
}

// M6: no human trigger starts an Attempt of a Work Item whose Issue is
// closed, whatever its last Attempt: omnigrex:run of a handed-off or a
// cancelled one, and a reactivating trigger of a COMPLETED one. Each is
// refused with a comment that says the Issue is closed, and its label is
// consumed.
func TestHumanTriggersOnAClosedIssueAreRefusedWithAComment(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		definition string
		play       func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader)
		label      string
	}{
		"omnigrex:run in Human Handoff": {v5ResumeWorkflow, func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
			handOffDevelopment(t, run, maintainer, issue, read)
			run.CloseIssue(maintainer, issue)
			run.Step()
			settle(run)
		}, legacyStartLabel},
		"omnigrex:run of a cancelled Attempt": {v5ResumeWorkflow, func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
			openThenClose(run, maintainer, issue)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
		}, legacyStartLabel},
		"reactivating trigger of a COMPLETED Attempt": {v5Redo(true), func(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			run.CloseIssue(maintainer, issue)
			run.Step()
			settle(run)
		}, redoLabel},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, test.definition)
				test.play(t, run, maintainer, issue, read)
				if item := mustRead(t, read); !item.Closed {
					t.Fatalf("Work Item = %+v, want it closed", item)
				}

				scriptPublication(run, "Published the greeting again.")
				admitted := len(run.Effects().Admissions)
				run.AddLabel(maintainer, issue, test.label)
				run.Step()
				settle(run)

				if item := mustRead(t, read); len(item.Attempts) != 1 {
					t.Errorf("Attempts = %s, want no Attempt 2 of a closed Issue", described(item.Attempts))
				}
				if got := len(run.Effects().Admissions); got != admitted {
					t.Errorf("admissions grew from %d to %d, want no Turn", admitted, got)
				}
				refusals := developerComments(t, run, refusedAttempt)
				if len(refusals) != 1 || !strings.Contains(refusals[0], "closed") {
					t.Errorf("Developer App refusals = %q, want one that says the Issue is closed", refusals)
				}
				if slices.Contains(issueLabelsOf(run), test.label) {
					t.Errorf("Issue labels = %q, want %s consumed", issueLabelsOf(run), test.label)
				}
			})
		})
	}
}

// v7ClarifyingRedo is clarifyingWorkflow with V5's redo Stage, which the
// label work:redo starts in a new Attempt after the Attempt ended.
var v7ClarifyingRedo = clarifyingWorkflow + `  redo:
    profile: developer
    instructions: Redo the Change Proposal from scratch.
    inputs: [work_item]
    triggers:
      - github_label: work:redo
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// askThenEndWithoutOutcome scripts a Developer Turn that asks a question
// of a clarification round and ends without an accepted outcome, so the
// Attempt moves to Human Handoff (NO_OUTCOME) with the round unanswered.
func askThenEndWithoutOutcome(run *scenario.Run) {
	run.Script(baseline.Developer,
		scriptedagent.Ask("language", baseline.Question),
		scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
}

// wantEarlierRoundRetired plays a new Attempt whose Turn, while it is live,
// gets an answer to round, a round of the earlier Attempt, and checks that
// the answer is refused: it gets no receipt and reaches no Turn of the new
// Attempt. The earlier Attempt opened no Change Proposal, so the new
// Attempt's Turn opens one, whose evidence its published outcome needs.
func wantEarlierRoundRetired(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader, round string, start func()) {
	t.Helper()
	var before, during int
	scriptProposal(run,
		scriptedagent.Hook(func(context.Context) error {
			before = len(omnigrexCommentBodies(t, run))
			return nil
		}),
		meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex answer "+round+"\nUse English.") }),
		scriptedagent.Hook(func(context.Context) error {
			during = len(omnigrexCommentBodies(t, run))
			return nil
		}))
	admitted := len(run.Effects().Admissions)
	start()
	run.Step()
	settle(run)

	if during != before {
		t.Errorf("Omnigrex comments grew from %d to %d on the answer to round %s, want no receipt: the new Attempt retired the earlier Attempt's rounds", before, during, round)
	}
	// An accepted answer would fence the Turn's publication until it
	// yields (V6), so the new Attempt completes only when it is refused.
	if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %s, want Attempt 2 COMPLETED", described(item.Attempts))
	}
	for _, admission := range run.Effects().Admissions[admitted:] {
		for _, input := range admission.Inputs {
			if input.Kind == scenario.InputAnswer {
				t.Errorf("the new Attempt's Turn input %+v, want no answer to the earlier Attempt's round", input)
			}
		}
	}
}

// M7: a resume retires the clarification rounds of the Attempt it resumes.
// Development asks a question and ends without an outcome; omnigrex:run
// resumes it in Attempt 2, during whose Turn the maintainer answers the
// question of Attempt 1.
func TestAResumeRetiresTheEarlierAttemptsRounds(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, clarifyingWorkflow)
		askThenEndWithoutOutcome(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		round := latestRound(t, run)

		wantEarlierRoundRetired(t, run, maintainer, issue, read, round, func() { run.AddLabel(maintainer, issue, legacyStartLabel) })
	})
}

// M7: a reactivation retires the clarification rounds of the Attempt
// before it, as a resume does. Development asks a question and ends
// without an outcome; work:redo reactivates the Work Item at redo.
func TestAReactivationRetiresTheEarlierAttemptsRounds(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v7ClarifyingRedo)
		askThenEndWithoutOutcome(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		round := latestRound(t, run)

		wantEarlierRoundRetired(t, run, maintainer, issue, read, round, func() { run.AddLabel(maintainer, issue, redoLabel) })
	})
}

// M11: the refusal of a trigger on a closed Change Proposal is reported
// once per closed Pull Request, kind of trigger, and Attempt. Attempt 1 of
// v5Workflow completes on Pull Request #2, which a maintainer closes; a push
// is refused. The maintainer reopens #2 and pushes, which reactivates
// review in Attempt 2; review approves. The maintainer closes #2 again and
// pushes: the refusal is reported again.
func TestAClosedChangeProposalRefusalIsReportedAgainInALaterAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Workflow)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		humanPush(run, maintainer, "human.txt")
		run.Step()
		settle(run)
		if refusals := developerComments(t, run, refusedAttempt); len(refusals) != 1 || !strings.Contains(refusals[0], "closed") {
			t.Fatalf("Developer App refusals = %q, want one for the push on the closed #%d", refusals, pullRequest)
		}

		run.ReopenPullRequest(maintainer, pullRequest)
		run.Step()
		scriptApproval(run)
		humanPush(run, maintainer, "human-again.txt")
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want the push on the reopened #%d to reactivate review in Attempt 2, COMPLETED", described(item.Attempts), pullRequest)
		}

		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		scriptApproval(run)
		humanPush(run, maintainer, "human-once-more.txt")
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 2 {
			t.Errorf("Attempts = %s, want no Attempt 3 on the closed #%d", described(item.Attempts), pullRequest)
		}
		if refusals := developerComments(t, run, refusedAttempt); len(refusals) != 2 {
			t.Errorf("Developer App refusals = %q, want a second one for the push on #%d closed again after Attempt 2", refusals, pullRequest)
		}
	})
}

// M13: the closure consumes the trigger labels of the queued requests it
// ends, as a Human Handoff does (V5 r2 nit). While development of
// v5Triggers runs, work:notes queues notes; the maintainer then closes the
// Issue. The cancelled Attempt's queued notes never runs, and its label is
// removed.
func TestAClosureConsumesTheLabelsOfTheQueuedRequests(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var queued []string
		scriptProposal(run,
			meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }),
			labelsNow(run, &queued),
			meanwhile(run, func() { run.CloseIssue(maintainer, issue) }))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		if !slices.Contains(queued, notesLabel) {
			t.Fatalf("Issue labels while notes was queued = %q, want %s kept until notes starts or ends", queued, notesLabel)
		}
		item := mustRead(t, read)
		wantCancelled(t, item)
		if notes := activationsOf(item.Attempts[0], "notes"); len(notes) != 1 || notes[0].State != repository.ActivationEnded {
			t.Errorf("notes activations = %+v, want the queued one ENDED by the closure", notes)
		}
		if slices.Contains(issueLabelsOf(run), notesLabel) {
			t.Errorf("Issue labels = %q, want %s consumed with the request the closure ended", issueLabelsOf(run), notesLabel)
		}
	})
}

// M4: the closure stops the Turn of the running activation, on that
// activation, not on the Attempt's latest one. While development of
// v5Triggers runs, work:notes queues notes behind it; the maintainer then
// closes the Issue. The one stop_turn is development's, for its Turn
// request, and it is DONE.
func TestTheClosureStopsTheRunningActivationsTurn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run,
			meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }),
			meanwhile(run, func() { run.CloseIssue(maintainer, issue) }))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		item := mustRead(t, read)
		wantCancelled(t, item)
		development := activationsOf(item.Attempts[0], "development")
		notes := activationsOf(item.Attempts[0], "notes")
		if len(development) != 1 || len(notes) != 1 {
			t.Fatalf("Attempt 1 = %s, want development and the queued notes", described(item.Attempts))
		}
		stops := effectsOf(item, "stop_turn")
		if len(stops) != 1 || stops[0].Activation != development[0].ID || stops[0].Value != development[0].TurnRequestID || stops[0].State != repository.EffectDone {
			t.Errorf("stop_turn effects = %+v, want one DONE on the running development %s for its Turn request %s", stops, development[0].ID, development[0].TurnRequestID)
		}
		if development[0].Stopping {
			t.Errorf("development = %+v, want its stopping ended once its Turn finished", development[0])
		}
	})
}

// M3: an infrastructure retry is the same Turn request as the one it
// retries: it works on the head that request froze. Development publishes
// Pull Request #2; review's Turn crashes after a maintainer pushed to
// omnigrex/w-1 while it ran. Its retry checks out the head the crashed
// Turn checked out, not the pushed one.
func TestARetryKeepsTheHeadItsRequestFroze(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := deployedRun(t, target, workflowFile(reviewWorkflow), 1)
		scriptProposal(run)
		var pushed string
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error {
				pushed = humanPush(run, maintainer, "human.txt")
				return nil
			}),
			scriptedagent.Crash())
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		review := activationsOf(mustRead(t, read).Attempts[0], "review")
		if len(review) != 1 || review[0].TurnRequestID != repository.RetryRequest(review[0].ID) {
			t.Fatalf("review activations = %+v, want one whose Turn was retried once", review)
		}
		checkouts := run.AgentCheckouts()
		if len(checkouts) != 3 {
			t.Fatalf("Turn checkouts = %q, want development's, review's, and its retry's", checkouts)
		}
		if checkouts[2] != checkouts[1] || checkouts[2] == pushed {
			t.Errorf("Turn checkouts = %q, want the retry to check out the crashed review's head %s, not the pushed %s", checkouts, checkouts[1], pushed)
		}
	})
}
