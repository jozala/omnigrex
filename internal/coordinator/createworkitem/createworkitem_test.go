package createworkitem_test

// create_work_item checks a call's key and body before it reaches the
// coordinator, renders a refusal again from its durable record, tells the
// agent to call again after a failure past the reservation, and reconciles
// a lost execution from the coordinator's links (M7-Q6, Q22).

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/createworkitem"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

type fakeProvider struct{}

func (fakeProvider) ValidateInvocation(mcp.Invocation, mcp.ToolDefinition) error { return nil }
func (fakeProvider) WorkItem(mcp.ToolScope) string                               { return "work-item-1" }

// fakePorts answers CreateWorkItem with err, or else the Started Work Item
// of the request, and StartedWorkItem from started, refusing a key of
// changed.
type fakePorts struct {
	err      error
	requests []createworkitem.Request
	started  map[string]createworkitem.Started
	changed  map[string]bool
}

func (ports *fakePorts) CreateWorkItem(_ context.Context, request createworkitem.Request) (createworkitem.Started, error) {
	ports.requests = append(ports.requests, request)
	if ports.err != nil {
		return createworkitem.Started{}, ports.err
	}
	return createworkitem.Started{Key: request.Key, Workflow: request.Workflow, WorkItem: "Issue #2"}, nil
}

func (*fakePorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (ports *fakePorts) StartedWorkItem(_ context.Context, request createworkitem.Request) (createworkitem.Started, bool, error) {
	if ports.changed[request.Key] {
		return createworkitem.Started{}, false, createworkitem.Refusal{Reason: "the key `" + request.Key + "` already names other content"}
	}
	started, found := ports.started[request.Key]
	return started, found, nil
}

func capability(t *testing.T) mcp.Capability {
	t.Helper()
	tool, err := createworkitem.New(fakeProvider{})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func invocation(t *testing.T, ports *fakePorts, arguments map[string]any) mcp.Invocation {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	return mcp.Invocation{
		Name: createworkitem.ToolName, Arguments: encoded, Class: mcp.MutationTool, OperationID: "operation-1", Ports: ports,
		Mutation: mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: "work-item-1"},
	}
}

func arguments(key, body string) map[string]any {
	return map[string]any{"operation_id": "operation-1", "key": key, "workflow": "slice", "title": "S1: Slice\u0007 one ", "body": body, "labels": []string{"slice-work"}}
}

func TestExecuteStripsControlCharactersAndReportsTheStartedWorkItem(t *testing.T) {
	ports := &fakePorts{}
	result, err := capability(t).Execute(t.Context(), invocation(t, ports, arguments("S1", "Line one\r\n\tLine two\u0000")))
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if want := `{"key":"S1","workflow":"slice","work_item":"Issue #2"}`; string(result) != want {
		t.Errorf("Execute() = %s, want %s", result, want)
	}
	if request := ports.requests[0]; request.Title != "S1: Slice one" || request.Body != "Line one\n\tLine two" {
		t.Errorf("the request's title and body = %q, %q, want them without control characters but line feeds and tabs", request.Title, request.Body)
	}
}

func TestExecuteRejectsAKeyOutsideItsPattern(t *testing.T) {
	for _, key := range []string{"-S1", "S 1", "S1/2", "Ś1", strings.Repeat("k", 65)} {
		ports := &fakePorts{}
		if _, err := capability(t).Execute(t.Context(), invocation(t, ports, arguments(key, "Body."))); !errors.Is(err, mcp.ErrInvalidInvocation) {
			t.Errorf("Execute() with the key %q error = %v, want ErrInvalidInvocation", key, err)
		}
		if len(ports.requests) != 0 {
			t.Errorf("Execute() with the key %q reached the coordinator", key)
		}
	}
}

// replayed returns the message that an identical retry renders from the
// durable record of err.
func replayed(t *testing.T, tool mcp.Capability, err error) string {
	t.Helper()
	message, known := tool.(mcp.FailureRecordRenderer).FailureRecordMessage(err.Error())
	if !known {
		t.Fatalf("FailureRecordMessage(%q) is unknown", err.Error())
	}
	return message
}

func TestExecuteRefusesALongBodyBeforeTheCoordinator(t *testing.T) {
	ports := &fakePorts{}
	tool := capability(t)
	_, err := tool.Execute(t.Context(), invocation(t, ports, arguments("S1", strings.Repeat("a", createworkitem.MaxBodyLength+1))))
	var failure mcp.MutationFailure
	if !errors.As(err, &failure) || !strings.Contains(failure.ToolMessage(), "bytes") {
		t.Fatalf("Execute() error = %v, want a refusal that names the limit in bytes", err)
	}
	if len(ports.requests) != 0 {
		t.Error("a body over the limit reached the coordinator")
	}
	if message := replayed(t, tool, err); message != failure.ToolMessage() {
		t.Errorf("the replayed message = %q, want %q", message, failure.ToolMessage())
	}
}

func TestExecuteClassifiesTheCoordinatorsFailures(t *testing.T) {
	tool := capability(t)
	refused := createworkitem.Refusal{Reason: "the label omnigrex:run is one that Omnigrex owns"}
	_, err := tool.Execute(t.Context(), invocation(t, &fakePorts{err: refused}, arguments("S1", "Body.")))
	var failure mcp.MutationFailure
	if !errors.As(err, &failure) || !strings.Contains(failure.ToolMessage(), refused.Reason) || replayed(t, tool, err) != failure.ToolMessage() {
		t.Errorf("Execute() of a refusal error = %v, want the refusal with its reason, rendered again from its record", err)
	}
	_, err = tool.Execute(t.Context(), invocation(t, &fakePorts{err: errors.New("GitHub answered 502")}, arguments("S1", "Body.")))
	if !errors.As(err, &failure) || strings.Contains(err.Error(), "502") || !strings.Contains(failure.ToolMessage(), "same key") || replayed(t, tool, err) != failure.ToolMessage() {
		t.Errorf("Execute() of a failure error = %v, want the fixed message that tells the agent to call again with the same key", err)
	}
	_, err = tool.Execute(t.Context(), invocation(t, &fakePorts{err: context.Canceled}, arguments("S1", "Body.")))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Execute() of a cancelled call error = %v, want the cancellation, which leaves the call unresolved", err)
	}
}

