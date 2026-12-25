package configurabletarget_test

// Phase-two slice V10, read parity (V10 brief, read parity and safety
// invariants; orchestrator clarification of 2026-12-12): a Definition that
// acts only on the Issue costs exactly today's reads, also with Pull
// Request events around it; a Pull Request occurrence that matches no
// trigger costs no read, or, where the Work Item's Definition must be
// loaded to tell, the reads of the same occurrence on the Issue and no
// more; and a Change Proposal trigger, action, or resume costs exactly the
// reads pinned below.

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// v10IssueOnly is the V10 chain on the Issue only: development labels and
// comments on the Issue when it publishes, and issue_fix runs on the label
// work:fix on the Issue.
var v10IssueOnly = strings.Replace(v9Chain(v10Stage("issue_fix", "[work_item]", "      - github_label: work:fix\n")),
	"          - omnigrex_event: proposal.published\n",
	"          - omnigrex_event: proposal.published\n          - github_label_add: work:published\n          - github_comment: The work is published.\n", 1)

// v10IssueOnlyReads are the GET requests of v10IssueOnly when work:fix is
// added to the Issue while development runs, measured at a18ff2c7, the
// base of V10, on the memory target with this test's harness, without the
// reads of the Issue and its comments that the prompts of its three Turns
// cost until M8 slice S2 stored the conversation, and with the one read of
// the comments that starts it at the binding (UI-Q8, Q16), and without the
// three reads of the reviews that the review evidence cost until M8 slice S5
// recorded them (UI-Q25), and with the list of the installed repositories,
// which Omnigrex reads once when it starts (M9 slice U5, UI-Q4).
var v10IssueOnlyReads = map[string]int{
	"/installation/repositories":                               1,
	"/repos/acme/widgets":                                      4,
	"/repos/acme/widgets/branches/omnigrex/w-1":                1,
	"/repos/acme/widgets/collaborators/alice/permission":       2,
	"/repos/acme/widgets/commits/main":                         4,
	"/repos/acme/widgets/contents/.omnigrex":                   5,
	"/repos/acme/widgets/contents/.omnigrex/team":              7,
	"/repos/acme/widgets/contents/.omnigrex/team/developer.md": 7,
	"/repos/acme/widgets/contents/.omnigrex/team/reviewer.md":  7,
	"/repos/acme/widgets/contents/.omnigrex/workflows":         1,
	"/repos/acme/widgets/contents/.omnigrex/workflows/x.yaml":  1,
	"/repos/acme/widgets/issues/1":                             1,
	"/repos/acme/widgets/issues/1/comments":                    2,
	"/repos/acme/widgets/issues/1/labels":                      7,
	"/repos/acme/widgets/pulls":                                1,
	"/repos/acme/widgets/pulls/2":                              12,
	"/repos/acme/widgets/pulls/2/files":                        1,
}

// A Definition that acts only on the Issue costs today's reads, also when
// Users label, unlabel, and comment on the Change Proposal while it runs,
// with commands among the comments: no trigger of its matches them.
func TestIssueOnlyDefinitionsCostTodaysReads(t *testing.T) {
	t.Parallel()
	for name, noise := range map[string]bool{"alone": false, "with Pull Request events": true} {
		t.Run(name, func(t *testing.T) {
			run, maintainer, issue := v2Run(t, targets["memory"], workflowFile(v10IssueOnly))
			scriptProposal(run, meanwhile(run, func() {
				run.AddLabel(maintainer, issue, cpFixLabel)
				if noise {
					run.AddLabel(maintainer, pullRequest, "bug")
					run.AddLabel(maintainer, pullRequest, cpFixLabel)
					run.Comment(maintainer, pullRequest, "Looks good.")
					run.Comment(maintainer, pullRequest, "/omnigrex fix")
					run.Comment(maintainer, pullRequest, "/omnigrex answer R1\n1. Yes.")
					run.RemoveLabel(maintainer, pullRequest, "bug")
				}
			}))
			scriptPublication(run, "Fixed.")
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "issue_fix", "review"}) {
				t.Fatalf("admitted Stages = %q, want development, issue_fix, and review", stages)
			}
			if got := getReads(run); !maps.Equal(got, v10IssueOnlyReads) {
				t.Errorf("reads = %v, want today's %v (delta %v)", got, v10IssueOnlyReads, readsDelta(got, v10IssueOnlyReads))
			}
		})
	}
}

