package completestage_test

// complete_stage records the whole declaration with the operation that made
// it, and reconciles that operation after a lost execution (phase-two V1
// review fixes C3 and C7; F1a: every mutating tool reconciles).
//
// Expected API of package completestage:
//
//	// Request is one declaration a Turn makes: the reservation ID of its
//	// complete_stage operation (mcp.Invocation.OperationID), the outcome,
//	// and the bounded summary.
//	type Request struct{ OperationID, Outcome, Summary string }
//
//	// Recorded is the declaration recorded on the Turn's activation: the
//	// resolved Declaration with its verified head, the summary, and the
//	// operation that recorded it.
//	type Recorded struct {
//		Declaration          definition.Declaration
//		Summary, OperationID string
//	}
//
//	type Ports interface {
//		// CompleteStage resolves, verifies, and records request on the
//		// Turn's activation, fenced by the Turn's execution authority.
//		CompleteStage(ctx context.Context, request Request, evidence definition.Evidence) (definition.Declaration, error)
//		// Recorded reads the declaration recorded on the Turn's
//		// activation; found is false when it recorded none.
//		Recorded(ctx context.Context) (recorded Recorded, found bool, err error)
//	}
//
// The capability implements mcp.MutationReconciler. Its reconciliation reads
// the coordinator's record through the recovery Ports and never declares:
// FOUND with Execute's result when the operation recorded the declaration;
// DEFINITELY_FAILED when the activation recorded another operation's
// declaration or none (the lost execution's fenced write can no longer
// commit, C2); and no FOUND when the record cannot be read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

const (
	reservationID = "10000000-0000-4000-8000-000000000001"
	otherID       = "10000000-0000-4000-8000-000000000002"
	verifiedHead  = "1111111111111111111111111111111111111111"
)

var published = definition.Declaration{Outcome: "published", Kind: "change_proposal_published", Head: verifiedHead, EndsAttempt: true}

// fakePorts records CompleteStage requests and answers Recorded. A
// CompleteStage fails with recordError when it is set.
type fakePorts struct {
	requests    []completestage.Request
	recordError error
	recorded    completestage.Recorded
	found       bool
	readError   error
	reads       int
}

func (ports *fakePorts) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{Key: execution.Key{AssignmentID: "participant-1", AgentSessionID: "session-1", AgentTurnID: "turn-1", ExecutionEpoch: 1}}
}

func (ports *fakePorts) CompleteStage(_ context.Context, request completestage.Request, _ definition.Evidence) (definition.Declaration, error) {
	ports.requests = append(ports.requests, request)
	if ports.recordError != nil {
		return definition.Declaration{}, ports.recordError
	}
	return published, nil
}

func (ports *fakePorts) Recorded(context.Context) (completestage.Recorded, bool, error) {
	ports.reads++
	return ports.recorded, ports.found, ports.readError
}

func capability(t *testing.T) mcp.Capability {
	t.Helper()
	server, err := fakegithub.New(fakegithub.Config{Owner: "acme", Repository: "widgets", RepositoryID: 9123, DefaultBranch: "main", Files: map[string]string{"README.md": "# widgets\n"},
		Apps:          []fakegithub.App{{Slug: "omnigrex-developer", ID: 101, InstallationID: 501}},
		WebhookSecret: []byte("complete-stage-test-secret"), Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	client, err := githubapi.NewAPIClient(nil, server.URL())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := fakegithub.NewPublisher(server)
	if err != nil {
		t.Fatal(err)
	}
	// Every Role may call complete_stage, whether or not the built-in Role
	// Policy grants it yet (V1 PostgreSQL part grants it).
	builtin := role.BuiltinPolicyCatalog()
	var policies []role.Policy
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		policy.MCPTools = slices.DeleteFunc(slices.Clone(policy.MCPTools), func(tool string) bool { return tool == completestage.ToolName })
		policy.MCPTools = append(policy.MCPTools, completestage.ToolName)
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: client, Credentials: noCredentials{}, Publisher: publisher, Publications: publisher,
		Policies: catalog,
	})
	if err != nil {
		t.Fatal(err)
	}
	// F2e-3b: the GitHub provider supplies complete_stage its evidence, so
	// the tool is the one among the provider's capabilities.
	capabilities, err := githubprovider.Capabilities(provider)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range capabilities {
		if tool.Definition().Name == completestage.ToolName {
			return tool
		}
	}
	t.Fatalf("the GitHub provider's capabilities offer no %s tool", completestage.ToolName)
	return nil
}

