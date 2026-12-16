package coordinator_test

// A Turn whose Agent Profile runs an OpenAI model is entitled to the
// deployment's runtime provider authentication, the ChatGPT subscription:
// the platform checks the subscription before launch (Description) and the
// gateway hands the Turn's runtime a credential (TokenScope). A Turn of any
// other model is not. The legacy coordinator granted this entitlement;
// without it every subscription Turn failed with HTTP 403 from the gateway.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/providerauth"
)

// subscriptionCredentials is a runtime credential provider that always
// grants a credential, so the gateway's answer depends only on the
// registration's entitlement.
type subscriptionCredentials struct{}

func (subscriptionCredentials) Access(context.Context) (providerauth.AccessToken, error) {
	return providerauth.AccessToken{
		Access: "subscription-access", ExpiresAt: time.Now().Add(time.Hour),
		Generation: "00000000-0000-4000-8000-000000000001",
	}, nil
}

func (subscriptionCredentials) Report(string, string) error { return nil }

func TestAnOpenAIProfileTurnIsEntitledToTheSubscription(t *testing.T) {
	for name, test := range map[string]struct {
		model      string
		entitled   bool
		wantStatus int
	}{
		"openai model": {model: "openai/gpt-5.5", entitled: true, wantStatus: http.StatusOK},
		"other model":  {model: "scripted/agent", entitled: false, wantStatus: http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if profile := strings.Replace(developerProfile, "model: scripted/agent\n", "model: "+test.model+"\n", 1); profile != developerProfile {
				if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/team/developer.md": profile}); err != nil {
					t.Fatal(err)
				}
			}
			claimed := h.claimed(h.bind(h.openIssue()))
			application, err := h.coordinator.BindTurn(claimed)
			if err != nil {
				t.Fatalf("BindTurn error = %v", err)
			}
			description, err := application.Describe(context.Background())
			if err != nil {
				t.Fatalf("Describe error = %v", err)
			}
			if description.ProviderAuthEntitled != test.entitled {
				t.Errorf("Description.ProviderAuthEntitled = %t, want %t", description.ProviderAuthEntitled, test.entitled)
			}
			hooks, err := h.launch(claimed)
			if err != nil {
				t.Fatalf("launch error = %v", err)
			}
			registration, err := hooks.RegisterCapabilities(time.Now().Add(time.Hour))
			if err != nil {
				t.Fatalf("RegisterCapabilities() error = %v", err)
			}
			t.Cleanup(func() { h.gateway.Revoke(registration.Registration) })
			request := httptest.NewRequest(http.MethodGet, "https://gateway.test/runtime/provider-auth", nil)
			for _, header := range registration.Registration.Server.Headers {
				request.Header.Set(header.Name, header.Value)
			}
			response := httptest.NewRecorder()
			h.gateway.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Errorf("GET /runtime/provider-auth status = %d, want %d", response.Code, test.wantStatus)
			}
		})
	}
}
