//go:build integration

package deployment

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"
)

const (
	postgresImage = "postgres:18-alpine@sha256:b40d931bd0e7ce6eecc59a5a6ac3b3c04a01e559750e73e7086b6dbd7f8bf545"
	dockerSocket  = "/var/run/docker.sock"
)

var composeSecretNames = []string{
	"omnigrex-database-password",
	"omnigrex-github-developer-private-key",
	"omnigrex-github-reviewer-private-key",
	"omnigrex-github-webhook-secret",
	"omnigrex-provider-credentials",
}

type composeConfig struct {
	Services map[string]composeService  `json:"services"`
	Networks map[string]composeNetwork  `json:"networks"`
	Volumes  map[string]composeResource `json:"volumes"`
	Secrets  map[string]json.RawMessage `json:"secrets"`
}

type composeService struct {
	Image       string                           `json:"image"`
	User        string                           `json:"user"`
	ReadOnly    bool                             `json:"read_only"`
	CapDrop     []string                         `json:"cap_drop"`
	SecurityOpt []string                         `json:"security_opt"`
	Init        bool                             `json:"init"`
	MemoryLimit string                           `json:"mem_limit"`
	PIDsLimit   int64                            `json:"pids_limit"`
	GroupAdd    []string                         `json:"group_add"`
	NetworkMode string                           `json:"network_mode"`
	Networks    map[string]composeServiceNetwork `json:"networks"`
	Ports       []composePort                    `json:"ports"`
	Volumes     []composeMount                   `json:"volumes"`
	DependsOn   map[string]composeDependency     `json:"depends_on"`
	Secrets     []composeSecret                  `json:"secrets"`
	Environment map[string]string                `json:"environment"`
}

type composePort struct {
	Target    int    `json:"target"`
	Published string `json:"published"`
	Protocol  string `json:"protocol"`
}

type composeServiceNetwork struct {
	Aliases         []string `json:"aliases"`
	GatewayPriority int      `json:"gw_priority"`
}

type composeMount struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

type composeDependency struct {
	Condition string `json:"condition"`
}

type composeSecret struct {
	Source string `json:"source"`
}

type composeNetwork struct {
	Name     string `json:"name"`
	Internal bool   `json:"internal"`
}

type composeResource struct {
	Name string `json:"name"`
}

