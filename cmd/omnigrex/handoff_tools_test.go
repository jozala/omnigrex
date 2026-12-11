package main

// Phase-two slice F2d (plan section 6.4 row F2d, section 9): request_review
// and get_handoff leave with the Handoffs port, superseding decision 0004.
// Under the configurable coordinator a Stage ends through complete_stage and
// the next Stage starts from an omnigrex_event action, so nothing consumes a
// review-request handoff or serves a handoff record. No capability group of
// the production composition offers either tool.

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestNoProductionCapabilityGroupOffersTheHandoffTools(t *testing.T) {
	var served []string
	for _, capability := range productionTools(t, role.BuiltinPolicyCatalog()) {
		served = append(served, capability.Definition().Name)
	}
	for _, removed := range []string{"request_review", "get_handoff"} {
		if slices.Contains(served, removed) {
			t.Errorf("the production MCP tools %v offer %s, which F2d removed with the Handoffs port", served, removed)
		}
	}
}
