package coordinator_test

// Phase-two slice V13, fix round 1 (integrity findings 1 and 2, correctness
// finding 1 and nit 3; orchestrator decisions "Fix round 1" of the V13
// brief). Written before the fix.
//
//   - A Handoff is counted once however often its Work Item is written
//     afterwards: a closure and reopening of the Issue, or a resume whose
//     new Attempt hands off again, which is a second Handoff counted once.
//   - The role of the Human Handoff counter is the Role bound to the
//     Handoff's Stage, which the coordinator records with the Attempt when
//     it starts, from the Agent Profiles it reads at the Attempt's commit:
//     REVIEWER for a Stage of a reviewer Profile, none for a github_checks
//     Stage, and for LIMIT_EXHAUSTED the Role of the Stage whose budget was
//     exhausted (Handoff.Stage), not of the activation that requested it.
//   - Counting a Handoff costs no GitHub request: with Telemetry composed,
//     every Handoff makes exactly the GitHub requests, credential and App
//     login lookups, and provider reads it makes without it.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// reviewStartWorkflow starts with a Stage of the reviewer Profile.
const reviewStartWorkflow = `version: 1
stages:
  review:
    profile: reviewer
    instructions: Review the Issue.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      finished:
        kind: done
        ends_attempt: true
`

// checksWorkflow is the walking skeleton with a CI gate: the published
// Change Proposal activates a github_checks Stage, which runs no Turn and
// waits at most 60 minutes for a check run ci that never reports, so its
// deadline hands off (CHECKS_TIMED_OUT).
const checksWorkflow = `version: 1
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
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

// limitWorkflow is the walking skeleton whose development Stage of the
// developer Profile runs at most once per Attempt and is requested again by
// the review Stage of the reviewer Profile, which the published Change
// Proposal activates. The review's request is refused, so its Handoff names
// the reviewer activation that emitted the request and the development
// Stage whose budget it exhausted.
const limitWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    max_activations_per_attempt: 1
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: rework.requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Issue.
    inputs: [work_item]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      rework:
        kind: done
        actions:
          - omnigrex_event: rework.requested
`

// deliver delivers the latest delivery of event and action to the
// coordinator.
func (h *telemetryHarness) deliver(event, action string) {
	h.t.Helper()
	delivery := h.lastDelivery(event, action)
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		h.t.Fatalf("Complete() of %s %s error = %v", event, action, err)
	}
}

// label adds label to issue as the maintainer and delivers it.
func (h *telemetryHarness) label(issue int, label string) {
	h.t.Helper()
	delivery := h.labelAsUser(h.maintainer, issue, label)
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		h.t.Fatalf("Complete() of the label %s error = %v", label, err)
	}
}

