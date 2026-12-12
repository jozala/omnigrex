package configurabletarget_test

// Phase-two slice V4, review fix round 2: the tests written before the
// fixes of decision D2 and the round-2 nits, and the pins of the integrity
// gaps G4, G5, and G6, through the scenario driver on every target whose
// Work Item the test reads.
//
//   - D2: the Change Proposal association records the head ref, the base
//     ref, and the base repository of the Pull Request at its publication
//     (open_pr, Q20 "as today"). Every read of the checks verifies the
//     observed Pull Request against those durable values, never against
//     what an activation's first read found, so a retarget between
//     publication and ci's first read, or during ci_fix, hands the next
//     read off with cause CHANGE_PROPOSAL_CHANGED. VerifyCITarget receives
//     the association's refs.
//   - A deadline reached while a read kept failing names the unavailable
//     read in the timeout detail (legacy unavailable evidence), distinct
//     from checks still pending.
//   - Failing checks are counted per check, not per result: one check that
//     failed on the head and on the test merge counts once toward the bound
//     and the omitted count.
//   - G4: the exact sentence that counts the omitted failing checks.
//   - G5: required checks freeze only from a fully available read.
//   - G6: a frozen required check keeps the App that must produce it.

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

// repositoryID is the GitHub ID of the scenario repository acme/widgets.
const repositoryID = 9123

// handoffChecksUnreadable is the Human Handoff cause of a read of the
// checks that can never succeed (N3).
const handoffChecksUnreadable = repository.HandoffCause("CHECKS_UNREADABLE")

// The integration-tier guard of sharedTargets: the targets whose
// repositories a test reaches are every target of the tier, so the
// PostgreSQL target cannot silently drop out of the integration build's
// shared tests.
func TestEveryTierHasSharedTargets(t *testing.T) {
	t.Parallel()
	var names, shared []string
	for name := range targets {
		names = append(names, name)
	}
	for name := range sharedTargets {
		shared = append(shared, name)
	}
	slices.Sort(names)
	slices.Sort(shared)
	if !slices.Equal(shared, names) {
		t.Fatalf("shared targets = %q, want every target %q (integration tier: %t)", shared, names, integrationBuild)
	}
}

// associationRefs decodes the head ref, base ref, and base repository ID
// that the Change Proposal association raw records (the encoding of
// repositorytest's changeProposalWithRefs).
func associationRefs(t *testing.T, raw json.RawMessage) (headRef, baseRef string, baseRepository int64) {
	t.Helper()
	var association struct {
		HeadRef          string `json:"head_ref"`
		BaseRef          string `json:"base_ref"`
		BaseRepositoryID int64  `json:"base_repository_id"`
	}
	if err := json.Unmarshal(raw, &association); err != nil {
		t.Fatalf("the Change Proposal association %s is not JSON: %v", raw, err)
	}
	return association.HeadRef, association.BaseRef, association.BaseRepositoryID
}

// D2: the Change Proposal association that publication records holds the
// Pull Request's head ref, base ref, and base repository ID, beside its ID
// and number, on every target.
func TestTheAssociationRecordsTheChangeProposalRefs(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		association := mustRead(t, read).ChangeProposal
		if headRef, baseRef, baseRepository := associationRefs(t, association); headRef != branch || baseRef != "main" || baseRepository != repositoryID {
			t.Errorf("the Change Proposal association %s records %q, %q, %d: want the head ref %s, the base ref main, and the base repository %d",
				association, headRef, baseRef, baseRepository, branch, repositoryID)
		}
	})
}

// retarget pushes the branch release and retargets the Change Proposal onto
// it as maintainer, from inside a scripted Turn.
func retarget(run *scenario.Run, maintainer fakegithub.User) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		if _, err := run.GitHub().PushBranch(maintainer, "release", map[string]string{"RELEASE.md": "1.0\n"}); err != nil {
			return err
		}
		return run.GitHub().RetargetPullRequest(maintainer, pullRequest, "release")
	})
}

