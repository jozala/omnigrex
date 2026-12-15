package definition_test

// Phase-two slice F2e (plan section 3.14, Q33): a provider declares the
// outcome evidence it can verify, and a Definition using an outcome kind
// whose evidence the Work Item's provider cannot verify fails validation.
// The Loader validates every Definition for the provider it was built with,
// as it validates the Role authority of each Stage's Profile (Q18): the
// whole load fails with ErrInvalidDefinition, naming the file and the kind.
// The GitHub provider verifies every current kind, so behavior is unchanged
// (internal/provider/github).
//
// Expected API, written before it exists:
//
//	// Provider is an integration provider as the Definition loader sees
//	// it: its name and the outcome kinds whose evidence contract it can
//	// verify.
//	type Provider struct {
//		Name     string
//		Evidence []string
//	}
//	func NewLoader(policies role.PolicyCatalog, provider Provider) *Loader // F2e-3a: the content is Load's

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// everyEvidence is a test provider that verifies the evidence of every
// registered outcome kind.
func everyEvidence() definition.Provider {
	return definition.Provider{Name: "complete", Evidence: definition.Registered().OutcomeKinds}
}

// evidenceWithout is a test provider that verifies the evidence of every
// registered outcome kind except missing.
func evidenceWithout(missing string) definition.Provider {
	kinds := slices.DeleteFunc(slices.Clone(definition.Registered().OutcomeKinds), func(kind string) bool { return kind == missing })
	return definition.Provider{Name: "limited", Evidence: kinds}
}

// approvingReview is a development Stage followed by a review Stage that
// may approve, each bound to a Profile whose Role may declare its kinds, so
// only the provider's evidence support decides whether it loads.
const approvingReview = `version: 1
stages:
  development:
    profile: developer
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
`

func loadFor(provider definition.Provider, source *fakeSource) (definition.Set, error) {
	return definition.NewLoader(role.BuiltinPolicyCatalog(), provider).Load(context.Background(), bound{source})
}

func TestLoaderRejectsAnOutcomeKindItsProviderCannotVerify(t *testing.T) {
	commit := func() *fakeSource {
		return newFakeSource(map[string]map[string]string{commitA: repositoryFiles(map[string]string{definitionX: walkingSkeleton, definitionY: approvingReview})}, commitA)
	}
	if _, err := loadFor(everyEvidence(), commit()); err != nil {
		t.Fatalf("Load() for a provider that verifies every kind error = %v, want the commit loaded", err)
	}
	set, err := loadFor(evidenceWithout("review_approved"), commit())
	wantInvalid(t, "a provider without review_approved evidence", err)
	if err != nil && (!strings.Contains(err.Error(), "review_approved") || !strings.Contains(err.Error(), definitionY)) {
		t.Errorf("Load() error %q does not name the unsupported kind review_approved and the file %s", err, definitionY)
	}
	if names := set.Names(); len(names) != 0 {
		t.Errorf("Load() with an unsupported outcome kind returned Definitions %q, want none usable", names)
	}
}

func TestLoaderAcceptsADefinitionThatUsesOnlySupportedEvidence(t *testing.T) {
	withoutApproval := strings.Replace(approvingReview, "      approved:\n        kind: review_approved\n        ends_attempt: true\n", "", 1)
	source := newFakeSource(map[string]map[string]string{commitA: repositoryFiles(map[string]string{definitionX: walkingSkeleton, definitionY: withoutApproval})}, commitA)
	set, err := loadFor(evidenceWithout("review_approved"), source)
	if err != nil {
		t.Fatalf("Load() of Definitions without review_approved error = %v, want them loaded", err)
	}
	if names := set.Names(); !slices.Equal(names, []string{"x", "y"}) {
		t.Errorf("Names() = %q, want [x y]", names)
	}
}

// Every outcome kind is checked, not only the review kinds: a provider that
// cannot verify change_proposal_published cannot load the walking skeleton.
func TestLoaderChecksEveryOutcomeKindAgainstTheProvider(t *testing.T) {
	for _, kind := range definition.Registered().OutcomeKinds {
		profile, outcome := "developer", "        kind: "+kind+"\n"
		switch kind {
		case "review_approved", "review_changes_requested":
			profile = "reviewer"
		case "plan_published":
			// M6-Q5: only the Planner declares it.
			profile = "planner"
			outcome += "        ends_attempt: true\n"
		case "blocked", "needs_human_input":
		default:
			outcome += "        ends_attempt: true\n"
		}
		content := "version: 1\nstages:\n  only:\n    profile: " + profile + "\n    triggers:\n      - omnigrex_event: workflow.started\n    outcomes:\n      declared:\n" + outcome
		files := map[string]string{definitionX: content, ".omnigrex/team/planner.md": strings.NewReplacer("developer", "planner", "DEVELOPER", "PLANNER", "Developer", "Planner").Replace(developerProfile)}
		source := func() *fakeSource {
			return newFakeSource(map[string]map[string]string{commitA: repositoryFiles(files)}, commitA)
		}
		if _, err := loadFor(everyEvidence(), source()); err != nil {
			t.Errorf("%s: Load() for a provider that verifies every kind error = %v, want it loaded", kind, err)
			continue
		}
		_, err := loadFor(evidenceWithout(kind), source())
		wantInvalid(t, kind+" without its evidence", err)
		if err != nil && !strings.Contains(err.Error(), kind) {
			t.Errorf("%s: Load() error %q does not name the unsupported kind", kind, err)
		}
	}
}
