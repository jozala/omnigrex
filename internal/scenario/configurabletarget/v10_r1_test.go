package configurabletarget_test

// Phase-two slice V10, fix round 1 (orchestrator decisions of 2026-12-12
// on the correctness and integrity reviews of round 1):
//
//   - A label trigger made on a Pull Request is consumed from exactly that
//     Pull Request, whatever the Work Item's Change Proposal is when its
//     queued request is consumed (correctness, scenario B).
//   - A github_label trigger or the command of an action on a Change Proposal that was
//     closed without being merged is refused as a github_pull_request_review
//     on it is: as abandoned, with the same report, naming the trigger, and
//     no Attempt starts (correctness, scenario A). Its label is consumed from
//     the Pull Request, as every refused trigger label is.
//   - A copied marker alone fires no label or command trigger, and a Pull
//     Request of the Work Item's branch that is not adoptable is no current
//     Change Proposal (decision 0021; integrity M1a); nor does a copied
//     marker resume (M1b).
//   - A Change Proposal action acts on the Change Proposal fixed when it was
//     queued, also on a retry after the Work Item's Change Proposal changed
//     (open question 3; integrity M6).

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// v10Reopened is the number of the Pull Request that a Developer Turn
// opens from the Work Item's branch after Pull Request #2 was closed.
const v10Reopened = 3

// Correctness scenario B, as far as a Turn can reach it: work:fix on the
// associated Pull Request #2 waits in the queue behind a pr_notes Turn,
// during which a maintainer closes #2, which hands the Attempt off
// (CHANGE_PROPOSAL_CHANGED). omnigrex:run on the Issue resumes without a
// Change Proposal, and the resumed Turn opens and declares #3. The label
// is consumed from #2, where it was added, once, and #3's labels are left
// alone. (A Turn whose scope holds #2 cannot open #3, and the closure of
// #2 ends the queued request with the Human Handoff, so the association
// cannot become #3 while the request still waits.)
func TestAQueuedChangeProposalLabelIsConsumedWhereItWasAdded(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v10Triggers)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)

		run.Script(baseline.Developer,
			meanwhile(run, func() { run.AddLabel(maintainer, pullRequest, cpFixLabel) }),
			meanwhile(run, func() { run.ClosePullRequest(maintainer, pullRequest) }),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
		run.Comment(maintainer, pullRequest, "/omnigrex notes\n"+v9Note)
		run.Step()
		settle(run)
		handedOff := mustRead(t, read)
		if len(handedOff.Attempts) != 2 || handedOff.Attempts[1].State != repository.AttemptHumanHandoff {
			t.Fatalf("Attempts = %s, want Attempt 2 handed off after the closure of #2", described(handedOff.Attempts))
		}

		run.Script(baseline.Developer,
			scriptedagent.PublishChanges("Added the release notes again."),
			scriptedagent.OpenChangeProposal("Add a greeting again", "Adds the greeting on a new Change Proposal."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes again."))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if pull, found := association(t, item); !found || pull.Number != v10Reopened {
			t.Fatalf("Change Proposal association = (%+v, %t), want the new Pull Request #%d; Attempts %s", pull, found, v10Reopened, described(item.Attempts))
		}
		if got := removalsFrom(run, pullRequest, cpFixLabel); got != 1 {
			t.Errorf("the Developer App removed work:fix from #2 %d times, want once: consumed where it was added", got)
		}
		if labels := pullRequestLabelsOf(run, pullRequest); slices.Contains(labels, cpFixLabel) {
			t.Errorf("labels of #2 = %q, want work:fix consumed", labels)
		}
		wantNoLabelMutationOf(t, run, v10Reopened)
	})
}

// wantNoLabelMutationOf checks that no Omnigrex App changed the labels of
// the Issue or Pull Request number.
func wantNoLabelMutationOf(t *testing.T, run *scenario.Run, number int) {
	t.Helper()
	prefix := "/repos/acme/widgets/issues/" + strconv.Itoa(number) + "/labels"
	for _, mutation := range run.Effects().Mutations {
		if (mutation.Actor == developerBot || mutation.Actor == scenario.ReviewerApp+"[bot]") && strings.HasPrefix(mutation.Path, prefix) {
			t.Errorf("mutation %+v, want #%d's labels left alone", mutation, number)
		}
	}
}