// A Pull Request occurrence that matches no trigger costs no read while an
// Attempt is ACTIVE, whose snapshot tells, under a Definition with Change
// Proposal triggers; and neither does a Pull Request event that is no
// trigger kind, nor one on a Pull Request without the Work Item's marker,
// whatever the Work Item's state. A label or command on the current Change
// Proposal of an idle Work Item, which matches on the default branch's
// Definition (V5, V11), costs the reads of a label on the Issue that
// matches nothing: the Definition's, never the actor's permission or the
// Pull Request.
func TestPullRequestOccurrencesMatchingNoTriggerCostNoRead(t *testing.T) {
	t.Parallel()
	t.Run("ACTIVE", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(v10Triggers))
			costs := map[string]map[string]int{}
			measure := func(what string, act func()) {
				costs[what] = phaseReads(run, func() {
					act()
					if err := run.StepOthers(t.Context()); err != nil {
						t.Error(err)
					}
				})
			}
			var unmarked int
			scriptProposal(run, meanwhile(run, func() {
				measure("a label of no trigger", func() { run.AddLabel(maintainer, pullRequest, "bug") })
				measure("a removed label", func() { run.RemoveLabel(maintainer, pullRequest, "bug") })
				measure("a plain comment", func() { run.Comment(maintainer, pullRequest, "Looks good.") })
				measure("a command of no trigger", func() { run.Comment(maintainer, pullRequest, "/omnigrex polish") })
				measure("an answer", func() { run.Comment(maintainer, pullRequest, "/omnigrex answer R1\n1. Yes.") })
				run.PushBranch(maintainer, humanBranch, map[string]string{"human.txt": "Hello from a human.\n"})
				number, err := run.GitHub().OpenPullRequest(maintainer, humanBranch, "main", "Another greeting", "A human's Pull Request.")
				if err != nil {
					t.Fatal(err)
				}
				unmarked = number
				measure("a trigger label on an unmarked Pull Request", func() { run.AddLabel(maintainer, unmarked, cpFixLabel) })
				measure("a trigger command on an unmarked Pull Request", func() { run.Comment(maintainer, unmarked, "/omnigrex notes") })
			}))
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Fatalf("admitted Stages = %q, want development and review only", stages)
			}
			for what, reads := range costs {
				if len(reads) != 0 {
					t.Errorf("%s on a Pull Request of an ACTIVE Attempt read %v, want nothing", what, reads)
				}
			}
			if len(costs) != 7 {
				t.Errorf("measured %d occurrences, want 7", len(costs))
			}
		})
	})
	t.Run("COMPLETED", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := v5Run(t, target, v10Triggers)
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			measure := func(act func()) map[string]int {
				return phaseReads(run, func() {
					act()
					run.Step()
					settle(run)
				})
			}
			onIssue := measure(func() { run.AddLabel(maintainer, issue, "bug") })
			if len(onIssue) == 0 || onIssue["/repos/acme/widgets/contents/.omnigrex/workflows/x.yaml"] == 0 {
				t.Fatalf("reads of a label on the Issue that matches nothing = %v, want the default branch's Definition", onIssue)
			}
			for what, act := range map[string]func(){
				"a label of no trigger":   func() { run.AddLabel(maintainer, pullRequest, "bug") },
				"a command of no trigger": func() { run.Comment(maintainer, pullRequest, "/omnigrex polish") },
			} {
				if got := measure(act); !maps.Equal(got, onIssue) {
					t.Errorf("%s on the Change Proposal read %v, want the reads %v of a label on the Issue that matches nothing (delta %v)", what, got, onIssue, readsDelta(got, onIssue))
				}
			}
			for what, act := range map[string]func(){
				"a removed label": func() { run.RemoveLabel(maintainer, pullRequest, "bug") },
				"a plain comment": func() { run.Comment(maintainer, pullRequest, "Looks good.") },
				"an answer":       func() { run.Comment(maintainer, pullRequest, "/omnigrex answer R1\n1. Yes.") },
			} {
				if got := measure(act); len(got) != 0 {
					t.Errorf("%s on the Change Proposal read %v, want nothing", what, got)
				}
			}
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Errorf("admitted Stages = %q, want nothing after the COMPLETED Attempt", stages)
			}
		})
	})
}