// I1, N1, and integrity nit 2 of S1 fix round 1: a reconciled call is FOUND
// only for a bound Started Work Item of its content; a key that names other
// content reconciles as the refusal, and any other key, such as one whose
// Issue was created and linked but whose Work Item was never bound, as the
// unavailable call that tells the agent to call again with the same key.
func TestReconcileMutationReadsTheCoordinatorsLinks(t *testing.T) {
	tool := capability(t)
	reconciler := tool.(mcp.MutationReconciler)
	ports := &fakePorts{
		started: map[string]createworkitem.Started{"S1": {Key: "S1", Workflow: "slice", WorkItem: "Issue #2"}},
		changed: map[string]bool{"S3": true},
	}
	call := invocation(t, ports, arguments("S1", "Body."))
	reservation := mcp.MutationReservation{ID: call.OperationID, Metadata: call.Mutation}
	reconciled, err := reconciler.ReconcileMutation(t.Context(), call, reservation)
	if err != nil || reconciled.Disposition != mcp.ReconciliationFound || string(reconciled.Result) != `{"key":"S1","workflow":"slice","work_item":"Issue #2"}` {
		t.Errorf("ReconcileMutation() of a bound key = (%+v, %v), want FOUND with the result", reconciled, err)
	}
	reconciled, err = reconciler.ReconcileMutation(t.Context(), invocation(t, ports, arguments("S2", "Body.")), reservation)
	if err != nil || reconciled.Disposition != mcp.ReconciliationDefinitelyFailed {
		t.Fatalf("ReconcileMutation() of a key without a bound Work Item = (%+v, %v), want DEFINITELY_FAILED", reconciled, err)
	}
	if message, known := tool.(mcp.FailureRecordRenderer).FailureRecordMessage(reconciled.LastError); !known || !strings.Contains(message, "same key and content") || !strings.Contains(message, "binds an Issue that it already created by itself") {
		t.Errorf("the reconciled failure renders (%q, %t), want the message to say that Omnigrex binds a created Issue itself and to call again with the same key and content", message, known)
	}
	reconciled, err = reconciler.ReconcileMutation(t.Context(), invocation(t, ports, arguments("S3", "Body.")), reservation)
	if err != nil || reconciled.Disposition != mcp.ReconciliationDefinitelyFailed {
		t.Fatalf("ReconcileMutation() of a key of changed content = (%+v, %v), want DEFINITELY_FAILED", reconciled, err)
	}
	if message, known := tool.(mcp.FailureRecordRenderer).FailureRecordMessage(reconciled.LastError); !known || !strings.Contains(message, "already names other content") {
		t.Errorf("the reconciled refusal renders (%q, %t), want the refusal of changed content", message, known)
	}
}

