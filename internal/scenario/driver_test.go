package scenario_test

// Self-tests of the phase-two scenario driver (plan section 6.3, slice F0a
// in section 6.4). They are written from the plan and describe the driver
// API that the F0a implementation provides and that F0b (the legacy target)
// and V1+ (the configurable coordinator on the memory and PostgreSQL targets)
// build on.
//
// Packages (test support only; production code never imports them):
//
//   - internal/scenario: the target-neutral driver, DSL, effects,
//     canonical transcript, and golden helper.
//   - internal/scenario/fakegithub: a stateful in-memory GitHub behind
//     httptest, reached through github.NewAPIClient. It serves contents at
//     exact commits, Issues, labels, comments, Pull Requests, reviews,
//     check runs, collaborator permissions, and App installation tokens. It
//     signs and emits a webhook for each of its own mutations, including
//     those made with an App identity (sender "<slug>[bot]", type "Bot"),
//     and records every repository mutation in an ordered, normalized log.
//   - internal/scenario/scriptedagent: the portable intent vocabulary
//     (Comment, OpenChangeProposal, Finish) and the scripted agent that
//     replaces Pi as runtime backend. A target binds intents to MCP tool
//     calls (scriptedagent.Binding); the agent issues them through the real
//     gateway with the Turn's own grant and records each call's outcome.
//   - internal/scenario/memorytarget: the unit-tier memory target. It
//     composes the real webhook.Handler over an in-memory deduplicating
//     inbox, the memory bindings of the execution platform
//     (internal/turnexecution/memory), the real ExecutionWorker and
//     Launcher over the scripted runtime, and the real generic MCP gateway
//     with the GitHub capability group over the fake GitHub.
//
// Targets. A scenario.TargetFactory receives the scenario.Environment (fake
// GitHub, webhook secret, clock, scripted agent) and returns a
// scenario.Target: its real webhook endpoint (Webhooks), its workers
// (Workers), its Turn admissions (Admissions), and Close. F0a implements
// only the memory target; legacy and postgres targets implement the same
// interface later.
//
// Coordinator seam. The memory target has no coordinator of its own. It
// takes one through memorytarget.Config: a constructor receiving
// memorytarget.Ports (Turn request and result ports, Session provisioning,
// the scripted runtime binding, the gateway, the GitHub API client and App
// credentials, and the scenario clock) and returning a
// memorytarget.Coordinator. The coordinator receives every newly inserted
// inbox delivery in arrival order (HandleDelivery), submits Turn requests
// through the platform ports, binds the trusted hooks of claimed Turns
// (memory.Applications), contributes its own workers, describes each
// accepted Turn request as a scenario.Admission, and binds the intent
// vocabulary to its tools. These self-tests use the probe coordinator in
// probe_test.go; V1 plugs the configurable coordinator into the same seam.
//
// Effects. Scenarios assert only scenario.Effects: the semantic projection
// of fake GitHub state, the ordered mutation log, and the Turn admissions as
// (Profile, Role, Stage, Inputs). Run.Transcript is their canonical
// serialization: two runs of one scenario are byte-identical. Inputs that
// do not mutate GitHub, such as a redelivered webhook, never appear in it.
//
// Stepping and clock. Run.Step runs the fake GitHub webhook dispatcher and
// every target worker round-robin, one ProcessNext call per worker per
// round, until a whole round processes nothing. It never sleeps. The clock
// is fixed at a deterministic start and moves only by Run.AdvanceClock.
//
// DSL. scenario.New(t, Config) starts a Run on one target over the fixed
// repository Owner/Repository with the DeveloperApp and ReviewerApp
// installed; scenario.Play runs a portable scenario.Scenario (Name, initial
// Files, Play) on a target. Run methods fail the test on error: User,
// OpenIssue, AddLabel, Comment (human actions in the fake), Script (queue
// one Turn's intents for a Profile), Step, AdvanceClock, Deliver (sign and
// post a raw delivery), DeliverWithSignature (post with the given
// X-Hub-Signature-256 value, omitted when empty), Redeliver (repost a fake
// delivery unchanged), Effects, Transcript, AgentCalls, and GitHub for the
// fake itself. Deliver and Redeliver return the real Handler's HTTP status.
// The memory target grants DeveloperApp credentials to the Developer
// repository authority and ReviewerApp credentials to the Reviewer one.
// CheckGolden and AssertGolden (with -scenario.update) compare transcripts with
// <dir>/<scenario>.golden, testdata/baseline for AssertGolden.
//
// Fix round 1 additions. Each fakegithub.Mutation carries Details, its
// normalized semantic payload: "labels" (names in request order,
// comma-joined) for label adds and removals, "class" (the marker class,
// never the text) for comments, "state" for reviews, "head" and "base" for
// opened Pull Requests, and "name", "head_sha", "status", and "conclusion"
// for check runs. The transcript renders Details, and neither depends on
// object identities allocated for token minting, reads, or unrelated
// objects. Run also drives CommitDefaultBranch, PushBranch, SubmitReview,
// and SetCheckRun. The intent vocabulary adds PublishChanges(message), a
// further publication of the Turn's Change Proposal branch, and terminal
// intents besides Finish (see fix round 2 for their semantics). The
// memory target publishes workspace changes as a bot-authored push to the
// fake, so publish_changes and open_pr produce a real Change Proposal. The
// scripted agent records Rejected only for a gateway refusal; a transport
// or authentication failure is reported, never passed off as a refusal.
//
// Fix round 2 additions. A script ends with exactly one terminal intent:
// Finish; Hang(), the agent never answers and the Turn ends through the
// worker's deadline path with a published PromptErrorDeadline result, no
// wall clock, no clock advance, and no recovery; Crash(), a Runtime Process
// transport failure with a published PromptErrorFailure result; or
// WorkerLost(), the worker abandons the Turn as lease lost and only
// recovery after lease expiry on the scenario clock ends it (endings_test.go
// and recovery_test.go). Agent.FailCleanup(err) makes the cleanup of the
// next scripted Runtime Process fail; execution-worker errors other than
// the scripted ending reach Step and fail the test. Target has a clock hook,
// AdvanceClock(d) error, which Run.AdvanceClock calls after moving the
// scenario clock, so a target with its own durable times (PostgreSQL) can
// shift lease and available-at times. Run.CloseIssue and Run.ReopenIssue
// change an Issue's state as a human, and an App changes it with PATCH
// /repos/{owner}/{repo}/issues/{number} and a "state" field; both emit
// issues.closed and issues.reopened, record the mutation with Details
// "state", and show in the projection. Run.BotComment(app, number, body)
// comments as the App's bot. PUSH mutations carry Details "branch",
// "before", and "after". The transcript renders commit SHAs symbolically,
// never as hex, keeping equal commits equal across Pull Request heads,
// review commits, check runs, and pushes. The memory target's publisher
// checks the expected branch head before it records a proposed tip or
// allocates a commit. The golden update flag is -scenario.update.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

