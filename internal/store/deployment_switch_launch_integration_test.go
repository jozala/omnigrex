//go:build integration

package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/docker"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/pi"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

const switchedDeploymentProfileInstructions = "REPOSITORY_PROFILE_PROVENANCE"

// TestDeploymentSwitchLaunchesPreparedTurnWithCurrentGuidanceAndFrozenInputs
// proves the decision 0002 and 0045 input-lifecycle contract with the real
// legacy preparer and launch materializer. Deployment A prepares the Turn
// (resolving its step-budget fallback and capturing Profile provenance and
// tool-path requests). Deployment B launches it in the same retained Session:
// B's code-owned and operator guidance is composed, A's effective step budget
// and Profile are kept, and B's current allowlist is enforced. A B rejection
// fails closed without recomputing the durable request.
func TestDeploymentSwitchLaunchesPreparedTurnWithCurrentGuidanceAndFrozenInputs(t *testing.T) {
	postgres := startPostgres(t)
	password := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(password, []byte(postgresPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), password, builtinStoreConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pool := openPool(t, postgres.databaseURL(true))
	runtimeProfile, err := profile.NewPiV2("registry.example/omnigrex/pi@sha256:"+strings.Repeat("c", 64), profile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := profile.NewRegistry(runtimeProfile)
	if err != nil {
		t.Fatal(err)
	}
	triggerPreparationWorkflow(t, database, ctx, "60000000-0000-4000-8000-000000009930", "60000000-0000-4000-8000-000000009931")

	// Deployment A prepares the Turn with its step-budget fallback of 3. The
	// Profile does not set max_steps, so the fallback is the effective budget.
	preparerA := agentturn.NewPreparer(agentprofile.NewLoader(switchedDeploymentSource(), role.BuiltinPolicyCatalog(), "GOCACHE"), agentprofile.SingletonSelector{}, registry, database)
	fallbackA, err := stepbudget.Parse("3")
	if err != nil {
		t.Fatal(err)
	}
	preparerA.SetDefaultMaxSteps(fallbackA)
	prepared, err := preparerA.Prepare(ctx, agentturn.Request{
		Lease: claimPreparationJob(t, database, ctx), InstallationCredential: "fixture-installation",
		RepositoryOwner: "acme", RepositoryName: "widgets",
	})
	if err != nil {
		t.Fatalf("deployment A Prepare() error = %v", err)
	}
	turn := prepared.Commit.Turn
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, turn), turn.ControlRevision, "deployment-b", time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	// The Session was bound by an earlier Runtime Process and is retained.
	retained := bindPreparedRuntime(t, database, ctx, lease)
	durable, err := database.GetAgentTurnExecutionContext(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	launchRegistry, err := profile.NewRegistry(prepared.RuntimeProfile)
	if err != nil {
		t.Fatal(err)
	}
	states, err := docker.NewRetainedState(t.TempDir(), "deployment-switch-state", database)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.BindExecutionBackend(ctx, states.Binding()); err != nil {
		t.Fatal(err)
	}
	// Deployment B was started with its own operator guidance files. Nothing
	// composed at preparation can stand in for them.
	operatorB := switchedDeploymentOperator(t, "DEPLOYMENT_B_COMMON_GUIDANCE", "DEPLOYMENT_B_DEVELOPER_GUIDANCE")
	launch := func(launcher *integrationLauncher) (*turnexecution.RuntimeHandle, error) {
		launchCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		return launcher.Launch(launchCtx, integrationLaunchRequest{
			Lease: lease, LeaseDuration: time.Minute, RepositoryURL: "https://github.example/acme/widgets.git",
			DefaultBranchName: "main", DefaultBranchSHA: "default-sha", InitialFeatureBranch: "omnigrex/issue-12",
			RepositoryCredential: "fixture-credential", ProviderCredentialJSON: json.RawMessage(`{"openai":{"type":"api_key","key":"fixture-provider-key"}}`),
		})
	}

	// Deployment B with an allowlist that no longer admits the prepared
	// GOCACHE request fails closed before any Runtime Process or authority.
	rejected := &switchedDeploymentFactory{}
	rejectedGateway := &switchedDeploymentGateway{}
	handle, err := launch(switchedDeploymentLauncher(t, database, launchRegistry, states, rejected, rejectedGateway, operatorB, nil))
	if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
		t.Fatalf("deployment B launch outside its allowlist = (%v, %v), want ErrRuntimeBinding", handle, err)
	}
	if rejected.created || rejectedGateway.registered || len(rejected.transport.frames()) != 0 {
		t.Fatal("deployment B allowlist rejection created a Runtime Process, MCP authority, or agent configuration")
	}
	unchanged, err := database.GetAgentTurnExecutionContext(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unchanged.Turn.TurnConfiguration, durable.Turn.TurnConfiguration) || !bytes.Equal(unchanged.Turn.AgentProfileConfig, durable.Turn.AgentProfileConfig) {
		t.Fatalf("rejected launch rewrote the durable request: %s, want %s", unchanged.Turn.TurnConfiguration, durable.Turn.TurnConfiguration)
	}

	// Deployment B with an allowlist that admits the request launches it.
	accepted := &switchedDeploymentFactory{}
	gateway := &switchedDeploymentGateway{}
	handle, err = launch(switchedDeploymentLauncher(t, database, launchRegistry, states, accepted, gateway, operatorB, []string{"GOCACHE"}))
	if handle != nil {
		t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })
	}
	if errors.Is(err, turnexecution.ErrRuntimeBinding) {
		t.Fatalf("deployment B launch inside its allowlist was rejected: %v", err)
	}
	frames := accepted.transport.frames()
	if !accepted.started || len(frames) == 0 {
		t.Fatalf("deployment B did not configure the agent connection (launch error %v)", err)
	}
	var bootstrap struct {
		StepBudget   *stepbudget.Limit      `json:"stepBudget"`
		Selection    agent.ModelSelection   `json:"selection"`
		Instructions string                 `json:"instructions"`
		MCPTools     []string               `json:"mcpTools"`
		Session      *agent.SessionIdentity `json:"session"`
	}
	if err := json.Unmarshal(frames[0], &bootstrap); err != nil {
		t.Fatalf("Pi bootstrap frame: %v", err)
	}
	if bootstrap.StepBudget == nil || bootstrap.StepBudget.String() != "3" {
		t.Fatalf("launched step budget = %v, want deployment A's prepared budget 3", bootstrap.StepBudget)
	}
	policy, _ := role.BuiltinPolicyCatalog().Lookup(role.Developer)
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	stage, _ := definition.Stage(durable.Turn.Stage)
	if want := operatorB.Compose(policy, agentturn.LegacyStage(stage, durable.Turn.Purpose), switchedDeploymentProfileInstructions); bootstrap.Instructions != want {
		t.Fatalf("launched instructions were not composed from deployment B:\n%s", bootstrap.Instructions)
	}
	for _, text := range []string{"DEPLOYMENT_B_COMMON_GUIDANCE", "DEPLOYMENT_B_DEVELOPER_GUIDANCE", switchedDeploymentProfileInstructions, "Read the repository root `AGENTS.md` explicitly"} {
		if !strings.Contains(bootstrap.Instructions, text) {
			t.Fatalf("launched instructions omit %q", text)
		}
	}
	if bootstrap.Selection.Model != "openai/gpt-5" {
		t.Fatalf("launched model = %q, want the prepared Profile's model", bootstrap.Selection.Model)
	}
	if len(gateway.allowedTools) == 0 || !slices.Equal(bootstrap.MCPTools, gateway.allowedTools) {
		t.Fatalf("launched MCP tools = %v, want the registered grant %v", bootstrap.MCPTools, gateway.allowedTools)
	}
	if bootstrap.Session == nil || bootstrap.Session.AgentSessionID != retained.ID || bootstrap.Session.RuntimeSessionID != retained.RuntimeSessionID {
		t.Fatalf("launched Session = %#v, want the retained Session %s/%s", bootstrap.Session, retained.ID, retained.RuntimeSessionID)
	}
}