// N3 of S1 fix round 1: a pending refusal never says that nothing exists or
// that a new key should start the work, and renders again from its record.
func TestPendingRefusalTellsTheAgentToCallAgainWithTheKey(t *testing.T) {
	tool := capability(t)
	pending := createworkitem.Refusal{Reason: "the default branch defines no Workflow `slice`", Pending: true}
	_, err := tool.Execute(t.Context(), invocation(t, &fakePorts{err: pending}, arguments("S1", "Body.")))
	var failure mcp.MutationFailure
	if !errors.As(err, &failure) {
		t.Fatalf("Execute() error = %v, want the pending refusal", err)
	}
	message := failure.ToolMessage()
	if strings.Contains(message, "created no Work Item") || !strings.Contains(message, "same key") || !strings.Contains(message, pending.Reason) {
		t.Errorf("the pending refusal says %q, want the reason and to call again with the same key, never that nothing was created", message)
	}
	if replayed(t, tool, err) != message {
		t.Errorf("the replayed pending refusal = %q, want %q", replayed(t, tool, err), message)
	}
}

// M7 slice S2 (M7-Q40): depends_on reaches the coordinator in the call's
// order without repeats, nil when omitted or empty, and a key outside the
// key pattern is an invalid invocation that reaches nothing.
func TestExecuteDecodesDependsOn(t *testing.T) {
	for name, test := range map[string]struct {
		dependsOn any
		want      []string
	}{
		"omitted":    {nil, nil},
		"empty":      {[]string{}, nil},
		"in order":   {[]string{"S3", "S1"}, []string{"S3", "S1"}},
		"a repeated": {[]string{"S2", "S1", "S2"}, []string{"S2", "S1"}},
	} {
		t.Run(name, func(t *testing.T) {
			ports := &fakePorts{}
			call := arguments("S4", "Body.")
			if test.dependsOn != nil {
				call["depends_on"] = test.dependsOn
			}
			if _, err := capability(t).Execute(t.Context(), invocation(t, ports, call)); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if got := ports.requests[0].DependsOn; !slices.Equal(got, test.want) || (got == nil) != (test.want == nil) {
				t.Errorf("the request's depends_on = %#v, want %#v", got, test.want)
			}
		})
	}
	for _, key := range []string{"", "-S1", "S 1", strings.Repeat("k", 65)} {
		ports := &fakePorts{}
		call := arguments("S4", "Body.")
		call["depends_on"] = []string{"S1", key}
		if _, err := capability(t).Execute(t.Context(), invocation(t, ports, call)); !errors.Is(err, mcp.ErrInvalidInvocation) {
			t.Errorf("Execute() with depends_on %q error = %v, want ErrInvalidInvocation", key, err)
		}
		if len(ports.requests) != 0 {
			t.Errorf("Execute() with depends_on %q reached the coordinator", key)
		}
	}
}
