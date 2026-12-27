package configurabletarget_test

// Phase-two slice V4, review fix round 1: the tests written before the
// fixes of the correctness findings I3, N1, N2, N3, and N4, and the pins of
// the integrity gaps G3 and the review's nits, through the scenario driver
// on every target whose repositories the test reaches.
//
//   - I3 (decision D1): ci verifies the Change Proposal on every read as the
//     legacy VerifyObservedChangeProposal did. One that was closed, merged,
//     retargeted, or whose head branch changed since the evaluation started
//     ends ci in Human Handoff with cause CHANGE_PROPOSAL_CHANGED: no
//     outcome, no Turn, and no misleading timeout.
//   - N1: the required checks of the base branch are frozen per evaluation
//     at its first fully available read (legacy), and the registration
//     grace restarts when the base or the test merge commit moves, as it
//     does on a head move (G3).
//   - N2: the failing checks a failed outcome's summary lists are bounded at
//     entry boundaries, never cutting a link, and the summary says how many
//     were omitted.
//   - N3: a permanent read error hands off at once instead of polling to
//     the deadline; a transient GitHub error keeps polling.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// handoffChangeProposalChanged is the Human Handoff cause of decision D1.
const handoffChangeProposalChanged = repository.HandoffCause("CHANGE_PROPOSAL_CHANGED")

// sharedTarget returns the factory of a target, recording its webhook intake
// in observed, and how the test shares it.
type sharedTarget func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, shared)

// shared is what a test shares of a target: the coordinator repositories it
// runs on once the Run built it, the reader of the Work Item of the Run on
// it, and its clock: the memory target runs on the scenario clock, and the
// PostgreSQL target on the wall clock, moving persisted times back instead.
type shared struct {
	repositories func() repository.Repositories
	read         workItemReader
	now          func(run *scenario.Run) time.Time
	// corrupt damages the stored Change Proposal association of the Run's
	// Work Item to raw outside the repository, which never stores a
	// recorded association changed (decision D2).
	corrupt func(t *testing.T, raw json.RawMessage)
}

// sharedTargets are the targets whose repositories a test reaches; the
// integration tier adds PostgreSQL.
var sharedTargets = map[string]sharedTarget{
	"memory": func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, shared) {
		repositories := repositorymemory.New()
		items := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
		repositories.WorkItems = items
		return configurabletarget.MemoryObserved(repositories, observed), shared{
			repositories: func() repository.Repositories { return repositories }, read: items.read, now: (*scenario.Run).Now,
			corrupt: func(_ *testing.T, raw json.RawMessage) { items.corrupt(raw) },
		}
	},
}

// onSharedTargets runs test on every shared target as a subtest named after
// it.
func onSharedTargets(t *testing.T, test func(t *testing.T, target sharedTarget)) {
	t.Helper()
	names := make([]string, 0, len(sharedTargets))
	for name := range sharedTargets {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) { test(t, sharedTargets[name]) })
	}
}

// sharedRun starts a Run on target with the Agent Profiles and files and an
// Issue, like readableRun, and also returns the target's repositories and
// its current time.
func sharedRun(t *testing.T, target sharedTarget, files map[string]string) (*scenario.Run, fakegithub.User, int, repository.Repositories, workItemReader, func() time.Time) {
	t.Helper()
	return sharedRunOn(t, target, files, "")
}

// sharedRunOn is sharedRun on a repository whose default branch is
// defaultBranch, main when empty.
func sharedRunOn(t *testing.T, target sharedTarget, files map[string]string, defaultBranch string) (*scenario.Run, fakegithub.User, int, repository.Repositories, workItemReader, func() time.Time) {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, sharing := target(t, intake)
	sharings.Store(t, sharing)
	t.Cleanup(func() { sharings.Delete(t) })
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: factory, Files: all, DefaultBranch: defaultBranch})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	now := func() time.Time { return sharing.now(run) }
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors."), sharing.repositories(), sharing.read, now
}

// sharings are the shared targets of the running sharedRun tests.
var sharings sync.Map // *testing.T -> shared

// corruptAssociation damages the stored Change Proposal association of the
// Work Item of t's sharedRun to raw.
func corruptAssociation(t *testing.T, raw json.RawMessage) {
	t.Helper()
	sharing, found := sharings.Load(t)
	if !found {
		t.Fatal("corruptAssociation() without a sharedRun in the same test")
	}
	sharing.(shared).corrupt(t, raw)
}

// activeChecks returns the one ci activation of the Work Item's first
// Attempt.
func activeChecks(t *testing.T, item repository.WorkItem) repository.Activation {
	t.Helper()
	if len(item.Attempts) != 1 {
		t.Fatalf("Attempts = %+v, want one", item.Attempts)
	}
	ci := activationsOf(item.Attempts[0], "ci")
	if len(ci) != 1 {
		t.Fatalf("ci activations = %+v, want one", ci)
	}
	return ci[0]
}

