package coordinator_test

// Phase-two V2 review fix round 1, test T-C4 (C4), written before the fix:
// the coordinator takes the Developer App's bot login as a required, explicit
// Config field, DeveloperLogin, instead of reading it from the order of
// Apps(), which cmd/omnigrex composes from the App identities. The authority that follows
// them is pinned in the scenario tier (configurabletarget
// TestTheAppAuthoritiesFollowTheConfiguredLogins).

import (
	"testing"

	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// T-C4 (red): New rejects a Config without the Developer App's login; since F2e-2
// the App logins are the GitHub provider's (githubprovider.New).
func TestTheOmnigrexAppLoginsAreRequired(t *testing.T) {
	h := newHarness(t)
	config := h.config
	config.Provider.DeveloperLogin = nil
	if _, err := githubprovider.New(config.Provider); err == nil {
		t.Error("githubprovider.New() accepted a configuration without the Developer App's login")
	}
}