var developerBot = scenario.DeveloperApp + "[bot]"

func repositoryPath(suffix string) string {
	return fmt.Sprintf("/repos/%s/%s%s", scenario.Owner, scenario.Repository, suffix)
}

func labeledDelivery(t *testing.T, run *scenario.Run, label string) fakegithub.Delivery {
	t.Helper()
	var found []fakegithub.Delivery
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event != "issues" || delivery.Action != "labeled" {
			continue
		}
		var payload struct {
			Label struct {
				Name string `json:"name"`
			} `json:"label"`
		}
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatalf("decode issues.labeled payload: %v", err)
		}
		if payload.Label.Name == label {
			found = append(found, delivery)
		}
	}
	if len(found) != 1 {
		t.Fatalf("found %d issues.labeled deliveries for %q, want exactly one", len(found), label)
	}
	return found[0]
}

func mutationsBy(effects scenario.Effects, actor string) []string {
	var requests []string
	for _, mutation := range effects.Mutations {
		if mutation.Actor == actor {
			requests = append(requests, mutation.Method+" "+mutation.Path)
		}
	}
	return requests
}

func issueProjection(t *testing.T, effects scenario.Effects, number int) fakegithub.ProjectedIssue {
	t.Helper()
	for _, issue := range effects.GitHub.Issues {
		if issue.Number == number {
			return issue
		}
	}
	t.Fatalf("projection has no Issue #%d: %+v", number, effects.GitHub.Issues)
	return fakegithub.ProjectedIssue{}
}