// wantChangeProposalChanged requires that ci ended in Human Handoff with
// cause CHANGE_PROPOSAL_CHANGED, without an outcome or any Turn after the
// development Turn.
func wantChangeProposalChanged(t *testing.T, run *scenario.Run, read workItemReader) {
	t.Helper()
	attempt := wantHandoff(t, mustRead(t, read), handoffChangeProposalChanged)
	ci := activationsOf(attempt, "ci")
	if len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID || ci[0].Outcome != "" {
		t.Errorf("Handoff %+v, ci activations %+v: want the one ci activation handed off without an outcome", attempt.Handoff, ci)
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
		t.Errorf("admitted Stages = %q, want no Turn after development", stages)
	}
}

// I3, decision D1: a Change Proposal that is no longer the open one ci
// started evaluating ends ci in Human Handoff with cause
// CHANGE_PROPOSAL_CHANGED at the next read, even when its checks passed:
// the gate never passes, fails, or times out a Change Proposal that was
// closed, merged, retargeted, or whose head branch changed (legacy
// VerifyObservedChangeProposal).
func TestAChangedChangeProposalHandsTheGateOff(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(run *scenario.Run, maintainer fakegithub.User){
		"closed": func(run *scenario.Run, maintainer fakegithub.User) { run.ClosePullRequest(maintainer, pullRequest) },
		"merged": func(run *scenario.Run, maintainer fakegithub.User) { run.MergePullRequest(maintainer, pullRequest) },
		"retargeted": func(run *scenario.Run, maintainer fakegithub.User) {
			run.PushBranch(maintainer, "release", map[string]string{"RELEASE.md": "1.0\n"})
			run.RetargetPullRequest(maintainer, pullRequest, "release")
		},
		"with its head branch renamed": func(run *scenario.Run, maintainer fakegithub.User) {
			run.RenameBranch(maintainer, branch, "renamed/issue-1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, v3Files(keptOpen(v4Workflow)))
				scriptProposal(run)
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				head := proposalHead(t, run)
				run.SetCheckRun(head, baseline.CheckName, "in_progress", "")
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()

				change(run, maintainer)
				run.SetCheckRun(head, baseline.CheckName, "completed", "success")
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()
				wantChangeProposalChanged(t, run, read)
				// Round-3 integrity nit 7: a merged Pull Request, which GitHub
				// also reports closed, is named merged.
				if detail := mustRead(t, read).Attempts[0].Handoff.Detail; name == "merged" && detail != "Pull Request #2 was merged." {
					t.Errorf("the handoff detail = %q, want %q", detail, "Pull Request #2 was merged.")
				}
				if labels := issueLabelsOf(run); slices.Contains(labels, "omnigrex:pr-ready") {
					t.Errorf("Issue labels = %q, want no COMPLETED projection", labels)
				}
			})
		})
	}
}

// N1: the required checks of the base branch are frozen per evaluation at
// its first fully available read (legacy): a protection that changes while
// ci evaluates a head neither adds a check the evaluation must wait for nor
// drops one it waits for.
func TestTheRequiredChecksAreFrozenPerEvaluation(t *testing.T) {
	t.Parallel()
	required := strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", requiredChecks, 1)
	t.Run("a check required later is not waited for", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, v3Files(required))
			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
			scriptProposal(run)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()

			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}, fakegithub.RequiredCheck{Context: "e2e"})
			reportCheck(t, run, baseline.CheckName, "completed", "success")
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Fatalf("admitted Stages = %q, want review once the check required at the first read passed", stages)
			}
		})
	})
	t.Run("a check no longer required is still waited for", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, v3Files(required))
			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}, fakegithub.RequiredCheck{Context: "e2e"})
			scriptProposal(run)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()

			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
			reportCheck(t, run, baseline.CheckName, "completed", "success")
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
				t.Fatalf("admitted Stages = %q, want none while e2e, required at the first read, is missing", stages)
			}
			reportCheck(t, run, "e2e", "completed", "success")
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Fatalf("admitted Stages = %q, want review once e2e passed", stages)
			}
		})
	})
}

// requiredNoneRun starts the CI gate with checks: required on a base branch
// that requires no check, at T0: ci started evaluating the published head,
// whose one check run ci has already succeeded, so ci passes once the
// registration grace has passed since the evaluation of the current head
// and test merge started.
func requiredNoneRun(t *testing.T, target newTarget) (*scenario.Run, fakegithub.User) {
	t.Helper()
	required := strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", requiredChecks, 1)
	run, maintainer, issue := v2Run(t, target, v3Files(required))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
	run.AdvanceClock(50 * time.Second)
	run.Step()
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
		t.Fatalf("admitted Stages within the registration grace = %q, want only development", stages)
	}
	return run, maintainer
}

