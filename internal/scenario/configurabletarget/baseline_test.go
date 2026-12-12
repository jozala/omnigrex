package configurabletarget_test

// Phase-two slice V1 (memory part), plan sections 6.3, 6.4, and 8: the
// walking skeleton of the configurable Workflow coordinator on the memory
// target. The tests are written from the plan before the coordinator exists.
//
// Assumed API of package internal/scenario/configurabletarget, test support
// like internal/scenario/legacytarget:
//
//	// MemoryObserved returns the memory target of the configurable
//	// coordinator: the coordinator over the given repositories, such as the
//	// memory repositories (internal/coordinator/repository/memory), plugged
//	// into internal/scenario/memorytarget, so it runs behind the real
//	// webhook Handler, the real generic MCP gateway with the GitHub group
//	// and the generic complete_stage tool, and the turnexecution memory
//	// bindings. It records its webhook intake in intake (intake_test.go).
//	// Its Omnigrex Apps are scenario.DeveloperApp and scenario.ReviewerApp.
//	func MemoryObserved(repositories repository.Repositories, intake *Intake) scenario.TargetFactory
//
// The memory target reports an admission when the coordinator submits a
// Turn request: Profile is the Stage's Agent Profile, Role the Profile's
// Role, Stage the Definition's Stage name, and Inputs the Stage's inputs,
// such as the Work Item Issue for the input source issue.
//
// The target's intent binding (memorytarget.Coordinator.Intents) maps the
// portable intents to the configurable coordinator's tools: Comment to
// comment_on_issue, OpenChangeProposal to publish_changes and then open_pr,
// PublishChanges to publish_changes, and Finish(outcome, summary) to the
// generic complete_stage(outcome, summary) (Q5). Each call gets a fresh
// operation id. V1 binds no other intent.
//
// Design details the plan leaves open, chosen here as the simplest ones
// consistent with the plan, the F0b goldens, and DIVERGENCES.md:
//
//   - COMPLETED is projected level-based (Q19, decision 0069) by the
//     Developer App as the label omnigrex:completed on the Issue only.
//   - The binding label stays on the Issue as the projection of the binding;
//     unlike legacy omnigrex:run it is not consumed (DIVERGENCES entry 1).
//   - A binding label from a human with write permission that does not bind,
//     because the Work Item is already bound to another Workflow (Q9) or the
//     Definitions of the default branch do not load (Q7), is rejected: the
//     Developer App removes that label from the Issue and reports the
//     rejection in one Omnigrex comment on the Issue. The binding never
//     changes.
//   - A binding label from an actor that the trigger's actor policy does not
//     admit (Q16: below write permission, or an Omnigrex App) is ignored
//     without any effect, so unauthorized actors cannot make Omnigrex write.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	developerBot = scenario.DeveloperApp + "[bot]"
	workItem     = 1
	pullRequest  = 2
	branch       = "omnigrex/issue-1"

	developerProfile = "---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n  edit: allow\n  write: allow\n  bash: allow\n---\nAct as the Developer of the scenario repository.\n"
	reviewerProfile  = "---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n---\nAct as the Reviewer of the scenario repository.\n"

	// walkingSkeleton is the V1 Definition: one development Stage bound to
	// the developer Agent Profile, activated by the built-in
	// workflow.started event of every Attempt (Q11), with the Work Item
	// Issue as its input (Q17), whose published outcome needs the Change
	// Proposal at the published head and ends the Attempt (Q5, Q28). It
	// declares the labels Omnigrex presented by default before V12 (Q32).
	walkingSkeleton = "version: 1\n" + formerDefaultStates + `stages:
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
`
)

// v1Setup configures the scenario repository for the configurable
// coordinator: the legacy Agent Profiles and Workflow x, bound by its
// binding label. V1 has no Human Handoff to resume; the resume label is the
// one of DIVERGENCES entry 5 and no V1 scenario uses it.
var v1Setup = baseline.Setup{
	StartLabel:  bindingLabelX,
	ResumeLabel: legacyStartLabel,
	Files: map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
		".omnigrex/workflows/x.yaml":  walkingSkeleton,
	},
}

func baselineScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(v1Setup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// TestV1Baseline plays V1's baseline scenarios on every target (memory,
// and postgres in the integration tier). Each first passes V1's own checks
// and is then compared with its legacy golden under the reviewed scope rules
// of parity_test.go.
func TestV1Baseline(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]func(*testing.T, *scenario.Run){
		"activation-to-pr":           checkActivationToPR,
		"duplicate-binding-delivery": checkDuplicateBindingDelivery,
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.Play(t, baselineScenario(t, name), observedOn(t, target))
				check(t, run)
				compareWithLegacyGolden(t, name, run.Transcript())
			})
		})
	}
}

