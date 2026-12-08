package completestage_test

// Phase-two slice V6 (decision 0062): complete_stage refuses any outcome
// while a human input delivered to the declaring Participant is unassessed.
// The coordinator's Ports.CompleteStage returns the refusal of
// definition.Stage.Declare, definition.ErrHumanInputUnassessed
// (internal/coordinator/definition/v6_test.go), and complete_stage reports
// it as a definite, classified tool failure whose agent-visible message
// tells the agent to assess the delivered input with assess_human_input and
// declare again. The failure record renders the same message again, so an
// identical retry of the operation returns it.

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/mcp"
)

func TestExecuteReportsUnassessedHumanInputAsADefiniteToolFailure(t *testing.T) {
	tool := capability(t)
	ports := &fakePorts{recordError: fmt.Errorf("declare published: %w: A1", definition.ErrHumanInputUnassessed)}
	_, err := tool.Execute(t.Context(), invocation(ports))
	var failure mcp.MutationFailure
	if !errors.As(err, &failure) {
		t.Fatalf("Execute() error = %v, want a classified definite failure", err)
	}
	if errors.Is(err, mcp.ErrToolDependency) || mcp.IsOutcomeUnknown(err) {
		t.Errorf("Execute() error = %v, want neither a dependency failure nor an unknown outcome", err)
	}
	if code := failure.FailureCode(); code == "" || code == "stage_outcome_evidence_missing" {
		t.Errorf("FailureCode() = %q, want its own code, not missing outcome evidence", code)
	}
	message := failure.ToolMessage()
	if !strings.Contains(message, "assess_human_input") {
		t.Errorf("ToolMessage() = %q, want it to name assess_human_input", message)
	}
	renderer, ok := tool.(mcp.FailureRecordRenderer)
	if !ok {
		t.Fatal("complete_stage does not render its failure records")
	}
	if rendered, found := renderer.FailureRecordMessage(failure.Error()); !found || rendered != message {
		t.Errorf("FailureRecordMessage(%q) = %q, %t, want the tool message %q", failure.Error(), rendered, found, message)
	}
}