// wantGraceRestarted requires that ci, whose evaluated commits moved at
// T0+50s, still waits at T0+65s, past the grace of the first evaluation,
// and passes once the grace has passed since the move was read.
func wantGraceRestarted(t *testing.T, run *scenario.Run, report func()) {
	t.Helper()
	run.AdvanceClock(15 * time.Second)
	run.Step()
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
		t.Fatalf("admitted Stages 15s after the move was read = %q, want none: the registration grace restarted", stages)
	}
	report()
	run.AdvanceClock(time.Minute)
	run.Step()
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
		t.Fatalf("admitted Stages after the restarted grace = %q, want review", stages)
	}
}

// G3 (decision 2): a head move re-anchors the registration grace of a
// required selection of a base branch that requires no check.
func TestAHeadMoveRestartsTheRegistrationGrace(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer := requiredNoneRun(t, target)
		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		wantGraceRestarted(t, run, func() { run.SetCheckRun(moved, baseline.CheckName, "completed", "success") })
	})
}

// N1: a move of the base branch, which moves the head's test merge commit,
// restarts the registration grace as a head move does.
func TestABaseMoveRestartsTheRegistrationGrace(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer := requiredNoneRun(t, target)
		run.CommitDefaultBranch(maintainer, map[string]string{"CHANGELOG.md": "Unreleased\n"})
		wantGraceRestarted(t, run, func() {})
	})
}

// The coordinator reads the checks of the head's verified test merge as
// well as the head's (legacy): a selected check that fails only on the test
// merge commit fails ci, and the ci_fix Turn gets the test merge commit.
func TestAFailureOnTheTestMergeFailsTheGate(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		scriptFixes(run, 1)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		merge := run.TestMergeSHA(pullRequest)
		run.SetCheckRun(merge, baseline.CheckName, "completed", "failure")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Fatalf("admitted Stages after the test merge's check failed = %q, want ci_fix", stages)
		}
		if fixes := profilePrompts(run, baseline.Developer); len(fixes) != 2 || !strings.Contains(fixes[1], merge) {
			t.Errorf("Developer prompts = %q, want the ci_fix prompt to name the test merge commit %s", fixes, merge)
		}
	})
}

// N2 (Q17, Q18): the failing checks of a failed outcome's summary are
// bounded at entry boundaries: every listed check keeps its whole link,
// none is cut, and the summary, within the bound, says how many failing
// checks it omitted (legacy details_truncated_use_ci_tools).
func TestTheFailingChecksSummaryKeepsWholeEntries(t *testing.T) {
	t.Parallel()
	const selected = 10
	names := make([]string, selected)
	links := make([]string, selected)
	var selection strings.Builder
	selection.WriteString("    checks:\n")
	for index := range selected {
		names[index] = "ci/check-" + strconv.Itoa(10+index)
		links[index] = "https://ci.example/" + strconv.Itoa(10+index) + "/" + strings.Repeat("x", 1400)
		selection.WriteString("      - name: " + names[index] + "\n")
	}
	workflow := strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", selection.String(), 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(workflow))
		scriptProposal(run)
		scriptFixes(run, 1)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		head := proposalHead(t, run)
		for index := range selected {
			run.SetCommitStatus(head, names[index], "failure", links[index])
		}
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()

		ci := activationsOf(mustRead(t, read).Attempts[0], "ci")[0]
		summary := ci.OutcomeSummary
		if ci.Outcome != "failed" || summary == "" {
			t.Fatalf("ci activation = %+v, want failed with a summary", ci)
		}
		if len(summary) > completestage.MaxSummaryLength {
			t.Errorf("summary length = %d, want at most %d", len(summary), completestage.MaxSummaryLength)
		}
		for _, link := range regexp.MustCompile(`https://\S+`).FindAllString(summary, -1) {
			if !slices.ContainsFunc(links, func(whole string) bool { return strings.TrimRight(link, `."`) == whole }) {
				t.Errorf("the summary has the link %q, want only whole links of the failing checks", link)
			}
		}
		listed := 0
		for index, name := range names {
			if !strings.Contains(summary, name) {
				continue
			}
			listed++
			if !strings.Contains(summary, links[index]) {
				t.Errorf("the summary lists %s without its whole link", name)
			}
		}
		if listed == 0 || listed == selected {
			t.Fatalf("the summary lists %d of the %d failing checks, want some but not all within the bound:\n%s", listed, selected, summary)
		}
		if !strings.Contains(summary, "omitted") || !strings.Contains(summary, strconv.Itoa(selected-listed)) {
			t.Errorf("the summary does not say that %d failing checks were omitted:\n%s", selected-listed, summary)
		}
	})
}