type noCredentials struct{}

func (noCredentials) DeveloperCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return "", errors.New("no credential in these tests")
}

func (noCredentials) ReviewerCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return "", errors.New("no credential in these tests")
}

func (noCredentials) ReviewerLogin(context.Context) (string, error) {
	return "", errors.New("no App in these tests")
}

func invocation(ports *fakePorts) mcp.Invocation {
	arguments, _ := json.Marshal(map[string]string{"operation_id": "agent-operation-1", "outcome": "published", "summary": "Added the greeting."})
	return mcp.Invocation{
		Name: completestage.ToolName, Arguments: arguments, Class: mcp.MutationTool, OperationID: reservationID,
		Mutation: mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: "work-item-1"},
		Scope: mcp.ToolScope{
			AgentParticipantID: "participant-1", AgentSessionID: "session-1", AgentTurnID: "turn-1", ExecutionEpoch: 1,
			Context: mcpgithub.Scope{
				WorkflowID: "work-item-1", Role: role.Developer, AgentProfileName: "developer", RoleDisplayName: "Developer",
				Repository: mcpgithub.RepositoryScope{ID: 9123, Owner: "acme", Name: "widgets"},
				Issue:      mcpgithub.IssueScope{ID: 2000001, Number: 1},
				Branch:     "omnigrex/w-1", DefaultBranch: "main", HeadSHA: strings.Repeat("a", 40), TurnCreatedAt: time.Now(),
			},
		},
		Ports: ports,
	}
}

func reservation(call mcp.Invocation) mcp.MutationReservation {
	return mcp.MutationReservation{
		ID: reservationID, OperationID: "agent-operation-1", ToolName: completestage.ToolName,
		Arguments: call.Arguments, Metadata: call.Mutation, State: mcp.MutationUnknown,
		Provenance: mcp.MutationProvenance{AgentTurnID: "turn-1", ExecutionEpoch: 1},
	}
}

// C3: the declaration the coordinator records carries the operation that
// made it and the bounded summary.
func TestExecuteDeclaresWithItsOperationAndSummary(t *testing.T) {
	ports := &fakePorts{}
	result, err := capability(t).Execute(t.Context(), invocation(ports))
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	want := []completestage.Request{{OperationID: reservationID, Outcome: "published", Summary: "Added the greeting."}}
	if !slices.Equal(ports.requests, want) {
		t.Errorf("CompleteStage requests = %+v, want %+v", ports.requests, want)
	}
	var decoded map[string]any
	if err := json.Unmarshal(result, &decoded); err != nil || decoded["outcome"] != "published" || decoded["kind"] != "change_proposal_published" || decoded["ends_attempt"] != true {
		t.Errorf("Execute() result = %s, %v", result, err)
	}
}

func reconciler(t *testing.T) (mcp.Capability, mcp.MutationReconciler) {
	t.Helper()
	tool := capability(t)
	hook, ok := tool.(mcp.MutationReconciler)
	if !ok {
		t.Fatal("complete_stage does not implement mcp.MutationReconciler")
	}
	return tool, hook
}

// C7: an operation whose declaration the activation recorded is FOUND, with
// the result Execute returns for it.
func TestReconcileFindsTheDeclarationItsOperationRecorded(t *testing.T) {
	tool, hook := reconciler(t)
	executed, err := tool.Execute(t.Context(), invocation(&fakePorts{}))
	if err != nil {
		t.Fatal(err)
	}
	ports := &fakePorts{found: true, recorded: completestage.Recorded{Declaration: published, Summary: "Added the greeting.", OperationID: reservationID}}
	call := invocation(ports)
	reconciliation, err := hook.ReconcileMutation(t.Context(), call, reservation(call))
	if err != nil {
		t.Fatalf("ReconcileMutation() error = %v", err)
	}
	if reconciliation.Disposition != mcp.ReconciliationFound || reconciliation.LastError != "" {
		t.Fatalf("ReconcileMutation() = %+v, want FOUND", reconciliation)
	}
	var got, want any
	if json.Unmarshal(reconciliation.Result, &got) != nil || json.Unmarshal(executed, &want) != nil || !jsonEqual(got, want) {
		t.Errorf("reconciled result %s, want Execute's result %s", reconciliation.Result, executed)
	}
	if len(ports.requests) != 0 {
		t.Errorf("reconciliation declared %+v; it may only read", ports.requests)
	}
}

