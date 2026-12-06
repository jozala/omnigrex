// Command fixture serves the real generic MCP gateway with disposable
// authority bound to the in-memory ledger. It advertises the composed legacy
// tool definitions but executes every tool as a recording no-op, so it has no
// GitHub credentials or external mutations.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var errFixtureChannel = errors.New("fixture has no collaboration channel")

type fixture struct {
	mu          sync.Mutex
	invocations []string
	reads       int
}

func (f *fixture) record(invocation mcp.Invocation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invocations = append(f.invocations, string(invocation.Scope.Role)+":"+invocation.Name)
	if invocation.Class == mcp.ReadTool {
		f.reads++
	}
}

// The fixture satisfies the composition's GitHub backend and collaboration
// channel only to obtain the exact tool definitions; recordingTool executes
// every call.
func (*fixture) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, mcp.ErrToolDependency
}

func (*fixture) CollaborationPublisher(mcp.Invocation) collaboration.Publisher { return nil }

func (*fixture) SignCollaborationArguments(mcp.Invocation) (json.RawMessage, error) {
	return nil, errFixtureChannel
}

func (*fixture) CollaborationPublicationFailure(error) error { return errFixtureChannel }

// recordingTool advertises a composed tool's exact definition and records each authorized call.
type recordingTool struct {
	capability mcp.Capability
	fixture    *fixture
}

func (tool recordingTool) Definition() mcp.ToolDefinition { return tool.capability.Definition() }

func (tool recordingTool) BindDefinition(scope mcp.ToolScope) mcp.ToolDefinition {
	if binder, ok := tool.capability.(mcp.DefinitionBinder); ok {
		return binder.BindDefinition(scope)
	}
	return tool.capability.Definition()
}

func (tool recordingTool) AuthorizeCall(invocation mcp.Invocation) error {
	if authorizer, ok := tool.capability.(mcp.CallAuthorizer); ok {
		return authorizer.AuthorizeCall(invocation)
	}
	return nil
}

func (tool recordingTool) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	tool.fixture.record(invocation)
	return json.RawMessage(`{"fixture":"authorized"}`), nil
}

func main() {
	f := &fixture{invocations: []string{}}
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: f, Channel: f})
	if err != nil {
		panic(err)
	}
	capabilities := make([]mcp.Capability, len(composed))
	for index, capability := range composed {
		capabilities[index] = recordingTool{capability: capability, fixture: f}
	}
	random := append(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)...)
	gateway, err := mcp.New(mcp.Config{EndpointURL: "http://127.0.0.1:8844/mcp", Capabilities: capabilities, Random: bytes.NewReader(random)})
	if err != nil {
		panic(err)
	}
	ledgers := memoryledger.New()
	policies := role.BuiltinPolicyCatalog()
	var keys []execution.Key
	for _, id := range []role.ID{role.Developer, role.Reviewer} {
		policy, ok := policies.Lookup(id)
		if !ok {
			panic(fmt.Sprintf("fixture Role Policy %s missing", id))
		}
		key := execution.Key{
			AssignmentID: "fixture-participant-" + string(id), AgentSessionID: "fixture-session-" + string(id),
			AgentTurnID: "fixture-turn-" + string(id), ExecutionEpoch: 1, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
		}
		ledger, err := ledgers.Admit(memoryledger.Turn{Authority: execution.TurnAuthority{Key: key, ControlRevision: 1}})
		if err != nil {
			panic(err)
		}
		keys = append(keys, key)
		scope := mcp.ToolScope{
			RuntimeProfileName: key.RuntimeProfileName, RuntimeProfileVersion: key.RuntimeProfileVersion,
			WorkflowID: "fixture-workflow", Role: id, AgentProfileName: "fixture", RoleDisplayName: string(id),
			Repository: mcp.RepositoryScope{ID: 1, Owner: "fixture", Name: "repository"}, Issue: mcp.IssueScope{ID: 1, Number: 1},
			Branch: "omnigrex/issue-1", DefaultBranch: "main", HeadSHA: "1111111111111111111111111111111111111111",
			TurnCreatedAt: time.Now(),
		}
		if id == role.Reviewer {
			scope.PullRequest = &mcp.PullRequestScope{ID: 2, Number: 2}
		}
		if _, err := gateway.Register(mcp.TokenScope{Ledger: ledger, AllowedTools: policy.MCPTools, ExpiresAt: time.Now().Add(10 * time.Minute), Scope: scope}); err != nil {
			panic(err)
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", gateway)
	mux.HandleFunc("/audit", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		// Every executed read has durable evidence before its result returns.
		recorded := 0
		for _, key := range keys {
			recorded += len(ledgers.Reads(key))
		}
		if recorded != f.reads {
			http.Error(w, "read evidence does not match executed reads", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(f.invocations)
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, _ *http.Request) {
		for _, key := range keys {
			if err := ledgers.CloseAdmission(key); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := ledgers.Revoke(key); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	fmt.Fprintln(os.Stderr, "Pi fixture gateway listening")
	server := &http.Server{Addr: "127.0.0.1:8844", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := server.ListenAndServe(); err != nil {
		panic(err)
	}
}