// N3: a read of the checks that can never succeed, such as of a Change
// Proposal association that does not decode, hands the Work Item off at
// once, with ci's activation, instead of polling to the deadline and
// reporting a timeout.
func TestAPermanentReadErrorHandsTheGateOffAtOnce(t *testing.T) {
	t.Parallel()
	onSharedTargets(t, func(t *testing.T, target sharedTarget) {
		run, maintainer, issue, _, read, _ := sharedRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		// Round 2 (D2): the repository never stores a recorded association
		// changed, so the test damages the stored one.
		corruptAssociation(t, json.RawMessage(`{"integration":"gitlab","merge_request":7}`))
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()

		item := mustRead(t, read)
		attempt := item.Attempts[0]
		ci := activationsOf(attempt, "ci")
		if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID {
			t.Fatalf("Attempt = %+v, want ci handed off at the read that cannot succeed", attempt)
		}
		// Round-2 pin: exactly CHECKS_UNREADABLE.
		if attempt.Handoff.Cause != handoffChecksUnreadable {
			t.Errorf("Handoff = %+v, want cause %s", attempt.Handoff, handoffChecksUnreadable)
		}
	})
}

// N3 and the deadline boundary: a transient GitHub error keeps ci polling,
// so the checks decide it once GitHub answers again; reads that keep
// failing leave ci waiting until its deadline, which times it out on the
// read at the deadline itself.
func TestATransientReadErrorKeepsPolling(t *testing.T) {
	t.Parallel()
	t.Run("until GitHub answers", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
			scriptProposal(run)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: 2})
			reportCheck(t, run, baseline.CheckName, "completed", "success")
			if hits() == 0 {
				t.Fatal("no read of the Change Proposal failed")
			}
			for range 2 {
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()
			}
			if item := mustRead(t, read); item.Attempts[0].Handoff != nil {
				t.Fatalf("Attempt = %+v, want no handoff for a transient error", item.Attempts[0])
			}
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
				t.Fatalf("admitted Stages = %q, want review once GitHub answered", stages)
			}
		})
	})
	t.Run("until the deadline", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: -1})
			run.AdvanceClock(59 * time.Minute)
			run.Step()
			if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptActive {
				t.Fatalf("Attempt = %+v before the deadline, want it active", item.Attempts[0])
			}
			run.AdvanceClock(time.Minute)
			run.Step()
			wantHandoff(t, mustRead(t, read), repository.HandoffChecksTimedOut)
		})
	})
}

// A head that moves and passes between two reads is the head ci's outcome
// records and its event carries: the passed outcome of that one read names
// the new head, never the head the evaluation started on.
func TestAnOutcomeRecordsTheHeadOfItsRead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		old := proposalHead(t, run)
		run.SetCheckRun(old, baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		run.SetCheckRun(moved, baseline.CheckName, "completed", "success")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()

		if ci := activeChecks(t, mustRead(t, read)); ci.Outcome != "passed" || ci.OutcomeHead != moved {
			t.Fatalf("ci activation = %+v, want passed on the moved head %s", ci, moved)
		}
		reviews := profilePrompts(run, baseline.Reviewer)
		want := `- Event ci.passed from Stage ci at head ` + moved + `, after outcome passed with the summary "Every selected check succeeded on ` + moved + `."`
		if len(reviews) != 1 || !strings.Contains(reviews[0], want) {
			t.Errorf("Reviewer prompts = %q, want one with the line %q", reviews, want)
		}
	})
}

// N4: the outcome of a github_checks activation is recorded by the drain
// that holds its poll's claim, under the checks operation of the
// activation (recordedWorkItems checks every such Save).
func TestAChecksOutcomeIsRecordedUnderItsClaim(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	items := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
	repositories.WorkItems = items
	files := v3Files(v4Workflow)
	files[".omnigrex/team/developer.md"], files[".omnigrex/team/reviewer.md"] = developerProfile, reviewerProfile
	run := scenario.New(t, scenario.Config{Target: configurabletarget.MemoryObserved(repositories, &configurabletarget.Intake{}), Files: files})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	issue := run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
	scriptProposal(run)
	scriptFixes(run, 1)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	reportCheck(t, run, baseline.CheckName, "completed", "failure")
	reportCheck(t, run, baseline.CheckName, "completed", "success")
	if got := items.checksOutcomes(); got != 2 {
		t.Errorf("recorded checks outcomes = %d, want failed and passed", got)
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix", "review"}) {
		t.Errorf("admitted Stages = %q, want development, ci_fix, review", stages)
	}
}