// v10Fix is the V10 chain whose fix Stage reactivates on the label work:fix
// and the command fix, on the Issue or, with on, on the Change Proposal.
func v10Fix(on string) string {
	return v9Chain(v10Stage("fix", "[work_item]", "      - github_label: work:fix\n"+on+"        reactivates: true\n      - omnigrex_action: fix\n        description: Runs fix.\n        reactivates: true\n"))
}

const onChangeProposal = "        on: change_proposal\n"

// reactivationReads completes Attempt 1 of definition and returns the
// reads of the reactivation that act causes, which must start Attempt 2 at
// fix.
func reactivationReads(t *testing.T, target readableTarget, definition string, act func(run *scenario.Run, maintainer fakegithub.User)) map[string]int {
	t.Helper()
	run, maintainer, issue, read := v5Run(t, target, definition)
	scriptProposal(run)
	scriptApproval(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantBound(t, run)
	settle(run)
	scriptPublication(run, "Fixed.")
	scriptApproval(run)
	reads := phaseReads(run, func() {
		act(run, maintainer)
		run.Step()
		settle(run)
	})
	if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "fix" {
		t.Fatalf("Attempts = %s, want Attempt 2 at fix", described(item.Attempts))
	}
	return reads
}

// A label trigger on the Change Proposal costs exactly the reads of the
// same trigger on the Issue: the current Change Proposal is the
// association, which costs no read, and the actor's permission is read once
// as on the Issue. A command trigger on the Change Proposal costs exactly
// the label's: unlike a command on the Issue, whose collaboration intake
// loads the Definition once more to tell whether it subscribes the command
// (V5 r1 D11), it is answered by nothing, so nothing asks.
func TestChangeProposalTriggersCostTheIssuesReads(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		issueLabel := reactivationReads(t, target, v10Fix(""), func(run *scenario.Run, maintainer fakegithub.User) {
			run.AddLabel(maintainer, workItem, cpFixLabel)
		})
		pullLabel := reactivationReads(t, target, v10Fix(onChangeProposal), func(run *scenario.Run, maintainer fakegithub.User) {
			run.AddLabel(maintainer, pullRequest, cpFixLabel)
		})
		pullCommand := reactivationReads(t, target, v10Fix(onChangeProposal), func(run *scenario.Run, maintainer fakegithub.User) {
			run.Comment(maintainer, pullRequest, "/omnigrex fix")
		})
		// A label trigger's consumption reads the labels of its own
		// subject, the Pull Request instead of the Issue, and a command
		// consumes nothing.
		if delta, want := readsDelta(pullLabel, issueLabel), map[string]int{
			"/repos/acme/widgets/issues/1/labels": -1, "/repos/acme/widgets/issues/2/labels": 1,
		}; !maps.Equal(delta, want) {
			t.Errorf("a label trigger on the Change Proposal read %v more than on the Issue, want %v", delta, want)
		}
		if delta, want := readsDelta(pullCommand, pullLabel), map[string]int{"/repos/acme/widgets/issues/2/labels": -1}; !maps.Equal(delta, want) {
			t.Errorf("a command trigger on the Change Proposal read %v more than its label trigger, want %v", delta, want)
		}
	})
}

