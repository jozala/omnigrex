// Package github is the GitHub integration provider of the configurable
// coordinator (phase-two plan section 3.14, Q29, Q30, Q33): it registers the
// GitHub kinds of a Workflow Definition, github_label, github_command,
// github_pull_request_review, and github_push triggers, github_label_add,
// github_label_remove, and github_comment actions, the github_checks Stage
// kind, and the github_label indicator, with the rules of the GitHub labels
// a Definition names, against the neutral registries of
// internal/coordinator/definition. Importing the package registers them, as
// each core kind registers itself, so the published JSON Schema is
// generated from the core and this provider.
//
// Composed for the core (New), it implements the core's neutral contracts
// of internal/coordinator/integration: its webhook intake (Intake) decodes
// GitHub's deliveries into the core's triggers, it runs the label and
// comment actions the core requests (Act) and reports the triggers the core
// refuses (Refuse), it presents the Work Items' states as Issue labels
// (Present), it reads a Work Item's Issue, repository content, Pull
// Request, and branch for the core (Reads), it evaluates the github_checks
// Stages (Evaluate), and it observes the review evidence (ObserveReview).
// It prepares the core's Turns: the Issue's collaboration channel
// (CollaborationChannel), the repository a Turn clones (Repository), the
// Issue and Pull Request text of the prompt (TurnContent), and the GitHub
// scope and ports of a Turn's MCP registration (Capabilities) and of its
// mutation recovery (Recovery); it composes the MCP tool set of the Turns
// (Capabilities, the function), whose complete_stage observes the Change
// Proposal evidence through it. It owns GitHub, the Omnigrex Apps'
// credentials and bot logins, the Git remote, the webhook deliveries, and
// its references and states that the core stores opaquely: the Change
// Proposal reference (PullRequest), the checks state (ChecksState), and the
// review watermark (ReviewWatermark).
//
// The provider imports the core's neutral packages, never the core's root
// package, and the core imports no provider package.
package github

import (
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
)

// Provider is the GitHub provider as the Definition loader sees it
// (definition.NewLoader): it verifies the evidence of every outcome kind
// through GitHub's reads of the Work Item's Change Proposal, its reviews, and
// its Issue's collaboration (Q5, Q33), and the Stage output of a
// plan_published declaration, which it publishes whole (M6-Q5, Q24). The rules of the labels and
// indicators a Definition names are its registered rule (validateLabels).
func Provider() definition.Provider {
	return definition.Provider{
		Name: identity.Name,
		Evidence: []string{
			"blocked", "change_proposal_published", "done", "needs_human_input", "plan_published", "review_approved", "review_changes_requested",
		},
	}
}