// v10ClosedTriggers is v10Resumable with the label work:fix and the command
// notes on the Change Proposal, both reactivating from Human Handoff.
const v10ClosedTriggers = v10Resumable + `  pr_fix:
    profile: developer
    instructions: Address the maintainer's request.
    inputs: [work_item]
    triggers:
      - github_label: work:fix
        on: change_proposal
        reactivates: true
      - omnigrex_action: notes
        description: Runs notes.
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// Correctness scenario A: in Human Handoff, after a maintainer closed the
// associated Pull Request #2 without merging it, a reactivating label or
// command on #2 is refused as a review of #2 is (V5 r3 F3, r4 (f)): no
// Attempt starts and no budget is spent, and one report on the Issue says
// #2 was closed, so the trigger starts no Stage on it, under the key of the
// closed Change Proposal, the kind of trigger, and the Attempt it follows.
// The label is consumed from #2, as a refused trigger label is.
func TestATriggerOnAClosedChangeProposalIsRefusedAsAReviewIs(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		noun string
		act  func(run *scenario.Run, maintainer fakegithub.User)
	}{
		"a label": {"label", func(run *scenario.Run, maintainer fakegithub.User) { run.AddLabel(maintainer, pullRequest, cpFixLabel) }},
		"a command": {"command", func(run *scenario.Run, maintainer fakegithub.User) {
			run.Comment(maintainer, pullRequest, "/omnigrex notes\n"+v9Note)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v10ClosedTriggers)
				handOffPolish(t, run, maintainer, issue, read)
				run.ClosePullRequest(maintainer, pullRequest)
				run.Step()
				settle(run)

				scriptPublication(run, "Addressed the request.")
				admitted := len(run.Effects().Admissions)
				tc.act(run, maintainer)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff {
					t.Errorf("Attempts = %s, want Attempt 1 still in Human Handoff", described(item.Attempts))
				}
				if fix := activationsOf(item.Attempts[0], "pr_fix"); len(fix) != 0 {
					t.Errorf("pr_fix activations = %+v, want none: no budget spent", fix)
				}
				if got := len(run.Effects().Admissions); got != admitted {
					t.Errorf("admissions grew from %d to %d, want no Turn", admitted, got)
				}
				wantRefusals(t, "the "+tc.noun+" on the closed Change Proposal", developerComments(t, run, refusedAttempt), []string{refusal(item.ID,
					"its Change Proposal, Pull Request #2, was closed without being merged, so the "+tc.noun+" starts no Stage on it. Reopen the Pull Request to work on it again.",
					"attempt-refused-closed-1-2-"+tc.noun)})
				if posted := developerCommentsOn(t, run, pullRequest, refusedAttempt); len(posted) != 0 {
					t.Errorf("refusals on the Pull Request = %q, want them on the Issue only", posted)
				}
				if tc.noun == "label" {
					wantConsumedFrom(t, run, "work:fix on the closed Change Proposal", pullRequest, cpFixLabel)
				}
			})
		})
	}
}

// Decision 0021, integrity M1a: while development runs and the Work Item
// has no association yet, its current Change Proposal is the Pull Request
// #2 that development opened. A label or command trigger on a maintainer's
// Pull Request #3 into which the Work Item's marker was copied does
// nothing: no Turn, no Omnigrex mutation, and the label stays on #3.
func TestACopiedMarkerFiresNoChangeProposalTrigger(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(run *scenario.Run, maintainer fakegithub.User, number int){
		"a label": func(run *scenario.Run, maintainer fakegithub.User, number int) {
			run.AddLabel(maintainer, number, cpFixLabel)
		},
		"a command": func(run *scenario.Run, maintainer fakegithub.User, number int) {
			run.Comment(maintainer, number, "/omnigrex notes\n"+v9Note)
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v10Triggers)
				var copied, mutations int
				scriptProposal(run, meanwhile(run, func() {
					if _, found := association(t, mustRead(t, read)); found {
						t.Fatal("development recorded an association, want none while it runs")
					}
					copied = openCopiedPullRequest(t, run, maintainer, read)
					mutations = appMutations(run)
					act(run, maintainer, copied)
				}))
				scriptPublication(run, "Addressed the request.")
				scriptApproval(run)
				scriptApproval(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantBound(t, run)
				settle(run)
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
					t.Errorf("admitted Stages = %q, want no Stage of a trigger on #%d", stages, copied)
				}
				wantNoMutationOf(t, run, copied, mutations)
				if name == "a label" && !slices.Contains(pullRequestLabelsOf(run, copied), cpFixLabel) {
					t.Errorf("labels of #%d = %q, want work:fix left", copied, pullRequestLabelsOf(run, copied))
				}
			})
		})
	}
}

// wantNoMutationOf checks that no Omnigrex App mutated the Issue or Pull
// Request number since mutations.
func wantNoMutationOf(t *testing.T, run *scenario.Run, number, mutations int) {
	t.Helper()
	prefix := "/repos/acme/widgets/issues/" + strconv.Itoa(number) + "/"
	for _, mutation := range run.Effects().Mutations[mutations:] {
		if (mutation.Actor == developerBot || mutation.Actor == scenario.ReviewerApp+"[bot]") && len(mutation.Path) >= len(prefix) && mutation.Path[:len(prefix)] == prefix {
			t.Errorf("mutation %+v, want none of #%d", mutation, number)
		}
	}
}

// openBranchPullRequest pushes to the Work Item's branch as the maintainer
// and opens a maintainer's Pull Request from it, with the Work Item's
// marker copied, and returns its number: a Pull Request of the Work Item's
// branch that the Developer App did not open is not adoptable.
func openBranchPullRequest(t *testing.T, run *scenario.Run, maintainer fakegithub.User, read workItemReader) int {
	t.Helper()
	humanPush(run, maintainer, "human.txt")
	number, err := run.GitHub().OpenPullRequest(maintainer, changeProposalBranch, "main", "Add a greeting", "Copied.\n\n"+workItemMarker(t, mustRead(t, read).ID))
	if err != nil {
		t.Fatal(err)
	}
	run.Step()
	return number
}

// v10UnadoptedTriggers is v5ResumeWorkflow with a Stage that the label
// work:fix on the Change Proposal starts, also from Human Handoff.
const v10UnadoptedTriggers = v5ResumeWorkflow + `  pr_fix:
    profile: developer
    instructions: Address the maintainer's request.
    inputs: [work_item]
    triggers:
      - github_label: work:fix
        on: change_proposal
        reactivates: true
      - omnigrex_action: notes
        description: Runs notes.
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// Decision 0021, integrity M1a and M1b: in Human Handoff without a Change
// Proposal, a maintainer's Pull Request from the Work Item's branch with
// its marker copied is no current Change Proposal, since the Developer App
// did not open it: a reactivating label or command on it, and omnigrex:run
// on it, do nothing, and the labels stay.
func TestANonAdoptablePullRequestOfTheBranchIsNoChangeProposal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		label string
		act   func(run *scenario.Run, maintainer fakegithub.User, number int)
	}{
		"a trigger label": {cpFixLabel, func(run *scenario.Run, maintainer fakegithub.User, number int) {
			run.AddLabel(maintainer, number, cpFixLabel)
		}},
		"a trigger command": {"", func(run *scenario.Run, maintainer fakegithub.User, number int) {
			run.Comment(maintainer, number, "/omnigrex notes\n"+v9Note)
		}},
		"omnigrex:run": {legacyStartLabel, func(run *scenario.Run, maintainer fakegithub.User, number int) {
			run.AddLabel(maintainer, number, legacyStartLabel)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v10UnadoptedTriggers)
				handOffWithoutProposal(t, run, maintainer, issue, read)
				number := openBranchPullRequest(t, run, maintainer, read)
				scriptPublication(run, "Addressed the request.")
				mutations := len(run.Effects().Mutations)
				wantNothingMoreFrom(t, run, read, name+" on a Pull Request of the branch that is not adoptable", func() { tc.act(run, maintainer, number) })
				wantNoMutationOf(t, run, number, mutations)
				if tc.label != "" && !slices.Contains(pullRequestLabelsOf(run, number), tc.label) {
					t.Errorf("labels of #%d = %q, want %s left", number, pullRequestLabelsOf(run, number), tc.label)
				}
			})
		})
	}
}

