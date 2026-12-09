package completestage_test

// Phase-two slice V6 review fix round 1 (C2(a), C2(c)): complete_stage
// reports the two new refusals of definition.Stage.Declare
// (internal/coordinator/definition/v6_r1_test.go) as definite, classified
// tool failures, each with its own code:
//
//	definition.ErrHumanInputPending   -> stage_human_input_pending
//	definition.ErrHumanInputUncertain -> stage_human_input_uncertain
//
// The pending message tells the agent that human input arrived during its
// Turn and that it yields to it by declaring the Stage's needs_human_input
// outcome, which continues the activation at once with the input
// delivered. The uncertain message tells it to resolve its uncertainty:
// ask with request_clarification and wait, or assess the input again with
// assess_human_input. The failure record renders the same message again.

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/mcp"
)

func TestExecuteReportsPendingAndUncertainHumanInputAsDefiniteToolFailures(t *testing.T) {
	for _, tc := range []struct {
		cause     error
		code      string
		mentions  []string
		reference string
	}{
		{definition.ErrHumanInputPending, "stage_human_input_pending", []string{"needs_human_input"}, "A2"},
		{definition.ErrHumanInputUncertain, "stage_human_input_uncertain", []string{"request_clarification", "assess_human_input"}, "A1"},
	} {
		tool := capability(t)
		ports := &fakePorts{recordError: fmt.Errorf("declare published: %w: %s", tc.cause, tc.reference)}
		_, err := tool.Execute(t.Context(), invocation(ports))
		var failure mcp.MutationFailure
		if !errors.As(err, &failure) {
			t.Errorf("%s: Execute() error = %v, want a classified definite failure", tc.code, err)
			continue
		}
		if errors.Is(err, mcp.ErrToolDependency) || mcp.IsOutcomeUnknown(err) {
			t.Errorf("%s: Execute() error = %v, want neither a dependency failure nor an unknown outcome", tc.code, err)
		}
		if code := failure.FailureCode(); code != tc.code {
			t.Errorf("FailureCode() = %q, want %q", code, tc.code)
		}
		message := failure.ToolMessage()
		for _, mention := range tc.mentions {
			if !strings.Contains(message, mention) {
				t.Errorf("%s: ToolMessage() = %q, want it to name %s", tc.code, message, mention)
			}
		}
		renderer, ok := tool.(mcp.FailureRecordRenderer)
		if !ok {
			t.Fatal("complete_stage does not render its failure records")
		}
		if rendered, found := renderer.FailureRecordMessage(failure.Error()); !found || rendered != message {
			t.Errorf("%s: FailureRecordMessage(%q) = %q, %t, want the tool message %q", tc.code, failure.Error(), rendered, found, message)
		}
	}
}
