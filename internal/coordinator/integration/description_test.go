package integration_test

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// plainWords break a mention visibly.
type plainWords struct{}

func (plainWords) ExplainCause(cause repository.HandoffCause) string {
	return "Stopped: " + string(cause)
}

func (plainWords) Quotable(text string) string { return strings.ReplaceAll(text, "@", "(at)") }

func (plainWords) ShowsOutput(output string) bool { return strings.TrimSpace(output) != "" }

// The description that an action writes holds its text and what of the context
// the action includes, as a comment has them: the output, or without one the
// summary, which a blocked declaration's detail quotes already, and the secrets
// only when the action says so (M6-Q20, LL3, UI-Q37).
func TestTheDescriptionOfAnActionHoldsWhatItIncludes(t *testing.T) {
	context := integration.ActionContext{
		HandoffCause: repository.HandoffBlocked, HandoffDetail: "No key: s3cret.", RedactedHandoffDetail: "No key: [REDACTED].",
		AgentOutput: "Planned with s3cret.", RedactedAgentOutput: "Planned with [REDACTED].", Output: "# Plan\n\ns3cret\n", RedactedOutput: "# Plan\n\n[REDACTED]\n",
	}
	for name, test := range map[string]struct {
		change func(request *integration.ActionRequest)
		want   string
	}{
		"nothing":  {func(*integration.ActionRequest) {}, ""},
		"its text": {func(request *integration.ActionRequest) { request.Value = " Follow up. " }, "Follow up."},
		"the output after its text": {func(request *integration.ActionRequest) {
			request.Value, request.IncludeAgentOutput = "Follow up.", true
		}, "Follow up.\n\n# Plan\n\n[REDACTED]"},
		"the output with its secrets": {func(request *integration.ActionRequest) {
			request.IncludeAgentOutput, request.Unredacted = true, true
		}, "# Plan\n\ns3cret"},
		"the summary without an output": {func(request *integration.ActionRequest) {
			request.IncludeAgentOutput, request.Context.RedactedOutput = true, "\n"
		}, "The agent reported:\n\n> Planned with [REDACTED]."},
		"the cause with its detail": {func(request *integration.ActionRequest) {
			request.IncludeHandoffCause, request.Context.RedactedHandoffDetail = true, "First.\nSecond."
		}, "Stopped: BLOCKED\n\n> First.\n> Second."},
		"a summary that the detail holds": {func(request *integration.ActionRequest) {
			request.IncludeHandoffCause, request.IncludeAgentOutput = true, true
			request.Context.RedactedOutput, request.Context.RedactedHandoffDetail = "", request.Context.RedactedAgentOutput
		}, "Stopped: BLOCKED\n\n> Planned with [REDACTED]."},
		"mentions, which only an output keeps": {func(request *integration.ActionRequest) {
			request.Value, request.IncludeHandoffCause, request.IncludeAgentOutput = "For @alice.", true, true
			request.Context.RedactedHandoffDetail, request.Context.RedactedOutput = "Ask @alice.", "Plan of @alice."
		}, "For @alice.\n\nStopped: BLOCKED\n\n> Ask (at)alice.\n\nPlan of @alice."},
		"mentions of a summary": {func(request *integration.ActionRequest) {
			request.IncludeAgentOutput, request.Context.RedactedOutput, request.Context.RedactedAgentOutput = true, "", "Ask @alice."
		}, "The agent reported:\n\n> Ask (at)alice."},
		"no cause outside a Human Handoff": {func(request *integration.ActionRequest) {
			request.Value, request.IncludeHandoffCause, request.Context.HandoffCause = "Follow up.", true, ""
		}, "Follow up."},
	} {
		request := integration.ActionRequest{Context: context}
		test.change(&request)
		if got := request.Description(plainWords{}); got != test.want {
			t.Errorf("%s: Description() = %q, want %q", name, got, test.want)
		}
	}
}