// C7: an operation whose declaration the activation did not record provably
// failed: the activation recorded another operation's declaration, or none,
// and the lost execution's fenced write can no longer commit.
func TestReconcileFailsAnOperationTheActivationDidNotRecord(t *testing.T) {
	_, hook := reconciler(t)
	for name, ports := range map[string]*fakePorts{
		"another operation's declaration": {found: true, recorded: completestage.Recorded{Declaration: published, Summary: "Added the greeting.", OperationID: otherID}},
		"no declaration":                  {},
	} {
		call := invocation(ports)
		reconciliation, err := hook.ReconcileMutation(t.Context(), call, reservation(call))
		if err != nil {
			t.Errorf("%s: ReconcileMutation() error = %v", name, err)
			continue
		}
		if reconciliation.Disposition != mcp.ReconciliationDefinitelyFailed || strings.TrimSpace(reconciliation.LastError) == "" || len(reconciliation.Result) != 0 {
			t.Errorf("%s: ReconcileMutation() = %+v, want DEFINITELY_FAILED with a cause", name, reconciliation)
		}
		if ports.reads == 0 || len(ports.requests) != 0 {
			t.Errorf("%s: reconciliation read %d times and declared %+v; it must read and never declare", name, ports.reads, ports.requests)
		}
	}
}

// C7: a record that cannot be read proves nothing.
func TestReconcileProvesNothingWithoutTheRecord(t *testing.T) {
	_, hook := reconciler(t)
	ports := &fakePorts{readError: errors.New("the repository is unavailable")}
	call := invocation(ports)
	reconciliation, err := hook.ReconcileMutation(t.Context(), call, reservation(call))
	if err == nil && reconciliation.Disposition != mcp.ReconciliationUnresolved {
		t.Errorf("ReconcileMutation() = %+v, want an error or UNRESOLVED", reconciliation)
	}
	if len(ports.requests) != 0 {
		t.Errorf("reconciliation declared %+v", ports.requests)
	}
}

// The longest refusal that Omnigrex writes: an action of the longest name, and
// sizes of the most digits. An agent has to be able to read it.
func TestTheLongestRefusalIsShortEnoughForAnAgent(t *testing.T) {
	record := "stage_output_too_large:" + strings.Repeat("a", 64) + ":999999999:100000000"
	message, known := capability(t).(mcp.FailureRecordRenderer).FailureRecordMessage(record)
	if !known || len(message) > mcp.MaxToolMessageLength {
		t.Errorf("FailureRecordMessage(%q) = %d bytes, %t, want at most %d: %s", record, len(message), known, mcp.MaxToolMessageLength, message)
	}
}

func jsonEqual(got, want any) bool {
	left, _ := json.Marshal(got)
	right, _ := json.Marshal(want)
	return string(left) == string(right)
}

// V1 PostgreSQL part (carried from the V1 memory review): a declaration
// whose record's commit has an unknown outcome may have been recorded. The
// coordinator's Ports.CompleteStage then returns an error that
// mcp.IsOutcomeUnknown reports, and complete_stage keeps it unresolved, which
// the gateway leaves UNKNOWN for reconciliation; it never turns it into the
// definite dependency failure that the gateway records FAILED. A definite
// record failure stays a definite dependency failure.
func TestExecuteKeepsAnUnknownRecordOutcomeUnresolved(t *testing.T) {
	tool := capability(t)
	ports := &fakePorts{recordError: fmt.Errorf("record the declared outcome: %w", mcp.OutcomeUnknown(errors.New("commit: connection lost")))}
	if _, err := tool.Execute(t.Context(), invocation(ports)); !mcp.IsOutcomeUnknown(err) || errors.Is(err, mcp.ErrToolDependency) {
		t.Errorf("Execute() error = %v, want an outcome-unknown error and no definite dependency failure", err)
	}
	ports = &fakePorts{recordError: errors.New("the repository is unavailable")}
	if _, err := tool.Execute(t.Context(), invocation(ports)); !errors.Is(err, mcp.ErrToolDependency) || mcp.IsOutcomeUnknown(err) {
		t.Errorf("Execute() with a definite record failure error = %v, want the definite dependency failure", err)
	}
}
