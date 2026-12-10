package github_test

// Phase-two slice F2e (plan section 3.14, Q29, Q30, Q33): the GitHub
// provider registers today's github_* kinds against the core's neutral
// contracts, the published JSON Schema is generated from the core and the
// registered providers and stays byte-identical to the schema before the
// provider boundary (testdata/workflow-schema.json, written by
// `omnigrex workflow-schema` at the F2e base), and the provider verifies the
// evidence of every current outcome kind, so no Definition that loads today
// fails to load (Q33).
//
// Expected API of this package, written before it exists. Importing the
// package registers its kinds with internal/coordinator/definition, as each
// core kind registers itself today.
//
//	// Provider is the GitHub provider as the Definition loader sees it
//	// (definition.NewLoader): named github, verifying the evidence of
//	// every outcome kind.
//	func Provider() definition.Provider

import (
	"bytes"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

func TestGitHubProviderRegistersExactlyTodaysKinds(t *testing.T) {
	want := definition.Registries{
		StageKinds:   []string{"agent", "github_checks"},
		Triggers:     []string{"github_command", "github_label", "github_pull_request_review", "github_push", "omnigrex_event"},
		OutcomeKinds: []string{"blocked", "change_proposal_published", "done", "needs_human_input", "review_approved", "review_changes_requested"},
		Actions:      []string{"github_comment", "github_label_add", "github_label_remove", "omnigrex_event"},
	}
	if got := definition.Registered(); !reflect.DeepEqual(got, want) {
		t.Errorf("Registered() with the GitHub provider = %#v, want today's kinds %#v", got, want)
	}
}

func TestSchemaWithTheGitHubProviderIsTodaysSchema(t *testing.T) {
	want, err := os.ReadFile("testdata/workflow-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := definition.Schema()
	if err != nil {
		t.Fatalf("Schema() error = %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("Schema() with the GitHub provider differs from testdata/workflow-schema.json:\n%s", got)
	}
}

func TestGitHubProviderVerifiesTheEvidenceOfEveryOutcomeKind(t *testing.T) {
	provider := githubprovider.Provider()
	if provider.Name != "github" {
		t.Errorf("Provider().Name = %q, want github", provider.Name)
	}
	evidence := slices.Sorted(slices.Values(provider.Evidence))
	if want := definition.Registered().OutcomeKinds; !slices.Equal(evidence, want) {
		t.Errorf("Provider().Evidence = %q, want every outcome kind %q", evidence, want)
	}
}