func TestComposeTopology(t *testing.T) {
	config := loadComposeConfig(t)
	assertExactKeys(t, "services", config.Services, "postgres", "pi-image", "orchestrator")
	assertExactKeys(t, "secrets", config.Secrets, composeSecretNames...)

	postgres := config.Services["postgres"]
	validator := config.Services["pi-image"]
	orchestrator := config.Services["orchestrator"]

	assertServiceSandbox(t, "postgres", postgres, "70:70")
	assertServiceSandbox(t, "pi-image", validator, "10001:10001")
	assertServiceSandbox(t, "orchestrator", orchestrator, "10001:10001")

	if postgres.Image != postgresImage {
		t.Errorf("postgres image = %q, want pinned %q", postgres.Image, postgresImage)
	}
	if validator.Image != testDeploymentImage || orchestrator.Environment["OMNIGREX_PI_IMAGE"] != validator.Image {
		t.Fatal("validator and Pi Runtime Profile must use one exact digest")
	}
	if got := orchestrator.Environment["OMNIGREX_EXECUTION_BACKEND"]; got != "docker" {
		t.Errorf("developer backend = %q, want docker", got)
	}
	if got := orchestrator.Environment["OMNIGREX_PI_PLATFORM"]; got != "linux/amd64" {
		t.Errorf("orchestrator Pi platform = %q, want linux/amd64", got)
	}
	if got := orchestrator.Environment["OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE"]; got != "" {
		t.Errorf("orchestrator optional compatibility results file = %q, want empty", got)
	}
	if got := orchestrator.Environment["OMNIGREX_PROVIDER_CREDENTIALS_FILE"]; got != "/run/secrets/omnigrex-provider-credentials" {
		t.Errorf("provider credentials path = %q", got)
	}
	if got := orchestrator.Environment["OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT"]; got != "2" {
		t.Errorf("Agent Turn concurrency limit = %q, want 2", got)
	}
	if got := orchestrator.Environment["OMNIGREX_AGENT_TURN_MEMORY_MIB"]; got != "1024" {
		t.Errorf("Agent Turn memory MiB = %q, want 1024", got)
	}

	assertExactKeys(t, "postgres networks", postgres.Networks, "backend")
	if len(postgres.Ports) != 0 {
		t.Errorf("postgres published ports = %+v, want none", postgres.Ports)
	}
	assertMounts(t, "postgres", postgres.Volumes, composeMount{
		Type: "volume", Source: "postgres-data", Target: "/var/lib/postgresql",
	})
	assertSecretSources(t, "postgres", postgres.Secrets, "omnigrex-database-password")
	if !slices.Contains(postgres.GroupAdd, "456") {
		t.Errorf("postgres supplementary groups = %v, want secret-file group 456", postgres.GroupAdd)
	}

	if validator.NetworkMode != "none" {
		t.Errorf("pi-image network mode = %q, want none", validator.NetworkMode)
	}
	if len(validator.Networks) != 0 {
		t.Errorf("pi-image networks = %v, want none", sortedKeys(validator.Networks))
	}
	if len(validator.Ports) != 0 {
		t.Errorf("pi-image published ports = %+v, want none", validator.Ports)
	}
	if len(validator.Secrets) != 0 {
		t.Errorf("pi-image secrets = %+v, want none", validator.Secrets)
	}
	assertMounts(t, "pi-image", validator.Volumes,
		composeMount{Type: "volume", Source: "workspaces", Target: "/workspace"},
		composeMount{Type: "volume", Source: "runtime-state", Target: "/state"},
		composeMount{Type: "volume", Source: "mise-data", Target: "/home/omnigrex/.local/share/mise"},
	)

	assertExactKeys(t, "orchestrator networks", orchestrator.Networks, "agent", "backend", "ui")
	if got := orchestrator.Networks["agent"].Aliases; !slices.Equal(got, []string{"omnigrex-mcp"}) {
		t.Errorf("orchestrator agent-network aliases = %v, want [omnigrex-mcp]", got)
	}
	if got := orchestrator.Networks["ui"]; !slices.Equal(got.Aliases, []string{"omnigrex-ui"}) || got.GatewayPriority != 1 {
		t.Errorf("orchestrator ui network = %+v, want the alias omnigrex-ui and the gateway", got)
	}
	if got := orchestrator.Networks["backend"].Aliases; len(got) != 0 {
		t.Errorf("orchestrator backend-network aliases = %v, want none", got)
	}
	if got := orchestrator.Environment["OMNIGREX_MCP_ADDR"]; got != "omnigrex-mcp:8081" {
		t.Errorf("orchestrator MCP bind address = %q, want agent-network-only alias omnigrex-mcp:8081", got)
	}
	if got := orchestrator.Environment["OMNIGREX_MCP_ENDPOINT_URL"]; got != "http://omnigrex-mcp:8081/mcp" {
		t.Errorf("orchestrator MCP endpoint URL = %q, want agent-network alias URL", got)
	}
	if got := orchestrator.Environment["OMNIGREX_MCP_MUTATION_OPERATION_TIMEOUT"]; got != "2h" {
		t.Errorf("orchestrator MCP mutation operation timeout = %q, want 2h", got)
	}
	if got := orchestrator.Environment["OMNIGREX_HTTP_ADDR"]; got != ":8080" {
		t.Errorf("orchestrator public HTTP bind address = %q, want :8080", got)
	}
	if len(orchestrator.Ports) != 1 {
		t.Errorf("orchestrator published ports = %+v, want only host 8080 to app 8080/tcp", orchestrator.Ports)
	} else {
		port := orchestrator.Ports[0]
		if port.Target != 8080 || port.Published != "8080" || port.Protocol != "tcp" {
			t.Errorf("orchestrator published port = %+v, want host 8080 to app 8080/tcp", port)
		}
	}
	assertMounts(t, "orchestrator", orchestrator.Volumes,
		composeMount{Type: "volume", Source: "provider-auth", Target: "/var/lib/omnigrex/provider-auth"},
		composeMount{Type: "bind", Source: dockerSocket, Target: dockerSocket, ReadOnly: true},
		composeMount{Type: "bind", Source: "/dev/null", Target: "/run/omnigrex/runtime-profile-compatibility-results.json", ReadOnly: true},
		composeMount{Type: "volume", Source: "workspaces", Target: "/var/lib/omnigrex/workspaces"},
		composeMount{Type: "volume", Source: "runtime-state", Target: "/var/lib/omnigrex/runtime-state"},
		composeMount{Type: "volume", Source: "mise-data", Target: "/var/lib/omnigrex/mise"},
	)
	if got := orchestrator.Environment["OMNIGREX_WORKSPACE_CAPTURE_ROOT"]; got != "/var/lib/omnigrex/runtime-state/workspace-captures" {
		t.Errorf("protected capture root = %q, want retained runtime-state volume", got)
	}
	assertSecretSources(t, "orchestrator", orchestrator.Secrets, composeSecretNames...)
	if !slices.Contains(orchestrator.GroupAdd, "123") || !slices.Contains(orchestrator.GroupAdd, "456") {
		t.Errorf("orchestrator supplementary groups = %v, want Docker group 123 and secret-file group 456", orchestrator.GroupAdd)
	}
	assertExactKeys(t, "orchestrator dependencies", orchestrator.DependsOn, "pi-image", "postgres")
	if got := orchestrator.DependsOn["postgres"].Condition; got != "service_healthy" {
		t.Errorf("orchestrator postgres dependency condition = %q, want service_healthy", got)
	}
	if got := orchestrator.DependsOn["pi-image"].Condition; got != "service_completed_successfully" {
		t.Errorf("orchestrator pi-image dependency condition = %q, want service_completed_successfully", got)
	}

	assertSoleDockerSocketMount(t, config.Services, "orchestrator")
	assertStableNetworks(t, config.Networks)
	assertStableVolumes(t, config.Volumes)
}