// activate opens an Issue as a write-permission human, scripts the probe
// Turn, adds the trigger label, and steps to quiescence.
func activate(run *scenario.Run, intents ...scriptedagent.Intent) int {
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Probe the driver", "Please act on this Issue.")
	run.Script(probeProfile, intents...)
	run.AddLabel(alice, issue, "omnigrex:run")
	run.Step()
	return issue
}

var probeScenario = scenario.Scenario{
	Name:  "probe-activation",
	Files: map[string]string{"README.md": "probe repository\n"},
	Play: func(run *scenario.Run) {
		activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.Finish("done", "Probe finished."))
	},
}

// The plan's named F0a self-test: a replayed delivery leaves the effect log
// unchanged, because the target deduplicates deliveries before processing.
func TestReplayedDeliveryLeavesEffectLogUnchanged(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.Finish("done", "Probe finished."))

	before := run.Effects()
	if len(before.Admissions) != 1 {
		t.Fatalf("admissions = %+v, want the one probe Turn admitted by the labeled delivery", before.Admissions)
	}
	if got := issueProjection(t, before, issue).Labels; !slices.Contains(got, "probe:seen") || !slices.Contains(got, "probe:turn-finished") {
		t.Fatalf("Issue labels = %v, want the probe's reaction to the delivery and its Turn", got)
	}
	transcript := run.Transcript()
	calls := run.AgentCalls()

	delivery := labeledDelivery(t, run, "omnigrex:run")
	if status := run.Redeliver(delivery.ID); status != http.StatusAccepted {
		t.Fatalf("Redeliver(%s) status = %d, want %d from the real webhook handler", delivery.ID, status, http.StatusAccepted)
	}
	run.Step()

	if after := run.Transcript(); !bytes.Equal(after, transcript) {
		t.Fatalf("transcript changed after a replayed delivery\nbefore:\n%s\nafter:\n%s", transcript, after)
	}
	if got := run.AgentCalls(); !slices.Equal(got, calls) {
		t.Fatalf("agent calls after replay = %+v, want unchanged %+v", got, calls)
	}
}

func signature(secret, body []byte) string {
	digest := hmac.New(sha256.New, secret)
	_, _ = digest.Write(body)
	return "sha256=" + hex.EncodeToString(digest.Sum(nil))
}

// forgedLabeledDelivery derives a well-formed issues.labeled delivery for an
// existing Issue from the fake's own issues.opened delivery.
func forgedLabeledDelivery(t *testing.T, run *scenario.Run, issue int, sender fakegithub.User) fakegithub.Delivery {
	t.Helper()
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event != "issues" || delivery.Action != "opened" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatalf("decode issues.opened payload: %v", err)
		}
		opened, _ := payload["issue"].(map[string]any)
		if number, _ := opened["number"].(float64); int(number) != issue {
			continue
		}
		payload["action"] = "labeled"
		payload["label"] = map[string]any{"name": "omnigrex:run"}
		payload["sender"] = map[string]any{"id": sender.ID, "login": sender.Login, "type": "User"}
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return fakegithub.Delivery{ID: "f0a00000-0000-4000-8000-000000000001", Event: "issues", Action: "labeled", Payload: encoded}
	}
	t.Fatalf("no issues.opened delivery for Issue #%d", issue)
	return fakegithub.Delivery{}
}