// D2: a Change Proposal retargeted after its publication and before ci's
// first read is no longer the one the association recorded: that first
// read hands ci off with cause CHANGE_PROPOSAL_CHANGED instead of taking
// the new base as the evaluation's.
func TestARetargetBeforeTheFirstReadHandsTheGateOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run, retarget(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		// The check stays pending, so no outcome decides ci before the
		// Change Proposal's verification does.
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()

		wantChangeProposalChanged(t, run, read)
	})
}

// D2: a Change Proposal retargeted while ci_fix repairs it hands the next
// ci activation off at its first read: the refs are the association's, so
// a new activation never adopts the new base.
func TestARetargetDuringCIFixHandsTheNextGateOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.Script(baseline.Developer, retarget(run, maintainer),
			scriptedagent.PublishChanges("Fixed the failing check."), scriptedagent.Finish(baseline.OutcomePublished, "Fixed the failing check."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		reportCheck(t, run, baseline.CheckName, "completed", "failure")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Fatalf("admitted Stages = %q, want ci_fix after the failure", stages)
		}
		reportCheck(t, run, baseline.CheckName, "in_progress", "")

		item := mustRead(t, read)
		attempt := wantHandoff(t, item, handoffChangeProposalChanged)
		ci := activationsOf(attempt, "ci")
		if len(ci) != 2 || ci[0].Outcome != "failed" || ci[1].Outcome != "" || attempt.Handoff.Activation != ci[1].ID {
			t.Errorf("Handoff %+v, ci activations %+v: want the second ci activation handed off without an outcome", attempt.Handoff, ci)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Errorf("admitted Stages = %q, want no review of the retargeted Change Proposal", stages)
		}
	})
}

// D2: ci's reads take the refs and the base repository from the Change
// Proposal association, the one source of truth. VerifyCITarget receives
// the association's refs, and a read of the Pull Request whose head ref,
// base ref, or base repository is not the association's hands ci off with
// CHANGE_PROPOSAL_CHANGED, without verifying any test merge. A drain's
// GitHub changes the Pull Request it reads, while the association, which
// never changes once recorded, stays as published.
func TestTheChecksReadVerifiesTheAssociationRefs(t *testing.T) {
	t.Parallel()
	t.Run("as published", func(t *testing.T) {
		onSharedTargets(t, func(t *testing.T, target sharedTarget) {
			run, maintainer, issue, repositories, read, now := sharedRun(t, target, v3Files(v4Workflow))
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
			drain, github := newDrain(t, run, repositories, now().Add(baseline.CIPollInterval))
			if _, err := drain.ProcessEffects(t.Context()); err != nil {
				t.Fatal(err)
			}

			association := mustRead(t, read).ChangeProposal
			headRef, baseRef, _ := associationRefs(t, association)
			if headRef == "" || baseRef == "" {
				t.Fatalf("the Change Proposal association %s records no refs for VerifyCITarget to receive", association)
			}
			if want := [2]string{headRef, baseRef}; !slices.Equal(github.reads(), [][2]string{want}) {
				t.Errorf("VerifyCITarget() refs = %q, want the association's head and base refs %q once", github.reads(), want)
			}
			if ci := activeChecks(t, mustRead(t, read)); ci.State != repository.ActivationActive {
				t.Errorf("ci activation = %+v, want it still evaluating the Change Proposal as published", ci)
			}
		})
	})
	for name, change := range map[string]func(*githubapi.PullRequest){
		"with another head ref": func(pull *githubapi.PullRequest) { pull.Head.Ref = "renamed/issue-1" },
		"with another base ref": func(pull *githubapi.PullRequest) { pull.Base.Ref = "release" },
		"with another base repository": func(pull *githubapi.PullRequest) {
			if pull.Base.Repository != nil {
				repository := *pull.Base.Repository
				repository.ID = repositoryID + 1
				pull.Base.Repository = &repository
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			onSharedTargets(t, func(t *testing.T, target sharedTarget) {
				run, maintainer, issue, repositories, read, now := sharedRun(t, target, v3Files(v4Workflow))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
				drain, github := newDrain(t, run, repositories, now().Add(baseline.CIPollInterval))
				github.pullRequest = change
				if _, err := drain.ProcessEffects(t.Context()); err != nil {
					t.Fatal(err)
				}

				wantHandoff(t, mustRead(t, read), handoffChangeProposalChanged)
				if reads := github.reads(); len(reads) != 0 {
					t.Errorf("VerifyCITarget() refs = %q, want no test merge verified for a changed Change Proposal", reads)
				}
			})
		})
	}
}