func loadComposeConfig(t *testing.T) composeConfig {
	t.Helper()
	return loadComposeConfigWithEnvironment(t, nil)
}

func TestComposeForwardsConfiguredAgentTurnMemory(t *testing.T) {
	config := loadComposeConfigWithEnvironment(t, map[string]string{"OMNIGREX_AGENT_TURN_MEMORY_MIB": "1024"})
	if got := config.Services["orchestrator"].Environment["OMNIGREX_AGENT_TURN_MEMORY_MIB"]; got != "1024" {
		t.Errorf("Agent Turn memory setting = %q, want 1024", got)
	}
}

func loadComposeConfigWithEnvironment(t *testing.T, overrides map[string]string) composeConfig {
	t.Helper()
	output, err := executeCompose(
		repositoryRoot(t),
		composeEnvironment("/dev/null", "123", "456", "8080", overrides),
		30*time.Second,
		"config", "--format", "json",
	)
	if err != nil {
		t.Fatalf("render compose.yaml: %v\n%s", err, output)
	}

	var config composeConfig
	if err := json.Unmarshal(output, &config); err != nil {
		t.Fatalf("decode Docker Compose JSON: %v\n%s", err, output)
	}
	return config
}

func assertServiceSandbox(t *testing.T, name string, service composeService, user string) {
	t.Helper()
	if service.User != user {
		t.Errorf("%s user = %q, want %q", name, service.User, user)
	}
	if !service.ReadOnly {
		t.Errorf("%s root filesystem is writable", name)
	}
	if !slices.Equal(service.CapDrop, []string{"ALL"}) {
		t.Errorf("%s cap_drop = %v, want [ALL]", name, service.CapDrop)
	}
	if !slices.Contains(service.SecurityOpt, "no-new-privileges:true") {
		t.Errorf("%s security_opt = %v, want no-new-privileges:true", name, service.SecurityOpt)
	}
	if !service.Init {
		t.Errorf("%s init = false, want true", name)
	}
	memory, err := strconv.ParseInt(service.MemoryLimit, 10, 64)
	if err != nil || memory <= 0 {
		t.Errorf("%s mem_limit = %q, want a finite positive byte limit", name, service.MemoryLimit)
	}
	if service.PIDsLimit <= 0 {
		t.Errorf("%s pids_limit = %d, want a finite positive limit", name, service.PIDsLimit)
	}
}

