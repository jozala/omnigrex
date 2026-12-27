package coordinator_test

// Phase-two slice V8 (plan sections 3.7, 3.10, and 3.15 LL3; Q14, Q18;
// decision 0080): the core's part of the published output. Written from
// the plan before the implementation.
//
//   - complete_stage accepts a summary of 1 to definition.MaxSummaryLength
//     characters and strips it of control characters other than newline
//     and tab before it records it; it records the summary as the agent
//     wrote it otherwise (decision 0080: stored as written, neutralized at
//     publication).
//   - The core redacts the deployment's secrets, the Turn's repository
//     credential among them, in the agent text of every action context
//     (RedactedAgentOutput, RedactedHandoffDetail) and in whatever it logs,
//     and keeps the written text in AgentOutput and the stored summary
//     (LL3). The GitHub provider gives the installation token it clones
//     with to the redaction callback of Prerequisites; the core treats it as
//     a deployment secret from then on.
//
// The action context is read by reflection, as in
// internal/scenario/configurabletarget/v8_context_test.go, so that the
// package compiles before V8.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Q18, decision 0080: complete_stage strips the control characters of the
// summary other than newline and tab, C0, DEL, and C1 alike, and records
// the rest as written.
func TestCompleteStageStripsControlCharactersFromTheSummary(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	const (
		dirty     = "Added\x00 the\a greeting\x1b[31m.\r\n\tIt welcomes @alice\x7f and\u009b /omnigrex run.\u0085"
		sanitized = "Added the greeting[31m.\n\tIt welcomes @alice and /omnigrex run."
	)
	turn.succeed(t, completestage.ToolName, "declare-dirty", map[string]any{"outcome": "published", "summary": dirty})
	if summary := turn.recordedOutcome(t).OutcomeSummary; summary != sanitized {
		t.Errorf("recorded summary = %q, want %q: control characters stripped, mentions and commands kept as written", summary, sanitized)
	}
}

// Q18: the summary is bounded in characters, not bytes: one of the bound
// in multi-byte characters is accepted as written, one over it refused.
func TestCompleteStageBoundsTheSummaryInCharacters(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	over := strings.Repeat("a", definition.MaxSummaryLength+1)
	if refused(t, turn, "declare-over", map[string]any{"outcome": "published", "summary": over}) == "" {
		t.Errorf("complete_stage accepted a summary of %d characters", len(over))
	}
	bound := strings.Repeat("é", definition.MaxSummaryLength)
	turn.succeed(t, completestage.ToolName, "declare-bound", map[string]any{"outcome": "published", "summary": bound})
	if summary := turn.recordedOutcome(t).OutcomeSummary; summary != bound {
		t.Errorf("recorded summary of %d bytes differs from the summary of the bound", len(summary))
	}
}

// refused calls complete_stage with arguments and returns its refusal, a
// tool error or a protocol error, or "" when it accepted them.
func refused(t *testing.T, turn *liveTurn, operation string, arguments map[string]any) string {
	t.Helper()
	turn.calls++
	arguments["operation_id"] = operation
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": turn.calls + 1, "method": "tools/call",
		"params": map[string]any{"name": completestage.ToolName, "arguments": arguments},
	})
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result *struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
		Error *struct{ Message string } `json:"error"`
	}
	if err := json.Unmarshal(turn.post(t, mcp.ProtocolVersion, string(body), http.StatusOK), &response); err != nil {
		t.Fatal(err)
	}
	switch {
	case response.Error != nil:
		return response.Error.Message
	case response.Result != nil && response.Result.IsError && len(response.Result.Content) > 0:
		return response.Result.Content[0].Text
	}
	return ""
}

// v8BlockedSkeleton is the walking skeleton whose development Stage may
// declare blocked, with an on_handoff comment that includes the agent's
// output and the Handoff's cause.
const v8BlockedSkeleton = `version: 1
on_handoff:
  - github_comment:
      text: A human needs to take over.
      include_handoff_cause: true
      include_agent_output: true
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
        ends_attempt: true
      blocked:
        kind: blocked
`

