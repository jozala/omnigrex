// Package coreonly_test checks the Definition registries of the coordinator
// core alone, in a test binary that imports no integration provider.
package coreonly_test

// Phase-two slice F2e (plan section 3.14, Q29, Q30): integration providers
// register their kinds against the core's neutral contracts, and the core
// registers only what is neutral. omnigrex_event is a core trigger and action,
// and so are the actions on a Work Item itself (M8 plan section 2.8), agent is the core's Stage kind, and the outcome kinds with their
// Role authority and evidence contracts are the core's (Q5), while their
// evidence is verified by the Work Item's provider (Q33). Every github_* kind
// is the GitHub provider's, so without a provider none is registered.

import (
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestCoreRegistersOnlyNeutralKinds(t *testing.T) {
	want := definition.Registries{
		StageKinds:   []string{"agent"},
		Triggers:     []string{"omnigrex_action", "omnigrex_event", "review"},
		OutcomeKinds: []string{"blocked", "change_proposal_published", "done", "needs_human_input", "plan_published", "review_approved", "review_changes_requested"},
		Actions:      []string{"omnigrex_event", "work_item_create", "work_item_description_update"},
	}
	if got := definition.Registered(); !reflect.DeepEqual(got, want) {
		t.Errorf("Registered() without a provider = %#v, want the core kinds only %#v", got, want)
	}
}

// providerKind matches a GitHub provider kind name.
var providerKind = regexp.MustCompile(`github_[a-z_]+`)

func TestCoreSchemaNamesNoProviderKind(t *testing.T) {
	schema, err := definition.Schema()
	if err != nil {
		t.Fatalf("Schema() error = %v", err)
	}
	if kinds := providerKind.FindAllString(string(schema), -1); len(kinds) != 0 {
		t.Errorf("Schema() without a provider names the provider kinds %q", slices.Compact(slices.Sorted(slices.Values(kinds))))
	}
}