func assertMounts(t *testing.T, service string, got []composeMount, want ...composeMount) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s mounts = %+v, want %+v", service, got, want)
		return
	}
	byTarget := make(map[string]composeMount, len(got))
	for _, mount := range got {
		byTarget[mount.Target] = mount
	}
	for _, expected := range want {
		if actual, ok := byTarget[expected.Target]; !ok || actual != expected {
			t.Errorf("%s mount at %q = %+v, want %+v", service, expected.Target, actual, expected)
		}
	}
}

func assertSecretSources(t *testing.T, service string, got []composeSecret, want ...string) {
	t.Helper()
	sources := make([]string, 0, len(got))
	for _, secret := range got {
		sources = append(sources, secret.Source)
	}
	slices.Sort(sources)
	expected := slices.Clone(want)
	slices.Sort(expected)
	if !slices.Equal(sources, expected) {
		t.Errorf("%s secrets = %v, want %v", service, sources, expected)
	}
}

func assertSoleDockerSocketMount(t *testing.T, services map[string]composeService, wantService string) {
	t.Helper()
	var owners []string
	for serviceName, service := range services {
		for _, mount := range service.Volumes {
			if mount.Source == dockerSocket || mount.Target == dockerSocket {
				owners = append(owners, serviceName)
			}
		}
	}
	if !slices.Equal(owners, []string{wantService}) {
		t.Errorf("Docker socket mount owners = %v, want only %s", owners, wantService)
	}
}

func assertStableNetworks(t *testing.T, networks map[string]composeNetwork) {
	t.Helper()
	assertExactKeys(t, "networks", networks, "agent", "backend", "ui")
	if got := networks["backend"]; got.Name != "omnigrex-backend" || !got.Internal {
		t.Errorf("backend network = %+v, want stable name omnigrex-backend and internal=true", got)
	}
	if got := networks["ui"]; got.Name != "omnigrex-ui" || got.Internal {
		t.Errorf("ui network = %+v, want stable name omnigrex-ui and internal=false", got)
	}
	if got := networks["agent"]; got.Name != "omnigrex-agent" || got.Internal {
		t.Errorf("agent network = %+v, want stable name omnigrex-agent and internal=false", got)
	}
}

func assertStableVolumes(t *testing.T, volumes map[string]composeResource) {
	t.Helper()
	want := map[string]string{
		"provider-auth": "omnigrex-provider-auth",
		"postgres-data": "omnigrex-postgres",
		"workspaces":    "omnigrex-workspaces",
		"runtime-state": "omnigrex-runtime-state",
		"mise-data":     "omnigrex-mise",
	}
	assertExactKeys(t, "volumes", volumes, "provider-auth", "mise-data", "postgres-data", "runtime-state", "workspaces")
	for key, name := range want {
		if got := volumes[key].Name; got != name {
			t.Errorf("volume %s name = %q, want %q", key, got, name)
		}
	}
}

func assertExactKeys[V any](t *testing.T, label string, got map[string]V, want ...string) {
	t.Helper()
	actual := sortedKeys(got)
	expected := slices.Clone(want)
	slices.Sort(expected)
	if !slices.Equal(actual, expected) {
		t.Fatalf("%s = %v, want exactly %v", label, actual, expected)
	}
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