// Round-2 nit: a deadline reached while a read kept failing names the read
// that was unavailable in the timeout, as the legacy unavailable evidence
// named its operation, distinct from the timeout of checks still pending:
// in the handoff detail without a timed_out outcome, and in the outcome's
// summary with one.
func TestATimeoutOfAFailingReadNamesTheUnavailableRead(t *testing.T) {
	t.Parallel()
	const pending = "The selected checks did not finish within 1h0m0s."
	withTimedOut := v4Replace(t, v4Workflow,
		"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n",
		"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n      timed_out:\n        actions:\n          - github_comment: CI did not finish in time.\n")
	for name, tc := range map[string]struct {
		fault  func(run *scenario.Run, head string) fakegithub.Fault
		naming string
	}{
		"the Pull Request read": {func(*scenario.Run, string) fakegithub.Fault {
			return fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: -1}
		}, "Pull Request #2"},
		"the check runs read": {func(_ *scenario.Run, head string) fakegithub.Fault {
			return fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/commits/" + head + "/check-runs", Status: http.StatusBadGateway, Times: -1}
		}, "the check runs of HEAD"}, // Round-3 integrity nit 3: the read is named with its commit.
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				head := proposalHead(t, run)
				naming := strings.ReplaceAll(tc.naming, "HEAD", head)
				hits := run.GitHub().InjectFault(tc.fault(run, head))
				run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
				run.Step()
				if hits() == 0 {
					t.Fatalf("no read of %s failed", name)
				}

				detail := wantHandoff(t, mustRead(t, read), repository.HandoffChecksTimedOut).Handoff.Detail
				if detail == pending || !strings.Contains(detail, naming) {
					t.Errorf("the timeout detail = %q, want it to name %s (%q), unlike pending checks' %q", detail, name, naming, pending)
				}
			})
		})
		t.Run(name+" with a timed_out outcome", func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, v3Files(withTimedOut))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				head := proposalHead(t, run)
				naming := strings.ReplaceAll(tc.naming, "HEAD", head)
				run.GitHub().InjectFault(tc.fault(run, head))
				run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
				run.Step()

				ci := activationsOf(mustRead(t, read).Attempts[0], "ci")
				pendingSummary := "The selected checks did not finish within 1h0m0s on " + head + "."
				if len(ci) != 1 || ci[0].Outcome != "timed_out" || ci[0].OutcomeSummary == pendingSummary || !strings.Contains(ci[0].OutcomeSummary, naming) {
					t.Errorf("ci activations = %+v, want timed_out with a summary naming %s (%q), unlike pending checks' %q", ci, name, naming, pendingSummary)
				}
			})
		})
	}
}

// selectChecks makes ci of v4Workflow select the checks names.
func selectChecks(names []string) string {
	var selection strings.Builder
	selection.WriteString("    checks:\n")
	for _, name := range names {
		selection.WriteString("      - name: " + name + "\n")
	}
	return strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", selection.String(), 1)
}

// checkNames returns count check names check-01, check-02, and so on.
func checkNames(count int) []string {
	names := make([]string, count)
	for index := range names {
		names[index] = fmt.Sprintf("check-%02d", index+1)
	}
	return names
}

// failedSummary fails every check of names on the Change Proposal head, and
// on its test merge too when onTestMerge, and returns the summary of the
// failed outcome of ci.
func failedSummary(t *testing.T, target readableTarget, names []string, onTestMerge bool) string {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, v3Files(selectChecks(names)))
	scriptProposal(run)
	scriptFixes(run, 1)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	head, merge := proposalHead(t, run), run.TestMergeSHA(pullRequest)
	for _, name := range names {
		run.SetCheckRun(head, name, "completed", "failure")
		if onTestMerge {
			run.SetCheckRun(merge, name, "completed", "failure")
		}
	}
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()
	ci := activationsOf(mustRead(t, read).Attempts[0], "ci")
	if len(ci) == 0 || ci[0].Outcome != "failed" {
		t.Fatalf("ci activations = %+v, want the first failed", ci)
	}
	return ci[0].OutcomeSummary
}