func TestInvalidOrMissingSignatureIsRejectedWithoutEffects(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Forged trigger", "Nobody labeled this Issue.")
	run.Script(probeProfile, scriptedagent.Finish("done", "Probe finished."))
	run.Step()
	baseline := run.Transcript()

	forged := forgedLabeledDelivery(t, run, issue, alice)
	for name, header := range map[string]string{
		"missing":      "",
		"wrong secret": signature([]byte("not-the-webhook-secret"), forged.Payload),
		"malformed":    "sha256=not-hex",
		"other body":   signature([]byte("x"), []byte(`{"action":"labeled"}`)),
	} {
		if status := run.DeliverWithSignature(forged, header); status != http.StatusUnauthorized {
			t.Errorf("%s signature: status = %d, want %d", name, status, http.StatusUnauthorized)
		}
	}
	run.Step()
	if got := run.Transcript(); !bytes.Equal(got, baseline) {
		t.Fatalf("rejected deliveries changed the transcript\nbefore:\n%s\nafter:\n%s", baseline, got)
	}
	if admissions := run.Effects().Admissions; len(admissions) != 0 {
		t.Fatalf("admissions = %+v, want none from rejected deliveries", admissions)
	}

	// Control: the same delivery correctly signed is accepted and acted on,
	// so only the signature kept the forged copies out.
	if status := run.Deliver(forged); status != http.StatusAccepted {
		t.Fatalf("signed delivery status = %d, want %d", status, http.StatusAccepted)
	}
	run.Step()
	if admissions := run.Effects().Admissions; len(admissions) != 1 {
		t.Fatalf("admissions = %+v, want the probe Turn of the signed delivery", admissions)
	}
}

func TestScriptedAgentActsThroughTheGatewayWithTheTurnGrant(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run,
		scriptedagent.Comment("Probe agent reporting."),
		scriptedagent.OpenChangeProposal("Probe change", "Outside the probe grant."),
		scriptedagent.Finish("done", "Probe finished."),
	)

	wantCalls := []scriptedagent.Call{
		{Profile: probeProfile, Tool: mcp.ToolCommentOnIssue, Status: scriptedagent.Succeeded},
		{Profile: probeProfile, Tool: mcp.ToolOpenPR, Status: scriptedagent.Rejected},
	}
	if got := run.AgentCalls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("agent calls = %+v, want %+v", got, wantCalls)
	}

	effects := run.Effects()
	wantAdmissions := []scenario.Admission{{
		Profile: probeProfile, Role: string(role.Developer), Stage: probeStage, Inputs: []scenario.Input{scenario.IssueInput(issue)},
	}}
	if !reflect.DeepEqual(effects.Admissions, wantAdmissions) {
		t.Fatalf("admissions = %+v, want %+v", effects.Admissions, wantAdmissions)
	}

	labels := "POST " + repositoryPath(fmt.Sprintf("/issues/%d/labels", issue))
	comments := "POST " + repositoryPath(fmt.Sprintf("/issues/%d/comments", issue))
	wantBot := []string{labels, comments, labels}
	if got := mutationsBy(effects, developerBot); !slices.Equal(got, wantBot) {
		t.Fatalf("%s mutations = %v, want the probe label, the agent comment, and the result label %v", developerBot, got, wantBot)
	}
	for _, mutation := range effects.Mutations {
		if strings.HasSuffix(mutation.Path, "/pulls") {
			t.Fatalf("mutation log has %+v; a tool outside the grant must leave no mutation", mutation)
		}
	}
	if len(effects.GitHub.PullRequests) != 0 {
		t.Fatalf("projection has Pull Requests %+v, want none", effects.GitHub.PullRequests)
	}

	projected := issueProjection(t, effects, issue)
	wantLabels := []string{"omnigrex:run", "probe:seen", "probe:turn-finished"}
	if !slices.Equal(projected.Labels, wantLabels) {
		t.Fatalf("Issue labels = %v, want %v", projected.Labels, wantLabels)
	}
	wantComments := []fakegithub.ProjectedComment{{Author: developerBot, Class: fakegithub.CommentOmnigrex}}
	if !slices.Equal(projected.Comments, wantComments) {
		t.Fatalf("Issue comments = %+v, want the agent's marked comment %+v", projected.Comments, wantComments)
	}
}