// v10HandoffOnProposal is v5ResumeWorkflow whose on_handoff comments on
// the Change Proposal.
var v10HandoffOnProposal = strings.Replace(v5ResumeWorkflow,
	"on_handoff:\n  - github_comment: A human needs to take over.\n",
	"on_handoff:\n  - github_comment: A human needs to take over.\n    on: change_proposal\n", 1)

// Integrity M6 (open question 3): development opens Pull Request #2 and
// ends without an outcome, so the Work Item has no association, and its
// on_handoff comment on the Change Proposal is queued for #2, the adoptable
// one. Its first try fails; it is tried again while the Work Item's own
// Change Proposal record is still empty, and comments on #2, where it was
// queued, never on the Issue.
func TestARetriedChangeProposalActionActsWhereItWasQueued(t *testing.T) {
	t.Parallel()
	const comment = "A human needs to take over."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v10HandoffOnProposal)
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/2/comments", Body: comment, Status: http.StatusBadGateway, Times: 1,
		})
		handOffDevelopment(t, run, maintainer, issue, read)
		if tried, posted := hits(), developerCommentsOn(t, run, pullRequest, comment); tried != 1 || len(posted) != 0 {
			t.Fatalf("after the Human Handoff the comment was tried %d times and posted %q, want its one failed try", tried, posted)
		}
		settle(run)

		item := mustRead(t, read)
		if pull, found := association(t, item); found {
			t.Fatalf("Change Proposal association = %+v, want none: the retry must act without one", pull)
		}
		if posted := developerCommentsOn(t, run, pullRequest, comment); len(posted) != 1 {
			t.Errorf("comments on #2 = %q, want the retried one", posted)
		}
		if posted := developerComments(t, run, comment); len(posted) != 0 {
			t.Errorf("comments on the Issue = %q, want none: the action acts on the Change Proposal it was queued for", posted)
		}
		_, queued := effectOf(t, item, "github_comment", comment)
		wantOnPullRequest(t, "the on_handoff comment", queued)
		if queued.State != repository.EffectDone || queued.Tries != 2 {
			t.Errorf("effect %+v, want DONE after its two tries", queued)
		}
	})
}