// G4: the summary of a failure beyond the bound of eight failing checks
// lists eight and says exactly how many more it omitted.
func TestTheOmittedSentenceCountsTheOmittedChecks(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		names := checkNames(16)
		summary := failedSummary(t, target, names, false)
		const sentence = " 8 more failing selected checks omitted; read them with the CI tools."
		if !strings.HasSuffix(summary, sentence) || strings.Count(summary, "omitted") != 1 {
			t.Errorf("the summary of 16 failing checks = %q, want it to end with %q", summary, sentence)
		}
		listed := 0
		for _, name := range names {
			if strings.Contains(summary, " Selected "+name+" ") {
				listed++
			}
		}
		if listed != 8 {
			t.Errorf("the summary lists %d failing checks, want 8:\n%s", listed, summary)
		}
	})
}

// Round-2 nit: failing checks are counted per check: nine checks that each
// failed on the head and on the test merge are nine failing checks, eight
// listed and one omitted, not eighteen results.
func TestAFailingCheckCountsOncePerCheck(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		names := checkNames(9)
		summary := failedSummary(t, target, names, true)
		const sentence = " 1 more failing selected checks omitted; read them with the CI tools."
		if !strings.HasSuffix(summary, sentence) {
			t.Errorf("the summary of 9 checks failing on the head and the test merge = %q, want it to end with %q", summary, sentence)
		}
		listed := 0
		for _, name := range names {
			if strings.Contains(summary, " Selected "+name+" ") {
				listed++
			}
		}
		if listed != 8 {
			t.Errorf("the summary lists %d failing checks, want 8:\n%s", listed, summary)
		}
	})
}

// requiredWorkflow is v4Workflow with ci selecting the required checks of
// the base branch.
var requiredWorkflow = strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", requiredChecks, 1)

// pollFor lets ci poll every poll interval for d.
func pollFor(run *scenario.Run, d time.Duration) {
	for elapsed := time.Duration(0); elapsed < d; elapsed += baseline.CIPollInterval {
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
	}
}

// G5: required checks freeze only from a fully available read of the base
// branch's rules, so the gate fails closed: a read that failed, or that
// found a rule it cannot resolve, freezes nothing, and ci never passes
// without the check the base branch requires.
func TestRequiredChecksFreezeOnlyFromAFullRead(t *testing.T) {
	t.Parallel()
	t.Run("after a failed read of the protection", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, v3Files(requiredWorkflow))
			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
			hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main/protection", Status: http.StatusBadGateway, Times: 1})
			scriptProposal(run)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			if hits() != 1 {
				t.Fatalf("the protection read failed %d times, want once", hits())
			}
			run.SetCheckRun(proposalHead(t, run), "lint", "completed", "success")
			pollFor(run, 2*time.Minute)

			if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
				t.Fatalf("admitted Stages = %q, want none while the required ci is missing", stages)
			}
			ci := activeChecks(t, mustRead(t, read))
			if ci.State != repository.ActivationActive || ci.Checks == nil || !checksState(t, ci).RequiredFrozen ||
				!slices.Equal(checksState(t, ci).Required, []githubprovider.RequiredCheck{{Context: baseline.CheckName, Source: "classic"}}) {
				t.Fatalf("ci activation = %+v, want ci active with the required ci frozen from the read that succeeded", ci)
			}
			reportCheck(t, run, baseline.CheckName, "completed", "success")
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Fatalf("admitted Stages = %q, want review once the required ci passed", stages)
			}
		})
	})
	t.Run("while a rule is unresolved", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, v3Files(requiredWorkflow))
			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
			if err := run.GitHub().SetBranchRules("main", fakegithub.RulesetRule{Type: "workflows", RulesetID: 42}); err != nil {
				t.Fatal(err)
			}
			scriptProposal(run)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
			pollFor(run, 2*time.Minute)

			if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
				t.Fatalf("admitted Stages = %q, want none while a rule of the base branch is unresolved", stages)
			}
			if ci := activeChecks(t, mustRead(t, read)); ci.Checks == nil || checksState(t, ci).RequiredFrozen || len(checksState(t, ci).Required) != 0 {
				t.Fatalf("ci activation = %+v, want nothing frozen while a rule is unresolved", ci)
			}
			if err := run.GitHub().SetBranchRules("main"); err != nil {
				t.Fatal(err)
			}
			pollFor(run, baseline.CIPollInterval)
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Fatalf("admitted Stages = %q, want review once every rule resolved and the required ci passed", stages)
			}
		})
	})
}

