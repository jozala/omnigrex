package configurabletarget_test

// Phase-two slice V4, before the merge of V6: the pins of the round-3
// integrity nits and the tests written before the nit N-b.
//
//   - Nit 1: an association that records no refs, or no base repository,
//     can never be verified, so ci hands off with CHECKS_UNREADABLE.
//   - Nit 2: on a repository whose default branch is not main, the
//     association's base ref is the branch whose required checks ci reads
//     and the base of the test merge it verifies.
//   - N-b: a timeout names only the reads of the sources the selection
//     uses: an unavailable commit statuses read does not explain a check
//     run selector that is still pending.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// Nit 1: an association whose refs or base repository are missing hands
// ci off at its next read with exactly CHECKS_UNREADABLE, never as a
// changed Change Proposal.
func TestAnAssociationWithoutRefsIsUnreadable(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(map[string]any){
		"without refs": func(association map[string]any) {
			delete(association, "head_ref")
			delete(association, "base_ref")
			delete(association, "base_repository_id")
		},
		"with a zero base repository": func(association map[string]any) { association["base_repository_id"] = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			onSharedTargets(t, func(t *testing.T, target sharedTarget) {
				run, maintainer, issue, _, read, _ := sharedRun(t, target, v3Files(v4Workflow))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				var association map[string]any
				if err := json.Unmarshal(mustRead(t, read).ChangeProposal, &association); err != nil {
					t.Fatal(err)
				}
				change(association)
				damaged, err := json.Marshal(association)
				if err != nil {
					t.Fatal(err)
				}
				corruptAssociation(t, damaged)
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()

				attempt := wantHandoff(t, mustRead(t, read), handoffChecksUnreadable)
				if ci := activationsOf(attempt, "ci"); len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID {
					t.Errorf("Handoff %+v, want it to name the ci activation", attempt.Handoff)
				}
			})
		})
	}
}

// Nit 2: with the default branch trunk, the association records trunk as
// the base ref, and ci reads trunk's required checks and verifies the test
// merge against it.
func TestTheAssociationBaseRefIsTheBranchCIReads(t *testing.T) {
	t.Parallel()
	onSharedTargets(t, func(t *testing.T, target sharedTarget) {
		run, maintainer, issue, repositories, read, now := sharedRunOn(t, target, v3Files(requiredWorkflow), "trunk")
		run.ProtectBranch("trunk", fakegithub.RequiredCheck{Context: baseline.CheckName})
		// The first read of the protection fails, so the drain reads the
		// required checks itself.
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/trunk/protection", Status: http.StatusBadGateway, Times: 1})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		if _, baseRef, _ := associationRefs(t, mustRead(t, read).ChangeProposal); baseRef != "trunk" {
			t.Fatalf("the association's base ref = %q, want the default branch trunk", baseRef)
		}
		drain, github := newDrain(t, run, repositories, now().Add(baseline.CIPollInterval))
		if _, err := drain.ProcessEffects(t.Context()); err != nil {
			t.Fatal(err)
		}

		if discovered := github.discoveries(); !slices.Equal(discovered, []string{"trunk"}) {
			t.Errorf("DiscoverRequiredCI() branches = %q, want trunk once", discovered)
		}
		if reads := github.reads(); !slices.Equal(reads, [][2]string{{branch, "trunk"}}) {
			t.Errorf("VerifyCITarget() refs = %q, want %q once", reads, [2]string{branch, "trunk"})
		}
		if ci := activeChecks(t, mustRead(t, read)); ci.State != repository.ActivationActive || ci.Checks == nil || !checksState(t, ci).RequiredFrozen {
			t.Errorf("ci activation = %+v, want it waiting with trunk's required checks frozen", ci)
		}
	})
}

// N-b: ci selects the check run build only. Its commit statuses read keeps
// failing while build is still pending at the deadline, so the timeout
// says that the selected checks did not finish and does not blame the
// commit statuses, which the selection never reads.
func TestATimeoutNamesOnlyTheReadsOfTheSelectedSources(t *testing.T) {
	t.Parallel()
	workflow := strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", "    checks:\n      - name: build\n        source: check\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		head := proposalHead(t, run)
		run.SetCheckRun(head, "build", "in_progress", "")
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/commits/" + head + "/statuses", Status: http.StatusBadGateway, Times: -1})
		run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
		run.Step()
		if hits() == 0 {
			t.Fatal("no read of the commit statuses failed")
		}

		detail := wantHandoff(t, mustRead(t, read), repository.HandoffChecksTimedOut).Handoff.Detail
		if want := "The selected checks did not finish within 1h0m0s."; detail != want {
			t.Errorf("the timeout detail = %q, want %q: the selection reads no commit statuses", detail, want)
		}
	})
}