func switchedDeploymentLauncher(t *testing.T, database *store.Store, registry profile.Registry, states execution.RetainedState, factory *switchedDeploymentFactory, gateway *switchedDeploymentGateway, operator agentinstructions.Operator, allowlist []string) *integrationLauncher {
	t.Helper()
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	materializer, err := agentturn.NewLegacyLaunchMaterializer(agentturn.LegacyLaunchMaterializerConfig{
		Definition: definition, Policies: role.BuiltinPolicyCatalog(), Operator: operator,
	})
	if err != nil {
		t.Fatal(err)
	}
	return newIntegrationLauncher(t, integrationLaunchConfig{
		Store: database, Registry: registry, Workspace: singleConnectionWorkspace{}, Gateway: gateway, Execution: factory, States: states,
		DeveloperCredentials: &integrationCredentialProvider{credential: "fixture-credential"}, ReviewerCredentials: &integrationCredentialProvider{credential: "fixture-credential"},
		MemoryBytes: 512 << 20, PathEnvironmentAllowlist: allowlist, Materializer: materializer,
		AgentAdapters: map[string]turnexecution.TurnAdapter{"pi-rpc/v2": pi.TurnAdapter{StartupTimeout: 2 * time.Second}},
	})
}

func switchedDeploymentOperator(t *testing.T, common, developer string) agentinstructions.Operator {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "common.md"), []byte(common), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(directory, "roles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "roles", string(role.Developer)+".md"), []byte(developer), 0o600); err != nil {
		t.Fatal(err)
	}
	operator, err := agentinstructions.Load(directory, role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	return operator
}

