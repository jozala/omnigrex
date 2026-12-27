// Command fixture serves the real generic MCP gateway with disposable
// authority bound to the in-memory ledger. It advertises the platform GitHub,
// clarification, and Work Item tool definitions, plus a stand-in for every other tool
// that a fixture Role's policy grants, but executes every tool as a recording
// no-op, so it has no GitHub credentials or external mutations. Only
// complete_stage runs as in production, and is refused as while human input waits.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

type fixture struct {
	mu          sync.Mutex
	invocations []string
	reads       int
}

func (f *fixture) record(invocation mcp.Invocation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invocations = append(f.invocations, string(mcpgithub.TurnScopeOf(invocation.Scope).Role)+":"+invocation.Name)
	if invocation.Class == mcp.ReadTool {
		f.reads++
	}
}

// The GitHub provider is composed only to obtain the exact tool definitions;
// recordingTool executes every call, so these dependencies are never used.
type (
	unusedGitHub      struct{ mcpgithub.GitHubAPI }
	unusedCredentials struct {
		mcpgithub.RepositoryCredentials
	}
	unusedPublisher    struct{ mcpgithub.WorkspacePublisher }
	unusedPublications struct {
		mcpgithub.PublicationReconciler
	}
)

// turnContext is the capability context of one fixture Turn.
type turnContext struct{ github mcpgithub.Scope }

func (context turnContext) CloneCapabilityContext() mcp.CapabilityContext {
	return turnContext{github: context.github.Clone()}
}

func (context turnContext) GitHubScope() mcpgithub.Scope { return context.github.Clone() }

func (context turnContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.github.WorkflowID, HeadSHA: context.github.HeadSHA}
}

// stageProvider is the Provider of complete_stage. The refused declaration
// observes no Change Proposal.
type stageProvider struct{ *mcpgithub.Provider }

func (stageProvider) WorkItem(scope mcp.ToolScope) string {
	return mcpgithub.TurnScopeOf(scope).WorkflowID
}

func (stageProvider) ObserveChangeProposal(context.Context, mcp.Invocation) (definition.ChangeProposalEvidence, error) {
	return definition.ChangeProposalEvidence{}, mcp.ErrToolDependency
}

// turnPorts refuses each declaration of its Turn, as the coordinator does while
// human input for the Turn waits.
type turnPorts struct{ authority execution.TurnAuthority }

func (ports turnPorts) Authority() execution.TurnAuthority { return ports.authority }

func (turnPorts) CompleteStage(context.Context, completestage.Request, definition.Evidence) (definition.Declaration, error) {
	return definition.Declaration{}, definition.ErrHumanInputPending
}

func (turnPorts) Recorded(context.Context) (completestage.Recorded, bool, error) {
	return completestage.Recorded{}, false, nil
}

// standInTool advertises a granted tool that no platform capability defines.
type standInTool struct{ name string }

func (tool standInTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: tool.name, Description: "Fixture stand-in for a granted tool.", Class: mcp.MutationTool,
		InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema()}, "operation_id"),
	}
}

func (standInTool) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, mcp.ErrToolDependency
}

// capabilities composes the platform tools and stands in for every other tool
// that the fixture Roles' policies grant.
func capabilities(provider *mcpgithub.Provider, policies []role.Policy) ([]mcp.Capability, error) {
	platform, err := clarification.Capabilities(clarification.Config{Channel: provider})
	if err != nil {
		return nil, err
	}
	workItem, err := workitem.Capabilities(provider)
	if err != nil {
		return nil, err
	}
	for _, capability := range append(provider.Capabilities(), workItem...) {
		platform[capability.Definition().Name] = capability
	}
	var composed []mcp.Capability
	advertised := map[string]bool{}
	for _, policy := range policies {
		for _, name := range policy.MCPTools {
			if advertised[name] {
				continue
			}
			advertised[name] = true
			capability, ok := platform[name]
			if !ok {
				capability = standInTool{name: name}
			}
			composed = append(composed, capability)
		}
	}
	return composed, nil
}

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
	catalog := role.BuiltinPolicyCatalog()
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: unusedGitHub{}, Credentials: unusedCredentials{}, Publisher: unusedPublisher{},
		Publications: unusedPublications{}, Policies: catalog,
	})
	if err != nil {
		panic(err)
	}
	roles := []role.ID{role.Developer, role.Reviewer}
	policies := make([]role.Policy, 0, len(roles))
	for _, id := range roles {
		policy, ok := catalog.Lookup(id)
		if !ok {
			panic(fmt.Sprintf("fixture Role Policy %s missing", id))
		}
		policies = append(policies, policy)
	}
	composed, err := capabilities(provider, policies)
	if err != nil {
		panic(err)
	}
	completeStage, err := completestage.New(stageProvider{provider})
	if err != nil {
		panic(err)
	}
	capabilities := make([]mcp.Capability, len(composed))
	for index, capability := range composed {
		if capability.Definition().Name == completestage.ToolName {
			capabilities[index] = completeStage
			continue
		}
		capabilities[index] = recordingTool{capability: capability, fixture: f}
	}
	random := append(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)...)
	gateway, err := mcp.New(mcp.Config{EndpointURL: "http://127.0.0.1:8844/mcp", Capabilities: capabilities, Random: bytes.NewReader(random)})
	if err != nil {
		panic(err)
	}
	ledgers := memoryledger.New()
	var keys []execution.Key
	for index, id := range roles {
		policy := policies[index]
		key := execution.Key{
			AssignmentID: "fixture-participant-" + string(id), AgentSessionID: "fixture-session-" + string(id),
			AgentTurnID: "fixture-turn-" + string(id), ExecutionEpoch: 1, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
		}
		authority := execution.TurnAuthority{Key: key, ControlRevision: 1}
		ledger, err := ledgers.Admit(memoryledger.Turn{Authority: authority})
		if err != nil {
			panic(err)
		}
		keys = append(keys, key)
		scope := mcpgithub.Scope{
			WorkflowID: "fixture-workflow", Role: id, AgentProfileName: "fixture", RoleDisplayName: string(id),
			Repository: mcpgithub.RepositoryScope{ID: 1, Owner: "fixture", Name: "repository"}, Issue: mcpgithub.IssueScope{ID: 1, Number: 1},
			Branch: "omnigrex/w-1", DefaultBranch: "main", HeadSHA: "1111111111111111111111111111111111111111",
			TurnCreatedAt: time.Now(),
		}
		if id == role.Reviewer {
			scope.PullRequest = &mcpgithub.PullRequestScope{ID: 2, Number: 2}
		}
		if _, err := gateway.Register(mcp.TokenScope{Ledger: ledger, AllowedTools: policy.MCPTools, ExpiresAt: time.Now().Add(10 * time.Minute), Ports: turnPorts{authority},
			Correlation: mcp.Correlation{
				Owner:  mcp.Label{Key: "workflow_id", Value: scope.WorkflowID},
				Labels: []mcp.Label{{Key: "role", Value: string(id)}, {Key: "stage", Value: ""}},
			}, Context: turnContext{github: scope}}); err != nil {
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
