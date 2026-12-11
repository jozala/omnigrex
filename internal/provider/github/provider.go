// Package github is the GitHub integration provider of the configurable
// coordinator (phase-two plan section 3.14, Q29, Q30, Q33): it registers the
// GitHub kinds of a Workflow Definition, github_label, github_command,
// github_pull_request_review, and github_push triggers, github_label_add,
// github_label_remove, and github_comment actions, and the github_checks
// Stage kind, with the rules of the GitHub labels a Definition names, against
// the neutral registries of internal/coordinator/definition. Importing the
// package registers them, as each core kind registers itself, so the
// published JSON Schema is generated from the core and this provider.
//
// The provider imports the core, never the reverse.
package github

import (
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
)

// Provider is the GitHub provider as the Definition loader sees it
// (definition.NewLoader): it verifies the evidence of every outcome kind
// through GitHub's reads of the Work Item's Change Proposal, its reviews, and
// its Issue's collaboration (Q5, Q33).
func Provider() definition.Provider {
	return definition.Provider{
		Name: identity.Name,
		Evidence: []string{
			"blocked", "change_proposal_published", "done", "needs_human_input", "review_approved", "review_changes_requested",
		},
	}
}
