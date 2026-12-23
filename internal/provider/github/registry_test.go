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
// V12 (plan section 3.11, Q31): the provider registers the github_label
// indicator kind against the core's neutral presentation contract, and the
// schema golden is regenerated only for V12's members: the states member,
// the Stage status member, and the indicator definition, with status_label
// removed.
//
// V9 (plan section 3.6, Q17, decided 2026-12-10): the schema golden gains the
// Stage input shape only: an agent Stage's inputs are items of the new
// $defs input, a source by name (with the new sources comment and review),
// a one-member object of a source with its $defs input_options prefix and
// optional, or a literal with its prefix.
//
// V10 (plan sections 3.5 and 3.8, Q16, decided 2026-12-10; orchestrator
// decision of 2026-12-11 on open question 3): the schema golden gains the
// target member on only, issue or change_proposal: a shared property of
// $defs trigger, as actor is, and a property of the github_comment,
// github_label_add, and github_label_remove action alternatives. The
// descriptions of github_label and those actions name the
// Change Proposal target.
//
// M6 P3 (M6 plan section 3.5, M6-Q17, decision 0095): the schema golden
// gains the idle member of states only.
//
// M6 P4 (M6 plan section 3.4, M6-Q4, Q26, decision 0093): the provider
// registers the github_issue_description_update action, and the schema
// golden gains its action alternative only.
//
// M6 P5 (M6 plan section 3.4, M6-Q10, decision 0093): the provider registers
// the github_issue_create action, and the schema golden gains its action
// alternative only.
//
// M7 S5 (M7 plan section 3.7, M7-Q25, Q26, decision 0099): the provider
// registers the github_merge Stage kind, and the schema golden gains its
// Stage alternative only.
//
// M7 S10 (M7 plan section 3.14, M7-Q66, Q75, Q76): the github_checks Stage
// gains the member on, the selection all, and the descriptions that name
// them, so the schema golden gains those in its github_checks alternative
// only.
//
// M7 S7 (M7 plan section 3.9, M7-Q43, Q54, decision 0101): the provider
// registers the repository_publish Stage kind, and the schema golden gains
// its Stage alternative only.
//
// M8 S4 (M8 plan section 2.4, UI-Q11, decision 0108): the core registers the
// omnigrex_action trigger in place of the provider's github_command, and the
// schema golden gains it and the members description and input of $defs
// trigger.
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
		StageKinds:   []string{"agent", "github_checks", "github_merge", "repository_publish"},
		Triggers:     []string{"github_label", "github_pull_request_review", "github_push", "omnigrex_action", "omnigrex_event"},
		OutcomeKinds: []string{"blocked", "change_proposal_published", "done", "needs_human_input", "plan_published", "review_approved", "review_changes_requested"},
		Actions:      []string{"github_comment", "github_issue_create", "github_issue_description_update", "github_label_add", "github_label_remove", "omnigrex_event"},
		// V12 (Q31): the GitHub provider's indicator kind, a label on the
		// Issue that it presents level-based.
		Indicators: []string{"github_label"},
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