// launchRedacting launches the claimed Turn as the Launcher does, records
// what Prerequisites gives the redaction callback, and returns the live
// Turn.
func launchRedacting(t *testing.T, h *retryHarness, request turnexecution.TurnRequest) (*liveTurn, []string) {
	t.Helper()
	claimed := h.claimed(request)
	ledger := newRecordingLedger(claimed.Ledger.Authority())
	claimed.Ledger = ledger
	application, err := h.coordinator.BindTurn(claimed)
	if err != nil {
		t.Fatalf("BindTurn: %v", err)
	}
	var secrets []string
	if _, err := application.Prerequisites(context.Background(), func(secret string) { secrets = append(secrets, secret) }); err != nil {
		t.Fatalf("Prerequisites: %v", err)
	}
	intent, err := application.Launch(context.Background())
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	registered, err := intent.Hooks.RegisterCapabilities(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("RegisterCapabilities() error = %v", err)
	}
	t.Cleanup(func() { h.gateway.Revoke(registered.Registration) })
	turn := &liveTurn{h: h.harness, ledger: ledger, registration: registered.Registration, grant: registered.Grant, claimed: claimed}
	turn.post(t, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"coordinator-test","version":"1.0.0"}}}`, http.StatusOK)
	turn.post(t, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, http.StatusAccepted)
	return turn, secrets
}

// v8ContextOf returns the request's member path, such as
// "Context.AgentOutput", rendered as a string, or stops the test: the V8
// API lacks it.
func v8ContextOf(t *testing.T, request integration.ActionRequest, path string) string {
	t.Helper()
	value := reflect.ValueOf(request)
	for _, name := range strings.Split(path, ".") {
		value = value.FieldByName(name)
		if !value.IsValid() {
			t.Fatalf("integration.ActionRequest has no member %s (the V8 action context)", path)
		}
	}
	return fmt.Sprint(value.Interface())
}

// LL3: a blocked summary that holds the installation token the Turn cloned
// with is published and logged without it, while the action context keeps
// the written text for redact: false and the stored summary is as written.
func TestTheCoreRedactsTheRepositoryCredentialFromAgentText(t *testing.T) {
	if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(v8BlockedSkeleton)); err != nil {
		t.Fatalf("the Workflow of the test does not parse: %v", err)
	}
	h := newRetryHarness(t, 0)
	h.commitWorkflow(v8BlockedSkeleton)
	var logs bytes.Buffer
	spy := &providerSpy{}
	h.spied(spy, func(config *configurabletarget.Composition) {
		config.Core.Repositories.WorkItems, config.Core.Results = h.items, h.results
		config.Core.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	issue := h.openIssue()
	request := h.bind(issue)
	turn, secrets := launchRedacting(t, h, request)
	if len(secrets) == 0 || secrets[0] == "" {
		t.Fatalf("Prerequisites gave the redaction callback %q, want the clone credential", secrets)
	}
	credential := secrets[0]
	summary := "The clone used " + credential + " and the Issue asks for a decision."
	turn.succeed(t, completestage.ToolName, "declare-blocked", map[string]any{"outcome": "blocked", "summary": summary})
	item := h.end(request, 1, turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})

	if stored := item.Attempts[0].Activations[0].OutcomeSummary; stored != summary {
		t.Errorf("stored summary = %q, want it as written", stored)
	}
	var handoff *integration.ActionRequest
	for _, action := range spy.requests() {
		if action.Value == "A human needs to take over." {
			handoff = &action
		}
	}
	if handoff == nil {
		t.Fatalf("action requests = %+v, want the on_handoff comment", spy.requests())
	}
	if written := v8ContextOf(t, *handoff, "Context.AgentOutput"); written != summary {
		t.Errorf("Context.AgentOutput = %q, want the summary as written", written)
	}
	for _, path := range []string{"Context.RedactedAgentOutput", "Context.RedactedHandoffDetail"} {
		if redacted := v8ContextOf(t, *handoff, path); strings.Contains(redacted, credential) || !strings.Contains(redacted, "asks for a decision.") {
			t.Errorf("%s = %q, want the summary without the clone credential", path, redacted)
		}
	}
	comments := h.developerComments(issue)
	published := false
	for _, body := range comments {
		if strings.Contains(body, credential) {
			t.Errorf("published comment %q holds the clone credential", body)
		}
		published = published || strings.Contains(body, "asks for a decision.")
	}
	if !published {
		t.Errorf("Developer App comments = %q, want the on_handoff comment with the redacted summary", comments)
	}
	if strings.Contains(logs.String(), credential) {
		t.Errorf("the coordinator logged the clone credential:\n%s", logs.String())
	}
}
