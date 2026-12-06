package doctor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/config"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/role"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestValidateDeveloperWebhookURL(t *testing.T) {
	if err := validateDeveloperWebhookURL("https://omnigrex.example/webhooks/github"); err != nil {
		t.Fatalf("valid webhook URL error = %v", err)
	}
	for _, value := range []string{
		"http://omnigrex.example/webhooks/github",
		"https://omnigrex.example/wrong",
		"https://localhost/webhooks/github",
		"https://127.0.0.1/webhooks/github",
		"https://10.0.0.1/webhooks/github",
		"https://omnigrex.local/webhooks/github",
		"https://omnigrex.example/webhooks/github?secret=value",
	} {
		if err := validateDeveloperWebhookURL(value); err == nil {
			t.Errorf("validateDeveloperWebhookURL(%q) error = nil", value)
		}
	}
}

func TestPiDoctorRegistryAndEffectiveCredentials(t *testing.T) {
	state := productionState{settings: config.Config{PiImage: "registry.example/pi@sha256:" + strings.Repeat("a", 64), PiPlatform: runtimeprofile.Platform{OS: "linux", Arch: "amd64"}}}
	if err := state.checkRuntimeProfile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := state.registry.Resolve("pi-rpc", "v1"); err == nil {
		t.Fatal("unconfigured runtime was admitted")
	}
	p, err := agentprofile.Parse(".omnigrex/team/reviewer.md", []byte("---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: openai/gpt-4o-mini\npermissions:\n  read: allow\n---\nReview the Change Proposal.\n"), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	for _, auth := range []struct {
		value string
		valid bool
	}{
		{`{"openai":{"type":"api_key","key":"fixture-only"}}`, true},
		{`{"other":{"type":"api_key","key":"fixture-only"}}`, false},
		{`{"openai":{"type":"api","key":"legacy-format"}}`, false},
		{`{"openai":{"type":"api_key","key":"!executable"}}`, false},
	} {
		err := validateEffectiveProfile(state.registry, role.Reviewer, p, agentinstructions.Operator{}, definition, []byte(auth.value))
		if (err == nil) != auth.valid {
			t.Fatalf("effective credential validity = %v, want %t", err, auth.valid)
		}
	}
}

func TestEffectivePiProfileAcceptsComposedInstructionsWithinPiBudget(t *testing.T) {
	runtime, err := runtimeprofile.NewPiV2(
		"registry.example/omnigrex/pi@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		runtimeprofile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := runtimeprofile.NewRegistry(runtime)
	if err != nil {
		t.Fatal(err)
	}
	policies := role.BuiltinPolicyCatalog()
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	profile, err := agentprofile.Parse(".omnigrex/team/reviewer.md", []byte("---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: openai/gpt-4o-mini\npermissions:\n  read: allow\n---\n"+strings.Repeat("p", 75<<10)), policies)
	if err != nil {
		t.Fatal(err)
	}
	credentials := []byte(`{"openai":{"type":"api_key","key":"fixture-only"}}`)
	if err := validateEffectiveProfile(registry, role.Reviewer, profile, agentinstructions.Operator{}, definition, credentials); err != nil {
		t.Fatalf("Profile fits without operator additions: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "common.md"), []byte(strings.Repeat("o", 50<<10)), 0o600); err != nil {
		t.Fatal(err)
	}
	operator, err := agentinstructions.Load(dir, policies)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateEffectiveProfile(registry, role.Reviewer, profile, operator, definition, credentials); err != nil {
		t.Fatalf("valid Pi instructions were rejected by an obsolete environment-string limit: %v", err)
	}
}

// A Profile that cannot serve its Role is reported as a Profile problem; doctor
// runs no Runtime Process, so the text must not suggest one.
func TestEffectivePiProfileRejectionDescribesTheProfile(t *testing.T) {
	runtime, err := runtimeprofile.NewPiV2(
		"registry.example/omnigrex/pi@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		runtimeprofile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := runtimeprofile.NewRegistry(runtime)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := agentprofile.Parse(".omnigrex/team/reviewer.md", []byte("---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: openai/gpt-4o-mini\npermissions:\n  read: allow\n---\nReview.\n"), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	err = validateEffectiveProfile(registry, role.Developer, reviewer, agentinstructions.Operator{}, definition, []byte(`{"openai":{"type":"api_key","key":"fixture-only"}}`))
	if err == nil || !strings.Contains(err.Error(), "Agent Profile") || strings.Contains(err.Error(), "Runtime Process") {
		t.Fatalf("validateEffectiveProfile() error = %v, want a Profile-only diagnostic", err)
	}
}

func TestValidateReviewerWebhookConfiguration(t *testing.T) {
	tests := []struct {
		name          string
		configuration githubapi.AppWebhookConfig
		requestErr    error
		wantErr       bool
	}{
		{
			name:       "disabled webhook reported as not found",
			requestErr: &githubapi.APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: "/app/hook/config"},
		},
		{name: "disabled webhook with empty configuration"},
		{name: "configured webhook", configuration: githubapi.AppWebhookConfig{URL: "https://omnigrex.example/webhooks/github"}, wantErr: true},
		{name: "permission failure", requestErr: &githubapi.APIError{StatusCode: http.StatusForbidden}, wantErr: true},
		{name: "non API failure", requestErr: errors.New("connection failed"), wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateReviewerWebhookConfiguration(test.configuration, test.requestErr)
			if (err != nil) != test.wantErr {
				t.Errorf("validateReviewerWebhookConfiguration() error = %v, want error %t", err, test.wantErr)
			}
		})
	}
}

func TestRequiredCIAppPolicyPreflightEquality(t *testing.T) {
	required := githubapi.DeveloperAppPermissions()
	expected := githubapi.InstallationPermissions{"metadata": "read", "checks": "read", "actions": "read", "statuses": "read", "administration": "read", "contents": "write", "issues": "write", "pull_requests": "write", "workflows": "write"}
	if !sameStringMap(required, expected) {
		t.Fatalf("Developer permission policy drifted: %v", required)
	}
	for _, permission := range []string{"statuses", "administration"} {
		legacy := githubapi.DeveloperAppPermissions()
		delete(legacy, permission)
		if sameStringMap(legacy, required) {
			t.Fatalf("doctor admitted missing %s", permission)
		}
		broader := githubapi.DeveloperAppPermissions()
		broader[permission] = "write"
		if sameStringMap(broader, required) {
			t.Fatalf("doctor admitted %s write", permission)
		}
	}
	reviewer := githubapi.ReviewerAppPermissions()
	if !sameStringMap(reviewer, githubapi.InstallationPermissions{"metadata": "read", "contents": "read", "pull_requests": "write"}) {
		t.Fatalf("native Reviewer authority expanded: %v", reviewer)
	}
}

// Profile discovery is shared with production preflight; no optional Planner
// configuration may be required to validate direct-development credentials.
func TestEffectiveProfilesWithoutOptionalPlanner(t *testing.T) {
	for _, planner := range []bool{false, true} {
		t.Run(fmt.Sprint(planner), func(t *testing.T) {
			state := productionState{settings: config.Config{PiImage: "registry.example/pi@sha256:" + strings.Repeat("a", 64), PiPlatform: runtimeprofile.Platform{OS: "linux", Arch: "amd64"}}, operatorInstructionsLoaded: true}
			if err := state.checkRuntimeProfile(context.Background()); err != nil {
				t.Fatal(err)
			}
			snapshot, err := agentprofile.NewLoader(doctorProfileSource{planner}, role.BuiltinPolicyCatalog()).Load(context.Background(), "", "fixture", "repository")
			if err != nil {
				t.Fatal(err)
			}
			state.profiles = snapshot
			state.profileSelection, err = snapshot.Select(agentprofile.SingletonSelector{})
			if err != nil {
				t.Fatal(err)
			}
			state.profilesLoaded = true
			state.settings.ProviderCredentialsFile = filepath.Join(t.TempDir(), "credentials.json")
			if err := os.WriteFile(state.settings.ProviderCredentialsFile, []byte(`{"openai":{"type":"api_key","key":"fixture-only"},"anthropic":{"type":"api_key","key":"fixture-only"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			if err := state.checkEffectiveProfiles(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !state.effectiveProfilesLoaded {
				t.Fatal("effective profiles not admitted")
			}
			// A configured Planner must still be checked, not ignored as optional.
			if planner {
				if err := os.WriteFile(state.settings.ProviderCredentialsFile, []byte(`{"openai":{"type":"api_key","key":"fixture-only"}}`), 0600); err != nil {
					t.Fatal(err)
				}
				if err := state.checkEffectiveProfiles(context.Background()); err == nil || !strings.Contains(err.Error(), "PLANNER") {
					t.Fatalf("Planner credential check missing: %v", err)
				}
			}
		})
	}
}

type doctorProfileSource struct{ planner bool }

func (doctorProfileSource) ResolveDefaultBranchCommit(context.Context, string, string, string) (string, error) {
	return strings.Repeat("a", 40), nil
}
func (s doctorProfileSource) ListRepositoryDirectoryFiles(_ context.Context, _, _, _, path, _ string) ([]string, error) {
	if path != ".omnigrex/team" {
		return []string{}, nil
	}
	paths := []string{".omnigrex/team/developer.md", ".omnigrex/team/reviewer.md"}
	if s.planner {
		paths = append(paths, ".omnigrex/team/planner.md")
	}
	return paths, nil
}
func (doctorProfileSource) FetchRepositoryFile(_ context.Context, _, _, _, path, _ string) ([]byte, error) {
	name := strings.TrimSuffix(filepath.Base(path), ".md")
	model := "openai/gpt-4o-mini"
	if name == "planner" {
		model = "anthropic/claude-sonnet-4-5"
	}
	return []byte(fmt.Sprintf("---\nname: %s\nrole: %s\nruntime: pi-rpc/v2\nmodel: %s\npermissions:\n  read: allow\n---\nRepository preferences.\n", name, strings.ToUpper(name), model)), nil
}