// activation-to-pr: binding the Issue to Workflow x by its label starts
// Attempt 1, whose workflow.started activates the development Stage; the
// Developer Turn publishes and opens the Change Proposal through open_pr
// (Q20) and completes the Stage through complete_stage with the published
// outcome, whose kind change_proposal_published ends the Attempt (Q28).
// COMPLETED is projected on the Issue. Exactly V1's specified transcript.
func checkActivationToPR(t *testing.T, run *scenario.Run) {
	t.Helper()
	wantTranscript(t, run, v1ActivationToPR)
	wantCalls(t, run, proposalCalls...)
	effects := run.Effects()
	pull := changeProposal(t, effects)
	if heads := developerPushes(effects); len(heads) != 1 || pull.HeadSHA != heads[0] {
		t.Errorf("Change Proposal head = %s, Developer App pushes %q; want the Turn's one publication", pull.HeadSHA, heads)
	}
}

// duplicate-binding-delivery: the replayed binding deliveries add nothing.
// The inbox deduplicates both replays by delivery ID, and the transcript is
// exactly activation-to-pr's.
func checkDuplicateBindingDelivery(t *testing.T, run *scenario.Run) {
	t.Helper()
	checkActivationToPR(t, run)
	labeled := labeledDelivery(t, run, bindingLabelX)
	accepted, deduplicated := map[string]int{}, map[string]int{}
	for _, receipt := range run.Receipts() {
		if receipt.Accepted {
			accepted[receipt.DeliveryID]++
		} else {
			deduplicated[receipt.DeliveryID]++
		}
	}
	for _, delivery := range run.GitHub().Deliveries() {
		if accepted[delivery.ID] != 1 {
			t.Errorf("delivery %s (%s.%s) accepted %d times, want once", delivery.ID, delivery.Event, delivery.Action, accepted[delivery.ID])
		}
	}
	if want := map[string]int{labeled: 2}; !reflect.DeepEqual(deduplicated, want) {
		t.Errorf("deduplicated deliveries = %v, want both replays of %s", deduplicated, labeled)
	}
}

// proposalCalls are the Developer's calls of a Turn that opens the Change
// Proposal and declares it published.
var proposalCalls = []scriptedagent.Call{
	{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
	{Profile: baseline.Developer, Tool: "open_pr", Status: scriptedagent.Succeeded},
	{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
}

// wantTranscript compares the Run's transcript after baseline.Normalize,
// which drops repository label provisioning and Omnigrex comment edits, with
// want after the same normalization.
func wantTranscript(t *testing.T, run *scenario.Run, want string) {
	t.Helper()
	got := baseline.Normalize(run.Transcript())
	if normalized := baseline.Normalize([]byte(want)); string(got) != string(normalized) {
		t.Errorf("transcript after baseline.Normalize:\n%s\nwant:\n%s", got, normalized)
	}
}

func wantCalls(t *testing.T, run *scenario.Run, want ...scriptedagent.Call) {
	t.Helper()
	if got := run.AgentCalls(); !slices.Equal(got, want) {
		t.Errorf("agent calls = %+v, want %+v", got, want)
	}
}

func changeProposal(t *testing.T, effects scenario.Effects) fakegithub.ProjectedPullRequest {
	t.Helper()
	if len(effects.GitHub.PullRequests) != 1 {
		t.Fatalf("Pull Requests = %+v, want exactly the one Change Proposal", effects.GitHub.PullRequests)
	}
	return effects.GitHub.PullRequests[0]
}

// developerPushes returns the heads the Developer App pushed, in order.
func developerPushes(effects scenario.Effects) []string {
	var heads []string
	for _, mutation := range effects.Mutations {
		if mutation.Actor == developerBot && mutation.Method == "PUSH" {
			heads = append(heads, mutation.Details["after"])
		}
	}
	return heads
}

// labeledDelivery is the ID of the issues.labeled delivery that added label.
func labeledDelivery(t *testing.T, run *scenario.Run, label string) string {
	t.Helper()
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event == "issues" && delivery.Action == "labeled" && slices.Contains(labelsOf(t, delivery), label) {
			return delivery.ID
		}
	}
	t.Fatalf("no issues.labeled delivery of %s", label)
	return ""
}
