package scriptedagent_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/workspace"
)

// stubPublisher publishes every publication at its head, or fails with err.
type stubPublisher struct {
	head string
	err  error
}

func (publisher stubPublisher) Publish(context.Context, workspace.Publication) (workspace.PublicationResult, error) {
	return workspace.PublicationResult{Head: publisher.head, Changed: true}, publisher.err
}

func TestCapturesSealTheWorkspaceCommitThatPublicationsMove(t *testing.T) {
	ctx := context.Background()
	runtime, err := scriptedagent.New().Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(stubGateway), Intents: func(scriptedagent.Turn, scriptedagent.Intent) ([]scriptedagent.ToolCall, error) { return nil, nil },
		Profile: func(execution.Key) (string, error) { return "developer", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	checkout, published := strings.Repeat("a", 40), strings.Repeat("b", 40)
	key := execution.Key{AssignmentID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 1}
	fence := func(ctx context.Context, action func(context.Context) error) error { return action(ctx) }
	ref, err := runtime.Prepare(ctx, workspace.Preparation{Key: key, Checkout: workspace.Checkout{AssignmentID: "participant", Revision: strings.ToUpper(checkout), ExecutionEpoch: 1, Fence: fence}})
	if err != nil || ref.Seed != checkout {
		t.Fatalf("Prepare() = (%+v, %v), want the checkout revision as seed", ref, err)
	}
	equal := func(capture execution.CaptureRef, revision string) bool {
		t.Helper()
		same, err := runtime.CaptureTreesEqual(ctx, capture, workspace.PublicationObservation{Revision: revision})
		if err != nil {
			t.Fatalf("CaptureTreesEqual() error = %v", err)
		}
		return same
	}

	before, err := runtime.Capture(ctx, execution.CaptureRequest{Workspace: ref, OperationID: "before", Purpose: execution.TerminalCapture})
	if err != nil {
		t.Fatal(err)
	}
	failed := runtime.Publishing(stubPublisher{head: strings.Repeat("f", 40), err: errors.New("push rejected")})
	if _, err := failed.Publish(ctx, workspace.Publication{Capture: execution.CaptureRequest{Workspace: ref}}); err == nil {
		t.Fatal("a failed publication succeeded")
	}
	if _, err := runtime.Publishing(stubPublisher{head: published}).Publish(ctx, workspace.Publication{Capture: execution.CaptureRequest{Workspace: ref}}); err != nil {
		t.Fatal(err)
	}
	after, err := runtime.Capture(ctx, execution.CaptureRequest{Workspace: ref, OperationID: "after", Purpose: execution.TerminalCapture})
	if err != nil {
		t.Fatal(err)
	}
	if !equal(before, checkout) || equal(before, published) {
		t.Error("the capture before publishing does not seal the checkout revision")
	}
	if !equal(after, published) || equal(after, checkout) {
		t.Error("the capture after publishing does not seal the published head")
	}
	if _, err := runtime.CaptureTreesEqual(ctx, execution.CaptureRef{Request: execution.CaptureRequest{OperationID: "unknown"}}, workspace.PublicationObservation{Revision: checkout}); err == nil {
		t.Error("CaptureTreesEqual() of an unknown capture succeeded")
	}
}