func TestStepRunsDueEffectsOnlyAfterTheClockAdvances(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run, scriptedagent.Finish("done", "Probe finished."))

	commentsOn := func() []fakegithub.ProjectedComment { return issueProjection(t, run.Effects(), issue).Comments }
	if got := commentsOn(); len(got) != 0 {
		t.Fatalf("comments = %+v before the reminder is due, want none", got)
	}
	run.Step()
	run.AdvanceClock(probeReminderDelay - time.Minute)
	run.Step()
	if got := commentsOn(); len(got) != 0 {
		t.Fatalf("comments = %+v one minute before the reminder is due, want none", got)
	}
	run.AdvanceClock(time.Minute)
	run.Step()
	want := []fakegithub.ProjectedComment{{Author: developerBot, Class: fakegithub.CommentOmnigrex}}
	if got := commentsOn(); !slices.Equal(got, want) {
		t.Fatalf("comments = %+v once the reminder is due, want %+v", got, want)
	}
}

func TestSameScenarioYieldsByteIdenticalTranscripts(t *testing.T) {
	first := scenario.Play(t, probeScenario, probeTarget()).Transcript()
	second := scenario.Play(t, probeScenario, probeTarget()).Transcript()
	if len(first) == 0 {
		t.Fatal("transcript is empty")
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("transcripts differ between runs\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	for _, want := range []string{developerBot, "alice", repositoryPath("/issues/1/comments"), probeProfile, probeStage} {
		if !bytes.Contains(first, []byte(want)) {
			t.Errorf("transcript does not mention %q:\n%s", want, first)
		}
	}
	if inputs := admissionInputs(t, first); !slices.Equal(inputs, []string{"issue #1"}) {
		t.Errorf("transcript admission inputs = %q, want the one probe admission's [issue #1]:\n%s", inputs, first)
	}
}

// stubTarget is a target-neutral double that records webhooks and runs
// scripted workers, so the driver contract is checked without a
// coordinator.
type stubTarget struct {
	environment scenario.Environment
	received    []string
	log         []string
	queues      [2][]string
	closed      bool
	// advances records each clock hook call: its duration and the scenario
	// clock's instant when the target saw it.
	advances []string
}

// AdvanceClock is the target clock hook: it records the shift.
func (target *stubTarget) AdvanceClock(d time.Duration) error {
	target.advances = append(target.advances, fmt.Sprintf("%s at %s", d, target.environment.Clock.Now().Format(time.RFC3339)))
	return nil
}

func (target *stubTarget) Webhooks() http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		if request.Header.Get("X-Hub-Signature-256") != signature(target.environment.WebhookSecret, body) {
			response.WriteHeader(http.StatusUnauthorized)
			return
		}
		var payload struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(body, &payload)
		target.received = append(target.received, request.Header.Get("X-GitHub-Event")+"."+payload.Action)
		response.WriteHeader(http.StatusAccepted)
	})
}