// G6: a required check frozen with the App that must produce it keeps that
// App: after the base branch's protection dropped the App, a same-named
// check run of another App does not pass ci, which the App's own check run
// then does, and a commit status of that name, whose producer is never
// proven, does not pass it either. The frozen check reads back with its App
// and source from every target's store.
func TestAFrozenRequiredCheckKeepsItsApp(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		report func(run *scenario.Run, head string)
		passes bool
	}{
		"a check run of another App": {func(run *scenario.Run, head string) {
			run.SetCheckRun(head, baseline.CheckName, "completed", "success")
		}, true},
		"a commit status": {func(run *scenario.Run, head string) {
			run.SetCommitStatus(head, baseline.CheckName, "success", "")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, v3Files(requiredWorkflow))
				run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName, AppID: 7})
				scriptProposal(run)
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				frozen := []githubprovider.RequiredCheck{{Context: baseline.CheckName, Source: "classic", AppID: 7}}
				if ci := activeChecks(t, mustRead(t, read)); ci.Checks == nil || !checksState(t, ci).RequiredFrozen || !slices.Equal(checksState(t, ci).Required, frozen) {
					t.Fatalf("ci activation = %+v, want the required checks %+v frozen", ci, frozen)
				}

				run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
				head := proposalHead(t, run)
				tc.report(run, head)
				pollFor(run, 2*time.Minute)
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
					t.Fatalf("admitted Stages = %q after %s, want none without the check run of App 7", stages, name)
				}
				if ci := activeChecks(t, mustRead(t, read)); ci.State != repository.ActivationActive || ci.Outcome != "" {
					t.Fatalf("ci activation = %+v, want it still waiting for App 7", ci)
				}
				// F2e-3a: required checks freeze once; the protection's
				// change, read by every poll since, never refreezes them
				// (the rule left the repository conformance suite for the
				// provider).
				if ci := activeChecks(t, mustRead(t, read)); !checksState(t, ci).RequiredFrozen || !slices.Equal(checksState(t, ci).Required, frozen) {
					t.Fatalf("ci activation = %+v, want the required checks %+v still frozen after the protection changed", ci, frozen)
				}
				if !tc.passes {
					return
				}
				if err := run.GitHub().SetAppCheckRun(7, head, baseline.CheckName, "completed", "success"); err != nil {
					t.Fatal(err)
				}
				pollFor(run, baseline.CIPollInterval)
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
					t.Fatalf("admitted Stages = %q, want review once App 7's check run passed", stages)
				}
			})
		})
	}
}

// N3, round-2 pin: a credential the coordinator cannot acquire is a
// transient failure: ci keeps waiting for its next poll, as for a GitHub
// error, instead of handing off as unreadable.
func TestACredentialFailureKeepsPolling(t *testing.T) {
	t.Parallel()
	onSharedTargets(t, func(t *testing.T, target sharedTarget) {
		run, maintainer, issue, repositories, read, now := sharedRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
		due := now().Add(baseline.CIPollInterval)
		drain, github := newDrain(t, run, repositories, due, failingCredential)
		if processed, err := drain.ProcessEffects(t.Context()); err != nil || !processed {
			t.Fatalf("ProcessEffects() = %t, %v, want the poll processed", processed, err)
		}

		if reads := github.reads(); len(reads) != 0 {
			t.Errorf("the drain without a credential verified the test merge %d times", len(reads))
		}
		item := mustRead(t, read)
		ci := activeChecks(t, item)
		if item.Attempts[0].State != repository.AttemptActive || ci.State != repository.ActivationActive || ci.Checks == nil ||
			!ci.Checks.ClaimedUntil.IsZero() || !ci.Checks.NextPoll.After(due) {
			t.Fatalf("Attempt = %+v, ci activation = %+v, want ci waiting for its next poll after %v", item.Attempts[0], ci, due)
		}
	})
}
