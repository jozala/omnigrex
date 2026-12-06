package clarification_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// clarificationContext is a capability context that carries only a
// clarification Scope.
type clarificationContext struct{ scope clarification.Scope }

func (context clarificationContext) CloneCapabilityContext() mcp.CapabilityContext { return context }

func (context clarificationContext) ClarificationScope() clarification.Scope { return context.scope }

// recordingCollaborationPorts counts every collaboration port call.
type recordingCollaborationPorts struct{ calls int }

func (*recordingCollaborationPorts) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{}
}

func (ports *recordingCollaborationPorts) GetCollaborationRecord(context.Context, string, string, string, string, int, int) (collaboration.RecordPage, error) {
	ports.calls++
	return collaboration.RecordPage{}, nil
}

func (ports *recordingCollaborationPorts) GetPlanningRejectionRecord(context.Context, string, string, string, string, int, int) (collaboration.RecordPage, error) {
	ports.calls++
	return collaboration.RecordPage{}, nil
}

func (ports *recordingCollaborationPorts) RequestClarification(context.Context, string, []collaboration.Question, func(collaboration.Round) error) (collaboration.Round, error) {
	ports.calls++
	return collaboration.Round{}, errors.New("unexpected request")
}

func (ports *recordingCollaborationPorts) ConfirmClarificationPublication(context.Context, string, string, collaboration.Source) error {
	ports.calls++
	return nil
}

// unusedChannel is never reached: scope resolution precedes every channel use.
type unusedChannel struct{ clarification.Channel }

// The clarification group never reads or writes collaboration state without
// the Workflow owner and question revision of a clarification Scope. A
// capability context without one, or with an empty owner or revision, is
// rejected closed before any port or channel is used.
func TestClarificationGroupRejectsContextWithoutClarificationScope(t *testing.T) {
	capabilities, err := clarification.Capabilities(clarification.Config{Channel: unusedChannel{}})
	if err != nil {
		t.Fatal(err)
	}
	valid := clarification.Scope{WorkflowID: "workflow-1", HeadSHA: "0123456789abcdef0123456789abcdef01234567"}
	for _, test := range []struct {
		name    string
		context mcp.CapabilityContext
	}{
		{name: "no capability context"},
		{name: "GitHub-only context", context: mcpgithub.Scope{WorkflowID: "workflow-1", HeadSHA: valid.HeadSHA}},
		{name: "empty Workflow owner", context: clarificationContext{clarification.Scope{HeadSHA: valid.HeadSHA}}},
		{name: "empty question revision", context: clarificationContext{clarification.Scope{WorkflowID: valid.WorkflowID}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ports := &recordingCollaborationPorts{}
			scope := mcp.ToolScope{AgentParticipantID: "assignment-1", AgentSessionID: "session-1", AgentTurnID: "turn-1", ExecutionEpoch: 1, Context: test.context}
			read := mcp.Invocation{Name: mcp.ToolGetCollaborationRecord, Class: mcp.ReadTool, Scope: scope, Ports: ports,
				Arguments: json.RawMessage(`{"collection":"human_input","index":1,"offset":0}`)}
			if _, err := capabilities[mcp.ToolGetCollaborationRecord].Execute(context.Background(), read); !errors.Is(err, mcp.ErrToolNotAuthorized) {
				t.Fatalf("get_collaboration_record error = %v", err)
			}
			for _, name := range []string{mcp.ToolRequestClarification, mcp.ToolAssessHumanInput, mcp.ToolResolveClarification} {
				invocation := mcp.Invocation{Name: name, Class: mcp.MutationTool, Scope: scope, Ports: ports, OperationID: "op-1",
					Arguments: json.RawMessage(`{"operation_id":"op-1","questions":[]}`)}
				capability := capabilities[name]
				if _, err := capability.(mcp.MutationPlanner).PlanMutation(context.Background(), invocation); !errors.Is(err, mcp.ErrToolNotAuthorized) {
					t.Fatalf("%s PlanMutation error = %v", name, err)
				}
				source := mcp.MutationReservation{ID: "op-1", ToolName: name, OperationID: "op-1", State: mcp.MutationSucceeded}
				if err := capability.(mcp.MutationReplayRestorer).RestoreMutationReplay(context.Background(), invocation, source); !errors.Is(err, mcp.ErrToolNotAuthorized) {
					t.Fatalf("%s RestoreMutationReplay error = %v", name, err)
				}
			}
			request := mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: scope, Ports: ports, OperationID: "op-1",
				Arguments: json.RawMessage(`{"operation_id":"op-1","questions":[]}`)}
			if _, err := capabilities[mcp.ToolRequestClarification].Execute(context.Background(), request); !errors.Is(err, mcp.ErrToolNotAuthorized) {
				t.Fatalf("request_clarification Execute error = %v", err)
			}
			if ports.calls != 0 {
				t.Fatalf("collaboration ports reached %d times", ports.calls)
			}
		})
	}
	ports := &recordingCollaborationPorts{}
	read := mcp.Invocation{Name: mcp.ToolGetCollaborationRecord, Class: mcp.ReadTool, Ports: ports,
		Scope:     mcp.ToolScope{AgentParticipantID: "assignment-1", AgentTurnID: "turn-1", Context: clarificationContext{valid}},
		Arguments: json.RawMessage(`{"collection":"human_input","index":1,"offset":0}`)}
	if _, err := capabilities[mcp.ToolGetCollaborationRecord].Execute(context.Background(), read); err != nil || ports.calls != 1 {
		t.Fatalf("valid clarification Scope: error = %v, port calls = %d", err, ports.calls)
	}
}
