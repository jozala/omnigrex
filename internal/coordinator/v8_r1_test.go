package coordinator_test

// V8 fix round 1 (correctness nit 2, orchestrator decision): the Turn's MCP
// bearer token, which the agent holds in its authorization header, is one of
// the Turn's secrets the core leaves out of the redacted agent text (LL3).

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestTheCoreRedactsTheTurnsBearerTokenFromAgentText(t *testing.T) {
	if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(v8BlockedSkeleton)); err != nil {
		t.Fatalf("the Workflow of the test does not parse: %v", err)
	}
	h := newRetryHarness(t, 0)
	h.commitWorkflow(v8BlockedSkeleton)
	spy := &providerSpy{}
	h.spied(spy, func(config *configurabletarget.Composition) {
		config.Core.Repositories.WorkItems, config.Core.Results = h.items, h.results
	})
	issue := h.openIssue()
	request := h.bind(issue)
	turn, _ := launchRedacting(t, h, request)
	headers := turn.registration.Server.Headers
	if len(headers) == 0 {
		t.Fatal("the Turn's registration has no authorization header")
	}
	bearer := strings.TrimSpace(strings.TrimPrefix(headers[0].Value, "Bearer "))
	if len(bearer) < 16 {
		t.Fatalf("the Turn's bearer token %q is too short to tell apart", bearer)
	}
	summary := "The gateway accepted the token " + bearer + " and the Issue asks for a decision."
	turn.succeed(t, completestage.ToolName, "declare-blocked", map[string]any{"outcome": "blocked", "summary": summary})
	item := h.end(request, 1, turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})

	if stored := item.Attempts[0].Activations[0].OutcomeSummary; stored != summary {
		t.Errorf("stored summary = %q, want it as written", stored)
	}
	for _, action := range spy.requests() {
		if action.Value != "A human needs to take over." {
			continue
		}
		if redacted := v8ContextOf(t, action, "Context.RedactedAgentOutput"); strings.Contains(redacted, bearer) || !strings.Contains(redacted, "asks for a decision.") {
			t.Errorf("Context.RedactedAgentOutput = %q, want the summary without the Turn's bearer token", redacted)
		}
	}
	published := false
	for _, body := range h.developerComments(issue) {
		if strings.Contains(body, bearer) {
			t.Errorf("published comment %q holds the Turn's bearer token", body)
		}
		published = published || strings.Contains(body, "asks for a decision.")
	}
	if !published {
		t.Error("no Developer App comment publishes the redacted blocked summary")
	}
}