// actionReads plays the walking skeleton whose published outcome takes
// actions and returns its reads.
func actionReads(t *testing.T, target newTarget, actions string) map[string]int {
	t.Helper()
	run, maintainer, issue := v2Run(t, target, workflowFile(walkingSkeleton+"        actions:\n"+actions))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantBound(t, run)
	settle(run)
	if labels := issueLabelsOf(run); !slices.Contains(labels, completedLabel) {
		t.Fatalf("Issue labels = %q, want the Attempt completed", labels)
	}
	return getReads(run)
}

// A label or comment action on the Change Proposal costs the read of the
// Issue's action, of the Pull Request instead (its labels, or its comments
// for the marker), and no more: the Change Proposal it acts on is the
// association, recorded when it was queued.
func TestChangeProposalActionsCostTheirTargetsReads(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		for name, tc := range map[string]struct {
			action string
			want   map[string]int
		}{
			"github_label_add": {"          - github_label_add: work:ready\n", map[string]int{
				"/repos/acme/widgets/issues/2/labels": 1, "/repos/acme/widgets/issues/1/labels": -1,
			}},
			"github_comment": {"          - github_comment: The Change Proposal is ready.\n", map[string]int{
				"/repos/acme/widgets/issues/2/comments": 1, "/repos/acme/widgets/issues/1/comments": -1,
			}},
		} {
			onIssue := actionReads(t, target, tc.action)
			onPull := actionReads(t, target, tc.action+"            on: change_proposal\n")
			if delta := readsDelta(onPull, onIssue); !maps.Equal(delta, tc.want) {
				t.Errorf("%s on the Change Proposal read %v more than on the Issue, want %v", name, delta, tc.want)
			}
		}
	})
}

// A resume from the current Change Proposal costs the reads of the resume
// from the Issue: none more when the Change Proposal is associated, and at
// most the one read of the branch's Pull Requests that tells the
// adoptable one current, as for reviews and pushes, when it is not.
func TestAResumeFromTheChangeProposalCostsTheIssuesReads(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		associatedIssue, _, _ := resumeFrom(t, target, v10Resumable, handOffPolish, workItem)
		associatedPull, _, _ := resumeFrom(t, target, v10Resumable, handOffPolish, pullRequest)
		if delta := readsDelta(associatedPull.reads, associatedIssue.reads); len(delta) != 0 {
			t.Errorf("the resume from the associated Change Proposal read %v more than from the Issue, want nothing more", delta)
		}
		adoptableIssue, _, _ := resumeFrom(t, target, v5ResumeWorkflow, handOffDevelopment, workItem)
		adoptablePull, _, _ := resumeFrom(t, target, v5ResumeWorkflow, handOffDevelopment, pullRequest)
		delta := readsDelta(adoptablePull.reads, adoptableIssue.reads)
		if len(delta) > 1 || len(delta) == 1 && delta["/repos/acme/widgets/pulls"] != 1 {
			t.Errorf("the resume from the adoptable Change Proposal read %v more than from the Issue, want at most one read of the branch's Pull Requests", delta)
		}
	})
}

// A skipped action costs at most the one read of the branch's Pull
// Requests that tells the Work Item has no Change Proposal, and never a
// read of labels or comments.
func TestASkippedChangeProposalActionCostsAtMostTheBranchRead(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		reads := func(definition string) map[string]int {
			run, maintainer, issue := v2Run(t, target, workflowFile(definition))
			run.Script(baseline.Developer, scriptedagent.Finish("nothing_to_change", "The greeting already exists."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)
			return getReads(run)
		}
		without := strings.Replace(v10Skipped, "          - github_label_add: work:ready\n            on: change_proposal\n            ignore_failure: false\n", "", 1)
		delta := readsDelta(reads(v10Skipped), reads(without))
		if len(delta) > 1 || len(delta) == 1 && delta["/repos/acme/widgets/pulls"] != 1 {
			t.Errorf("the skipped action read %v, want at most one read of the branch's Pull Requests", delta)
		}
	})
}