func (target *stubTarget) Workers() []scenario.Worker {
	// The first worker hands each item to the second.
	return []scenario.Worker{
		scenario.WorkerFunc(func(context.Context) (bool, error) {
			if len(target.queues[0]) == 0 {
				return false, nil
			}
			item := target.queues[0][0]
			target.queues[0] = target.queues[0][1:]
			target.log = append(target.log, "first:"+item)
			target.queues[1] = append(target.queues[1], item)
			return true, nil
		}),
		scenario.WorkerFunc(func(context.Context) (bool, error) {
			if len(target.queues[1]) == 0 {
				return false, nil
			}
			item := target.queues[1][0]
			target.queues[1] = target.queues[1][1:]
			target.log = append(target.log, "second:"+item)
			return true, nil
		}),
	}
}

func (target *stubTarget) Admissions() []scenario.Admission { return nil }
func (target *stubTarget) Receipts() []scenario.Receipt     { return nil }

func (target *stubTarget) Close() error {
	target.closed = true
	return nil
}

// The clock hook is part of every target.
var _ = scenario.Target.AdvanceClock

func TestAdvanceClockShiftsTheTargetClock(t *testing.T) {
	var stub *stubTarget
	run := scenario.New(t, scenario.Config{Target: recordingStub(&stub)})
	run.AdvanceClock(30 * time.Minute)
	run.AdvanceClock(24 * time.Hour)

	// The target sees each shift after the scenario clock moved.
	want := []string{"30m0s at 2026-01-05T09:30:00Z", "24h0m0s at 2026-01-06T09:30:00Z"}
	if !slices.Equal(stub.advances, want) {
		t.Fatalf("target clock hook calls = %v, want %v", stub.advances, want)
	}
}

func TestStepDeliversWebhooksAndRunsWorkersRoundRobinUntilQuiescent(t *testing.T) {
	var target *stubTarget
	factory := func(environment scenario.Environment) (scenario.Target, error) {
		if environment.GitHub == nil || environment.Clock == nil || environment.Agent == nil || len(environment.WebhookSecret) == 0 {
			return nil, fmt.Errorf("incomplete environment %+v", environment)
		}
		target = &stubTarget{environment: environment, queues: [2][]string{{"a", "b", "c"}}}
		return target, nil
	}
	var closed *stubTarget
	t.Run("run", func(t *testing.T) {
		run := scenario.New(t, scenario.Config{Target: factory})
		closed = target
		alice := run.User("alice", fakegithub.Write)
		issue := run.OpenIssue(alice, "Stub", "Stub body")
		run.AddLabel(alice, issue, "triage")
		run.Comment(alice, issue, "Hello")
		run.Step()

		wantLog := []string{"first:a", "second:a", "first:b", "second:b", "first:c", "second:c"}
		if !slices.Equal(target.log, wantLog) {
			t.Fatalf("worker log = %v, want one ProcessNext per worker per round %v", target.log, wantLog)
		}
		wantReceived := []string{"issues.opened", "issues.labeled", "issue_comment.created"}
		if !slices.Equal(target.received, wantReceived) {
			t.Fatalf("target webhooks = %v, want the fake's deliveries in order %v", target.received, wantReceived)
		}
		run.Step()
		if len(target.log) != len(wantLog) || len(target.received) != len(wantReceived) {
			t.Fatalf("a quiescent Step processed more work: log %v, webhooks %v", target.log, target.received)
		}

		start := target.environment.Clock.Now()
		run.AdvanceClock(90 * time.Minute)
		if got := target.environment.Clock.Now(); !got.Equal(start.Add(90 * time.Minute)) {
			t.Fatalf("clock = %s after advancing 90m from %s", got, start)
		}
	})
	if closed == nil || !closed.closed {
		t.Fatal("the driver did not close the target when the test ended")
	}

	// The clock starts at the same deterministic instant in every run.
	starts := make([]time.Time, 2)
	for index := range starts {
		scenario.New(t, scenario.Config{Target: factory})
		starts[index] = target.environment.Clock.Now()
	}
	if !starts[0].Equal(starts[1]) {
		t.Fatalf("clock starts differ between runs: %s and %s", starts[0], starts[1])
	}
}
