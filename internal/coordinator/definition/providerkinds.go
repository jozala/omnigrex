package definition

import "time"

// The names of the GitHub provider's kinds and of the values its kinds
// define, which the provider registers (internal/provider/github). The
// coordinator's runtime still decodes GitHub events into these triggers and
// runs these actions itself, so the names live beside the core registries
// until that runtime moves into the provider (plan section 3.14).
const (
	// TriggerLabel activates its Stage when an actor adds the label to the
	// Work Item's Issue (plan section 3.5).
	TriggerLabel = "github_label"
	// TriggerCommand activates its Stage on a new Issue comment whose first
	// nonblank line is exactly "/omnigrex <name>" (plan section 3.5).
	TriggerCommand = "github_command"
	// TriggerReview activates its Stage when an actor submits a native
	// review in the trigger's state on the Work Item's Change Proposal
	// (plan section 3.5).
	TriggerReview = "github_pull_request_review"
	// TriggerPush activates its Stage when an actor pushes to the trigger's
	// target (plan section 3.5).
	TriggerPush = "github_push"

	// ActionLabelAdd adds a label to the Work Item's Issue, ActionLabelRemove
	// removes one, and ActionComment comments on the Issue (Q14).
	ActionLabelAdd    = "github_label_add"
	ActionLabelRemove = "github_label_remove"
	ActionComment     = "github_comment"
)

// The review states a github_pull_request_review trigger may name, as
// GitHub's webhooks report them.
const (
	ReviewStateApproved         = "approved"
	ReviewStateChangesRequested = "changes_requested"
)

// PushChangeProposal is the head branch of the Work Item's Change Proposal,
// the only push target of a github_push trigger.
const PushChangeProposal = "change_proposal"

// CheckSourceRun selects a check run, and CheckSourceStatus a commit status
// context.
const (
	CheckSourceRun    = "check"
	CheckSourceStatus = "status"
)

// CheckSelection is the check selection of a github_checks Stage (Q10).
// Required selects the checks the Change Proposal's base branch requires;
// otherwise Checks lists the explicit selectors in Definition order.
type CheckSelection struct {
	Required bool
	Checks   []CheckSelector
}

// CheckSelector selects a check run or commit status context by Name.
// Source is CheckSourceRun, CheckSourceStatus, or "" for either, and AppID
// names the producing GitHub App, or is 0 for any App. A commit status has
// no App identity, so a selector with an AppID selects check runs only and
// never names CheckSourceStatus (legacy reviewpolicy.Validate).
type CheckSelector struct {
	Name, Source string
	AppID        int64
}

// ChecksSettings are the settings of a github_checks Stage that its kind
// configures: the check selection, and the deadline from the start of its
// activation.
type ChecksSettings struct {
	Selection CheckSelection
	Deadline  time.Duration
}

// Checks is the check selection of a github_checks Stage, the zero value for
// a Stage of another kind.
func (stage Stage) Checks() CheckSelection {
	settings, _ := stage.settings.(ChecksSettings)
	selection := settings.Selection
	selection.Checks = append([]CheckSelector(nil), selection.Checks...)
	return selection
}

// Deadline is the deadline of a github_checks Stage, from the start of its
// activation, and 0 for a Stage of another kind.
func (stage Stage) Deadline() time.Duration {
	settings, _ := stage.settings.(ChecksSettings)
	return settings.Deadline
}
