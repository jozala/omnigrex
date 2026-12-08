package coordinator_test

// Phase-two V2 review fix round 1, test T-C4 (C4), written before the fix:
// the coordinator takes the Developer App's and the Reviewer App's bot
// logins as two required, explicit Config fields, DeveloperLogin and
// ReviewerLogin, instead of reading them from the order of Apps(), which
// cmd/omnigrex composes from the App identities. The authority that follows
// them is pinned in the scenario tier (configurabletarget
// TestTheAppAuthoritiesFollowTheConfiguredLogins).

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
)

// T-C4 (red): New rejects a Config without either App login.
func TestTheOmnigrexAppLoginsAreRequired(t *testing.T) {
	h := newHarness(t)
	config := h.config
	config.DeveloperLogin = nil
	if _, err := coordinator.New(config); err == nil {
		t.Error("New() accepted a configuration without the Developer App's login")
	}
	config = h.config
	config.ReviewerLogin = nil
	if _, err := coordinator.New(config); err == nil {
		t.Error("New() accepted a configuration without the Reviewer App's login")
	}
}