// Integrity nit of round 2 (open question 3): a retry acts on the Change
// Proposal its action was queued for even when the Work Item has since
// been associated with another one. The on_handoff comment is queued for
// the adoptable Pull Request #2, and its first try fails. Before it is
// tried again, a maintainer closes #2, the Developer App opens #3 from the
// Work Item's branch with its marker, and omnigrex:run resumes the Work
// Item, whose new Attempt adopts #3 as its association. The retry still
// comments on #2, and #3 receives no comment of it.
func TestARetriedChangeProposalActionIgnoresALaterAssociation(t *testing.T) {
	t.Parallel()
	const comment = "A human needs to take over."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v10HandoffOnProposal)
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/2/comments", Body: comment, Status: http.StatusBadGateway, Times: 1,
		})
		handOffDevelopment(t, run, maintainer, issue, read)
		if tried := hits(); tried != 1 {
			t.Fatalf("after the Human Handoff the comment was tried %d times, want its one failed try", tried)
		}

		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		client, token := appToken(t, run, scenario.DeveloperApp)
		opened, err := client.OpenPullRequest(t.Context(), token, scenario.Owner, scenario.Repository, githubapi.OpenPullRequestRequest{
			Title: "Add a greeting again", Body: "Adds the greeting again.", Head: changeProposalBranch, Base: "main",
			IssueNumber: workItem, Marker: workItemMarker(t, mustRead(t, read).ID),
		})
		if err != nil {
			t.Fatal(err)
		}
		if opened.Number != v10Reopened {
			t.Fatalf("the Developer App opened #%d, want #%d", opened.Number, v10Reopened)
		}
		run.Step()
		scriptPublication(run, "Published the greeting on #3.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		if pull, found := association(t, mustRead(t, read)); !found || pull.Number != v10Reopened {
			t.Fatalf("Change Proposal association = (%+v, %t), want #%d adopted by the resume before the retry", pull, found, v10Reopened)
		}
		if tried, posted := hits(), developerCommentsOn(t, run, pullRequest, comment); tried != 1 || len(posted) != 0 {
			t.Fatalf("before the retry the comment was tried %d times and posted %q on #2, want only its failed try", tried, posted)
		}
		settle(run)

		if posted := developerCommentsOn(t, run, pullRequest, comment); len(posted) != 1 {
			t.Errorf("comments on #2 = %q, want the retried one", posted)
		}
		if posted := developerCommentsOn(t, run, v10Reopened, comment); len(posted) != 0 {
			t.Errorf("comments on #%d = %q, want none of the action queued for #2", v10Reopened, posted)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want the resumed Attempt COMPLETED on #%d", described(item.Attempts), v10Reopened)
		}
		_, queued := effectOf(t, item, "github_comment", comment)
		wantOnPullRequest(t, "the on_handoff comment", queued)
	})
}
