package main

// Phase-two V1 PostgreSQL part: the built-in Role Policy is the current Role
// Policy of the configurable coordinator, and the production composition
// serves every tool it grants: a Turn is never granted a tool that no
// composed capability serves, and complete_stage, through which every Turn
// declares its Stage outcome (Q5), is served.
//
// The composition root serves githubprovider.Capabilities, the MCP tool set
// over the GitHub capability provider that the Pi gates compose too: every
// capability the MCP gateway of the composition serves, including
// complete_stage.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/telemetry"
)

func TestProductionToolsServeEveryToolTheBuiltinRolePolicyGrants(t *testing.T) {
	policies := role.BuiltinPolicyCatalog()
	var served []string
	for _, capability := range productionTools(t, policies) {
		served = append(served, capability.Definition().Name)
	}
	if !slices.Contains(served, "complete_stage") {
		t.Errorf("production tools %v do not serve complete_stage", served)
	}
	for _, id := range policies.Roles() {
		policy, _ := policies.Lookup(id)
		for _, tool := range policy.MCPTools {
			if !slices.Contains(served, tool) {
				t.Errorf("the built-in Role Policy grants %s the tool %s, which no production capability serves", id, tool)
			}
		}
	}
}

// V1 PostgreSQL part, review fix round 1 (T5): the closed MCP tool
// vocabulary of telemetry and of agent events names every tool the
// production composition serves, complete_stage included, so no production
// tool call is discarded from metrics or normalized agent events.
// internal/mcp's TestTelemetryToolVocabularyMatchesCatalog checks the
// gateway fixtures' catalog; this checks the production one.
func TestTheToolVocabularyNamesEveryProductionTool(t *testing.T) {
	for _, capability := range productionTools(t, role.BuiltinPolicyCatalog()) {
		name := capability.Definition().Name
		if !telemetry.KnownMCPToolName(name) {
			t.Errorf("the telemetry tool vocabulary does not name the production tool %s", name)
		}
		if !agentevent.KnownMCPToolName(name) {
			t.Errorf("the agent event tool vocabulary does not name the production tool %s", name)
		}
	}
}

// productionTools composes the production MCP tool set over a GitHub
// capability provider of a fake GitHub with policies.
func productionTools(t *testing.T, policies role.PolicyCatalog) []mcp.Capability {
	t.Helper()
	server, err := fakegithub.New(fakegithub.Config{
		Owner: "acme", Repository: "widgets", RepositoryID: 9123, DefaultBranch: "main", Files: map[string]string{"README.md": "# widgets\n"},
		Apps:          []fakegithub.App{{Slug: "omnigrex-developer", ID: 101, InstallationID: 501}},
		WebhookSecret: []byte("production-tools-test-secret"), Now: time.Now,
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
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: client, Credentials: unusedCredentials{}, Publisher: publisher, Publications: publisher,
		Policies: policies, RoleCatalog: role.BuiltinCatalog(),
	})
	if err != nil {
		t.Fatal(err)
	}
	capabilities, err := githubprovider.Capabilities(provider)
	if err != nil {
		t.Fatalf("githubprovider.Capabilities() error = %v", err)
	}
	return capabilities
}

type unusedCredentials struct{}

func (unusedCredentials) DeveloperCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return "", errors.New("no credential in this test")
}

func (unusedCredentials) ReviewerCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return "", errors.New("no credential in this test")
}

func (unusedCredentials) ReviewerLogin(context.Context) (string, error) {
	return "", errors.New("no App in this test")
}
