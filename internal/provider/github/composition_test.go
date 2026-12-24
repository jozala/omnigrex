package github_test

// Phase-two slice F2e-2 (plan section 3.14, Q29, Q33): the GitHub provider
// is composed on its own and handed to the coordinator core. It owns GitHub,
// the Developer and Reviewer Apps' credentials, their bot logins, and the
// webhook deliveries that its intake completes; it implements the core's
// integration.Provider, and its intake, bound to the core, is the webhook
// Processor's webhook.Coordinator.
//
// Expected API of this package, written before it exists:
//
//	// GitHub is the GitHub API the provider reads and mutates through,
//	// the port coordinator.GitHub was before F2e-2.
//	type GitHub interface { ... }
//
//	// Deliveries is the webhook inbox as the provider's intake completes
//	// it.
//	type Deliveries interface {
//		CompleteDelivery(ctx context.Context, deliveryID, claimToken string) error
//	}
//
//	// Config holds what the provider owns. GitHub, Credential, Apps,
//	// DeveloperLogin, ReviewerLogin, and Deliveries are required;
//	// ReviewerCredential is optional, as it was in coordinator.Config.
//	type Config struct {
//		GitHub             GitHub
//		Credential         func(ctx context.Context, owner, repository string) (string, error)
//		ReviewerCredential func(ctx context.Context, owner, repository string) (string, error)
//		Apps               func(ctx context.Context) ([]string, error)
//		DeveloperLogin     func(ctx context.Context) (string, error)
//		ReviewerLogin      func(ctx context.Context) (string, error)
//		Deliveries         Deliveries
//	}
//
//	// New validates config and returns the provider, an
//	// integration.Provider.
//	func New(config Config) (*<provider>, error)
//
//	// Intake returns the provider's webhook intake bound to core: a
//	// webhook.Coordinator and webhook.TriggerCommands that decodes
//	// deliveries into neutral triggers for core.
//	func (*<provider>) Intake(core integration.Core) *<intake>

import (
	"context"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// noDeliveries is an inbox whose completions succeed.
type noDeliveries struct{}

func (noDeliveries) CompleteDelivery(context.Context, string, string) error { return nil }

// nothingReceived is a core that is never called.
type nothingReceived struct{ integration.Core }

func completeConfig(t *testing.T) githubprovider.Config {
	t.Helper()
	client, err := githubapi.NewAPIClient(nil, "https://api.github.test")
	if err != nil {
		t.Fatal(err)
	}
	remote, err := gitremote.ParseBaseURL("https://github.test")
	if err != nil {
		t.Fatal(err)
	}
	credential := func(context.Context, string, string, int64) (string, error) { return "installation-token", nil }
	login := func(name string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return name, nil }
	}
	return githubprovider.Config{
		GitHub: client, Credential: credential, ReviewerCredential: credential,
		Apps:           func(context.Context) ([]string, error) { return []string{"developer[bot]", "reviewer[bot]"}, nil },
		DeveloperLogin: login("developer[bot]"), ReviewerLogin: login("reviewer[bot]"),
		Deliveries: noDeliveries{}, RemoteBase: remote,
	}
}

// New requires everything the provider owns except the Reviewer App's
// credential, without which no review outcome can be declared (Q5); the
// Apps are what keeps Omnigrex's own events from triggering (Q16), and the
// two App logins are each App's authority (C4).
func TestNewRequiresWhatTheProviderOwns(t *testing.T) {
	if _, err := githubprovider.New(completeConfig(t)); err != nil {
		t.Fatalf("New() of a complete Config error = %v", err)
	}
	withoutReviewer := completeConfig(t)
	withoutReviewer.ReviewerCredential = nil
	if _, err := githubprovider.New(withoutReviewer); err != nil {
		t.Errorf("New() without the Reviewer App's credential error = %v, want it optional", err)
	}
	for name, remove := range map[string]func(*githubprovider.Config){
		"GitHub":         func(config *githubprovider.Config) { config.GitHub = nil },
		"the credential": func(config *githubprovider.Config) { config.Credential = nil },
		"the Apps":       func(config *githubprovider.Config) { config.Apps = nil },
		"DeveloperLogin": func(config *githubprovider.Config) { config.DeveloperLogin = nil },
		"ReviewerLogin":  func(config *githubprovider.Config) { config.ReviewerLogin = nil },
		"the deliveries": func(config *githubprovider.Config) { config.Deliveries = nil },
		"the Git remote base": func(config *githubprovider.Config) {
			config.RemoteBase = gitremote.BaseURL{}
		},
	} {
		config := completeConfig(t)
		remove(&config)
		if _, err := githubprovider.New(config); err == nil {
			t.Errorf("New() accepted a Config without %s", name)
		}
	}
}

// The composed provider is the core's integration.Provider and, as the
// Definition loader sees it, the GitHub provider that omnigrex doctor
// validates Definitions for (Provider), so binding and doctor validate one
// way (Q33). Its intake is the webhook Processor's coordinator.
func TestTheComposedProviderIsTheCoresProviderAndTheWebhookCoordinator(t *testing.T) {
	provider, err := githubprovider.New(completeConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	var acting integration.Provider = provider
	loaded, doctor := acting.DefinitionProvider(), githubprovider.Provider()
	if loaded.Name != doctor.Name || !slices.Equal(slices.Sorted(slices.Values(loaded.Evidence)), slices.Sorted(slices.Values(doctor.Evidence))) {
		t.Errorf("the composed provider's DefinitionProvider() = %s %q, want Provider() %s %q", loaded.Name, loaded.Evidence, doctor.Name, doctor.Evidence)
	}
	var intake interface {
		webhook.Coordinator
		webhook.TriggerCommands
	} = provider.Intake(nothingReceived{})
	if intake == nil {
		t.Error("Intake() returned no webhook intake")
	}
}