// declareThroughTurn has the Turn of request declare outcome through its
// MCP capabilities, opening its Change Proposal first when publish is set,
// and consumes the Turn's completed result, which runs the outcome's
// actions.
func (h *telemetryHarness) declareThroughTurn(request turnexecution.TurnRequest, outcome string, publish bool) {
	h.t.Helper()
	t := h.t
	claimed := h.claimed(request)
	ledger := newRecordingLedger(claimed.Ledger.Authority())
	claimed.Ledger = ledger
	hooks, err := h.launch(claimed)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := hooks.RegisterCapabilities(h.clock.now().Add(time.Hour))
	if err != nil {
		t.Fatalf("RegisterCapabilities() error = %v", err)
	}
	t.Cleanup(func() { h.gateway.Revoke(registered.Registration) })
	turn := &liveTurn{h: h.harness, ledger: ledger, registration: registered.Registration, grant: registered.Grant, claimed: claimed}
	turn.post(t, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"coordinator-test","version":"1.0.0"}}}`, http.StatusOK)
	turn.post(t, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, http.StatusAccepted)
	if publish {
		turn.openChangeProposal(t)
	}
	turn.succeed(t, completestage.ToolName, "declare-"+outcome, map[string]any{"outcome": outcome, "summary": "Declared " + outcome + "."})
	h.publish(request, turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})
	h.redeliver()
	h.consume()
	h.drain()
}

// publishChangeProposal has the development Turn of request open its
// Change Proposal and declare published.
func (h *telemetryHarness) publishChangeProposal(request turnexecution.TurnRequest) {
	h.t.Helper()
	h.declareThroughTurn(request, "published", true)
}

// requestRework publishes the Change Proposal of the development Turn of
// request and has the review Turn it activates request rework, which the
// development Stage's budget refuses.
func (h *telemetryHarness) requestRework(request turnexecution.TurnRequest) {
	h.t.Helper()
	h.publishChangeProposal(request)
	requests := h.turns.submitted()
	if len(requests) != 2 {
		h.t.Fatalf("Turn requests after the publication = %d, want the review Turn", len(requests))
	}
	h.declareThroughTurn(requests[1], "rework", false)
}

// settleClock runs the effect worker for a day of the test's clock.
func (h *telemetryHarness) settleClock() {
	h.t.Helper()
	for range 48 {
		h.clock.advance(time.Hour)
		h.drain()
	}
}

// handedOff requires the latest Attempt to be in Human Handoff and returns
// its Handoff.
func (h *telemetryHarness) handedOff() repository.Handoff {
	h.t.Helper()
	item := h.workItem()
	latest := item.Attempts[len(item.Attempts)-1]
	if latest.State != repository.AttemptHumanHandoff || latest.Handoff == nil {
		h.t.Fatalf("latest Attempt = %s with Handoff %+v, want a Human Handoff", latest.State, latest.Handoff)
	}
	return *latest.Handoff
}

// A later write of the Work Item never counts its Handoff again: closing
// and reopening the Issue after the Handoff writes the Work Item twice.
func TestAHandoffIsCountedOnceWhateverIsWrittenAfterIt(t *testing.T) {
	h := newTelemetryHarness(t)
	issue := h.openIssue()
	request := h.bind(issue)
	h.publish(request, stepBudgetStopped(t))
	h.consume()
	h.drain()
	want := []recordedHandoff{{cause: string(repository.HandoffStepBudgetExhausted), role: "DEVELOPER"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted = %+v, want %+v", counted, want)
	}

	if err := h.github.CloseIssue(h.maintainer, issue); err != nil {
		t.Fatal(err)
	}
	h.deliver("issues", "closed")
	h.drain()
	if item := h.workItem(); !item.Closed {
		t.Fatal("the closure of the Issue did not close the Work Item")
	}
	if err := h.github.ReopenIssue(h.maintainer, issue); err != nil {
		t.Fatal(err)
	}
	h.deliver("issues", "reopened")
	h.drain()
	if item := h.workItem(); item.Closed || !item.Dormant {
		t.Fatalf("Work Item after the reopening: closed %t, dormant %t, want dormant", item.Closed, item.Dormant)
	}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted after the Issue was closed and reopened = %+v, want %+v", counted, want)
	}
	h.telemetry.check(t)
}

// A resume starts a new Attempt in a write after the Handoff, which counts
// nothing; the new Attempt's own Handoff is a second Handoff, counted once.
func TestEachHandoffOfAResumedWorkItemIsCountedOnce(t *testing.T) {
	h := newTelemetryHarness(t)
	issue := h.openIssue()
	request := h.bind(issue)
	h.publish(request, stepBudgetStopped(t))
	h.consume()
	h.drain()

	h.label(issue, "omnigrex:run")
	h.drain()
	requests := h.turns.submitted()
	if len(requests) != 2 || len(h.workItem().Attempts) != 2 {
		t.Fatalf("Turn requests after the resume = %d, Attempts %d, want a second Attempt with its Turn", len(requests), len(h.workItem().Attempts))
	}
	if counted := h.telemetry.counted(); len(counted) != 1 {
		t.Fatalf("Human Handoffs counted after the resume = %+v, want the first one only", counted)
	}

	h.publish(requests[1], turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})
	h.redeliver()
	h.consume()
	h.drain()
	h.handedOff()
	want := []recordedHandoff{
		{cause: string(repository.HandoffStepBudgetExhausted), role: "DEVELOPER"},
		{cause: string(repository.HandoffNoOutcome), role: "DEVELOPER"},
	}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted = %+v, want one per Handoff %+v", counted, want)
	}
	h.telemetry.check(t)
}

// A Handoff of a Stage of the reviewer Profile counts REVIEWER.
func TestAReviewStageHandoffCountsTheReviewerRole(t *testing.T) {
	h := newTelemetryHarness(t)
	h.commitWorkflow(reviewStartWorkflow)
	request := h.bind(h.openIssue())
	h.publish(request, stepBudgetStopped(t))
	h.consume()
	h.drain()
	if handoff := h.handedOff(); handoff.Cause != repository.HandoffStepBudgetExhausted {
		t.Fatalf("Handoff = %+v, want STEP_BUDGET_EXHAUSTED", handoff)
	}
	want := []recordedHandoff{{cause: string(repository.HandoffStepBudgetExhausted), role: "REVIEWER"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted = %+v, want %+v", counted, want)
	}
	h.telemetry.check(t)
}

// A Handoff of a github_checks Stage, which runs no Turn, counts none.
func TestAGitHubChecksHandoffCountsNoRole(t *testing.T) {
	h := newTelemetryHarness(t)
	h.commitWorkflow(checksWorkflow)
	h.publishChangeProposal(h.bind(h.openIssue()))
	h.settleClock()
	handoff := h.handedOff()
	if handoff.Cause != repository.HandoffChecksTimedOut {
		t.Fatalf("Handoff = %+v, want CHECKS_TIMED_OUT", handoff)
	}
	want := []recordedHandoff{{cause: string(repository.HandoffChecksTimedOut), role: "none"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted = %+v, want %+v", counted, want)
	}
	h.telemetry.check(t)
}

// A LIMIT_EXHAUSTED Handoff counts the Role of the Stage whose budget was
// exhausted, the developer Stage here, not of the reviewer activation whose
// request was refused.
func TestALimitExhaustedHandoffCountsTheRoleOfTheExhaustedStage(t *testing.T) {
	h := newTelemetryHarness(t)
	h.commitWorkflow(limitWorkflow)
	h.requestRework(h.bind(h.openIssue()))
	handoff := h.handedOff()
	item := h.workItem()
	activations := item.Attempts[len(item.Attempts)-1].Activations
	if handoff.Cause != repository.HandoffLimitExhausted || handoff.Stage != "development" || len(activations) != 2 || handoff.Activation != activations[1].ID || activations[1].Stage != "review" {
		t.Fatalf("Handoff = %+v, activations %+v, want LIMIT_EXHAUSTED of the development Stage requested by the review activation", handoff, activations)
	}
	want := []recordedHandoff{{cause: string(repository.HandoffLimitExhausted), role: "DEVELOPER"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted = %+v, want %+v", counted, want)
	}
	h.telemetry.check(t)
}

// handoffPath drives one Work Item to a Human Handoff on a harness.
type handoffPath struct {
	workflow string
	cause    repository.HandoffCause
	// before runs before the counted part, after the binding when bound.
	before func(h *telemetryHarness, issue int, request turnexecution.TurnRequest)
	// handOff makes the occurrence that hands the Attempt off.
	handOff func(h *telemetryHarness, issue int, request turnexecution.TurnRequest)
	bind    bool
}

func handoffPaths(t *testing.T) map[string]handoffPath {
	ended := func(technical turnexecution.TechnicalResult) func(h *telemetryHarness, _ int, request turnexecution.TurnRequest) {
		return func(h *telemetryHarness, _ int, request turnexecution.TurnRequest) {
			h.publish(request, technical)
			h.consume()
			h.drain()
		}
	}
	return map[string]handoffPath{
		"a step budget that stopped the Turn": {
			bind: true, cause: repository.HandoffStepBudgetExhausted, handOff: ended(stepBudgetStopped(t)),
		},
		"a Turn without an outcome": {
			bind: true, cause: repository.HandoffNoOutcome,
			handOff: ended(turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}),
		},
		"a failed Turn": {bind: true, cause: repository.HandoffTurnFailed, handOff: ended(turnexecution.TechnicalResult{})},
		"a failed prompt": {
			bind: true, cause: repository.HandoffPromptFailed,
			handOff: ended(turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "provider_error"}}),
		},
		"a review Stage's Turn": {
			workflow: reviewStartWorkflow, bind: true, cause: repository.HandoffStepBudgetExhausted, handOff: ended(stepBudgetStopped(t)),
		},
		"an exhausted Stage budget": {
			workflow: limitWorkflow, bind: true, cause: repository.HandoffLimitExhausted,
			before: func(h *telemetryHarness, _ int, request turnexecution.TurnRequest) {
				h.publishChangeProposal(request)
			},
			handOff: func(h *telemetryHarness, _ int, _ turnexecution.TurnRequest) {
				requests := h.turns.submitted()
				if len(requests) != 2 {
					h.t.Fatalf("Turn requests after the publication = %d, want the review Turn", len(requests))
				}
				h.declareThroughTurn(requests[1], "rework", false)
			},
		},
		"checks that timed out": {
			workflow: checksWorkflow, bind: true, cause: repository.HandoffChecksTimedOut,
			before: func(h *telemetryHarness, _ int, request turnexecution.TurnRequest) {
				h.publishChangeProposal(request)
			},
			handOff: func(h *telemetryHarness, _ int, _ turnexecution.TurnRequest) {
				h.settleClock()
			},
		},
		"an effect that failed for good": {
			workflow: strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: work:started\n", 1),
			cause:    repository.HandoffEffectFailed,
			before: func(h *telemetryHarness, issue int, _ turnexecution.TurnRequest) {
				h.github.InjectFault(fakegithub.Fault{
					Method: http.MethodPost, Path: fmt.Sprintf("/repos/acme/widgets/issues/%d/labels", issue), Body: "work:started",
					Status: http.StatusBadGateway, Times: 1000,
				})
			},
			handOff: func(h *telemetryHarness, issue int, _ turnexecution.TurnRequest) {
				h.label(issue, "omnigrex:workflow:x")
				h.settleClock()
			},
		},
	}
}

// readsLog records every read the core asks of the provider: each Reads
// it opens and each read through one, which the provider may serve from a
// cache that the fake GitHub's request log cannot see.
type readsLog struct {
	mutex sync.Mutex
	reads []string
}

func (log *readsLog) record(read string) {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	log.reads = append(log.reads, read)
}

func (log *readsLog) reset() {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	log.reads = nil
}

func (log *readsLog) sorted() []string {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	reads := slices.Clone(log.reads)
	slices.Sort(reads)
	return reads
}

// readsProvider is the provider whose reads the core opens are logged.
type readsProvider struct {
	integration.Provider
	log *readsLog
}

func (provider readsProvider) Reads(ctx context.Context, delivery string, workItem integration.WorkItemReference) (integration.Reads, error) {
	provider.log.record("Reads")
	reads, err := provider.Provider.Reads(ctx, delivery, workItem)
	if err != nil {
		return nil, err
	}
	return loggedReads{Reads: reads, log: provider.log}, nil
}

type loggedReads struct {
	integration.Reads
	log *readsLog
}

func (reads loggedReads) DefaultBranchCommit(ctx context.Context) (string, error) {
	reads.log.record("DefaultBranchCommit")
	return reads.Reads.DefaultBranchCommit(ctx)
}

func (reads loggedReads) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	reads.log.record("ListDirectoryFiles " + directory)
	return reads.Reads.ListDirectoryFiles(ctx, directory, commitSHA)
}

func (reads loggedReads) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	reads.log.record("FetchFile " + path)
	return reads.Reads.FetchFile(ctx, path, commitSHA)
}

func (reads loggedReads) Open(ctx context.Context) (bool, error) {
	reads.log.record("Open")
	return reads.Reads.Open(ctx)
}

func (reads loggedReads) ChangeProposal(ctx context.Context, reference json.RawMessage) (integration.ChangeProposal, error) {
	reads.log.record("ChangeProposal")
	return reads.Reads.ChangeProposal(ctx, reference)
}

func (reads loggedReads) Branch(ctx context.Context) (integration.Branch, error) {
	reads.log.record("Branch")
	return reads.Reads.Branch(ctx)
}

func (reads loggedReads) BranchHead(ctx context.Context) (string, error) {
	reads.log.record("BranchHead")
	return reads.Reads.BranchHead(ctx)
}

func (reads loggedReads) EvidenceState(ctx context.Context, reference json.RawMessage) (json.RawMessage, error) {
	reads.log.record("EvidenceState")
	return reads.Reads.EvidenceState(ctx, reference)
}

// handoffCost is what the part of a path that hands off cost: its GitHub
// requests and credential resolutions, its App login and Reviewer
// credential lookups, and the reads it asked of the provider, each sorted.
type handoffCost struct{ requests, lookups, reads []string }

// runHandoffPath plays path on a fresh harness, with or without a telemetry
// port, and returns the cost of the part that hands off and the Handoffs
// counted.
func runHandoffPath(t *testing.T, path handoffPath, telemetry bool) (handoffCost, []recordedHandoff) {
	t.Helper()
	h := newTelemetryHarness(t)
	if !telemetry {
		h.config.Core.Telemetry = nil
	}
	log := &readsLog{}
	h.config.WrapProvider = func(provider integration.Provider) integration.Provider {
		return readsProvider{Provider: provider, log: log}
	}
	if path.workflow != "" {
		h.commitWorkflow(path.workflow)
	}
	counted := h.counting()
	issue := h.openIssue()
	var request turnexecution.TurnRequest
	if path.bind {
		request = h.bind(issue)
	}
	if path.before != nil {
		path.before(h, issue, request)
	}
	counted.reset()
	log.reset()
	path.handOff(h, issue, request)
	handoff := h.handedOff()
	if path.cause != "" && handoff.Cause != path.cause {
		t.Fatalf("Handoff = %+v, want %s", handoff, path.cause)
	}
	cost := handoffCost{requests: counted.all(), lookups: counted.allLookups(), reads: log.sorted()}
	slices.Sort(cost.requests)
	slices.Sort(cost.lookups)
	return cost, h.telemetry.counted()
}

// Read parity with telemetry composed (correctness finding 1): counting a
// Human Handoff, whatever its cause, makes no GitHub request and resolves
// no credential or App login that the same Handoff does not make without a
// telemetry port.
func TestCountingAHandoffCostsNoGitHubRequest(t *testing.T) {
	for name, path := range handoffPaths(t) {
		t.Run(name, func(t *testing.T) {
			base, _ := runHandoffPath(t, path, false)
			wired, counted := runHandoffPath(t, path, true)
			if len(counted) != 1 {
				t.Fatalf("Human Handoffs counted with telemetry = %+v, want one", counted)
			}
			for _, compared := range []struct {
				what        string
				wired, base []string
			}{
				{"GitHub requests and credential resolutions", wired.requests, base.requests},
				{"App login and Reviewer credential lookups", wired.lookups, base.lookups},
				{"provider reads", wired.reads, base.reads},
			} {
				if !slices.Equal(compared.wired, compared.base) {
					t.Errorf("%s with telemetry:\n  %s\nwant exactly those without:\n  %s",
						compared.what, strings.Join(compared.wired, "\n  "), strings.Join(compared.base, "\n  "))
				}
			}
		})
	}
}