// switchedDeploymentSource is the repository at the commit deployment A
// prepared from: one Developer Profile and an approved tool-path request.
type switchedDeploymentProfileSource struct{ files map[string][]byte }

func switchedDeploymentSource() switchedDeploymentProfileSource {
	return switchedDeploymentProfileSource{files: map[string][]byte{
		".omnigrex/turn-configuration.yaml": []byte("version: 1\nenvironment-paths:\n  directories:\n    go-cache:\n      lifecycle: assignment\n  environment:\n    - name: GOCACHE\n      directory: go-cache\n"),
		".omnigrex/team/developer.md":       []byte("---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: openai/gpt-5\npermissions:\n  read: allow\n  edit: allow\n  bash: allow\n---\n" + switchedDeploymentProfileInstructions + "\n"),
	}}
}

func (switchedDeploymentProfileSource) ResolveDefaultBranchCommit(context.Context, string, string, string) (string, error) {
	return strings.Repeat("d", 40), nil
}

func (source switchedDeploymentProfileSource) ListRepositoryDirectoryFiles(_ context.Context, _, _, _, directory, _ string) ([]string, error) {
	paths := []string{}
	for path := range source.files {
		if filepath.Dir(path) == directory {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

func (source switchedDeploymentProfileSource) FetchRepositoryFile(_ context.Context, _, _, _, path, _ string) ([]byte, error) {
	return source.files[path], nil
}

type switchedDeploymentGateway struct {
	registered   bool
	allowedTools []string
}

func (gateway *switchedDeploymentGateway) Register(scope legacyworkflow.Scope) (mcp.Registration, error) {
	gateway.registered = true
	gateway.allowedTools = slices.Clone(scope.AllowedTools)
	return mcp.Registration{Server: agent.MCPEndpoint{Name: "omnigrex", URL: "http://127.0.0.1:8844/mcp", Headers: []agent.Header{{
		Name: "Authorization", Value: "Bearer " + strings.Repeat("A", 43),
	}}}}, nil
}
func (*switchedDeploymentGateway) Renew(mcp.Registration, time.Time) bool                { return true }
func (*switchedDeploymentGateway) CloseAndDrain(context.Context, mcp.Registration) error { return nil }
func (*switchedDeploymentGateway) Drain(context.Context, mcp.Registration) error         { return nil }
func (*switchedDeploymentGateway) Revoke(mcp.Registration) bool                          { return true }

// switchedDeploymentFactory records the Pi bootstrap configuration written to
// the Runtime Process. The agent never answers, so Session preparation ends
// after configuration without a model prompt.
type switchedDeploymentFactory struct {
	ledger    execution.Ledger
	key       execution.Key
	created   bool
	started   bool
	transport switchedDeploymentTransport
}

func (*switchedDeploymentFactory) CheckRequirements([]execution.Requirement) error { return nil }

func (factory *switchedDeploymentFactory) New(request execution.Request, ledger execution.Ledger) (execution.Engine, error) {
	factory.ledger, factory.key = ledger, request.Key
	return factory, nil
}

func (factory *switchedDeploymentFactory) Create(ctx context.Context, request execution.Request, _ io.Writer) (execution.Process, error) {
	if _, _, err := factory.ledger.ReserveExecution(ctx, request.Key, strings.Repeat("a", 64)); err != nil {
		return nil, err
	}
	if err := factory.ledger.BeginExecutionPhase(ctx, request.Key, execution.Main); err != nil {
		return nil, err
	}
	if err := factory.ledger.BindExecution(ctx, request.Key, "deployment-switch-main"); err != nil {
		return nil, err
	}
	factory.created = true
	return factory, nil
}
func (factory *switchedDeploymentFactory) Start(context.Context) error {
	factory.started = true
	return nil
}
func (factory *switchedDeploymentFactory) Transport() io.ReadWriteCloser { return &factory.transport }
func (*switchedDeploymentFactory) ObserveExit(context.Context) (execution.ExitObservation, error) {
	return execution.ExitObservation{}, nil
}
func (*switchedDeploymentFactory) Stop(context.Context, time.Duration) error { return nil }
func (*switchedDeploymentFactory) Remove(context.Context) error              { return nil }
func (factory *switchedDeploymentFactory) EnsureAbsent(ctx context.Context) error {
	_, _, err := factory.ledger.RevokeExecution(ctx, factory.key)
	return err
}
func (*switchedDeploymentFactory) Close() error { return nil }

// switchedDeploymentTransport captures newline-delimited frames and reports
// end of stream once the bootstrap frame was written or the transport closed.
type switchedDeploymentTransport struct {
	mutex    sync.Mutex
	buffer   bytes.Buffer
	captured [][]byte
	create   sync.Once
	finish   sync.Once
	ended    chan struct{}
}

func (transport *switchedDeploymentTransport) endedChannel() chan struct{} {
	transport.create.Do(func() { transport.ended = make(chan struct{}) })
	return transport.ended
}

func (transport *switchedDeploymentTransport) end() {
	ended := transport.endedChannel()
	transport.finish.Do(func() { close(ended) })
}

func (transport *switchedDeploymentTransport) Read([]byte) (int, error) {
	<-transport.endedChannel()
	return 0, io.EOF
}

func (transport *switchedDeploymentTransport) Write(data []byte) (int, error) {
	transport.mutex.Lock()
	transport.buffer.Write(data)
	for {
		line, err := transport.buffer.ReadBytes('\n')
		if err != nil {
			transport.buffer.Write(line)
			break
		}
		transport.captured = append(transport.captured, bytes.TrimSuffix(line, []byte("\n")))
	}
	captured := len(transport.captured) != 0
	transport.mutex.Unlock()
	if captured {
		transport.end()
	}
	return len(data), nil
}

func (transport *switchedDeploymentTransport) Close() error {
	transport.end()
	return nil
}

func (transport *switchedDeploymentTransport) frames() [][]byte {
	transport.mutex.Lock()
	defer transport.mutex.Unlock()
	return slices.Clone(transport.captured)
}
