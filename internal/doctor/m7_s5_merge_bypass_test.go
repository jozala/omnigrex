package doctor

// M7 slice S5 (M7 plan section 2: M7-Q74 as amended by M7-Q79; design
// section 3.7): when a Workflow Definition with a github_merge Stage merges
// into a default branch that requires approving reviews, doctor reports a
// missing bypass only when the Developer App cannot bypass that
// requirement; any bypass that lets it merge is accepted, and the narrow
// setup is recommended, never enforced. The scenarios are written from the
// plan before the implementation.
//
// They drive the agent-profiles check, the doctor check that loads the
// repository's Workflow Definitions at the default-branch commit, against a
// fake GitHub API that serves the default branch's classic protection, its
// effective ruleset rules, and its rulesets with current_user_can_bypass,
// which tells the requesting App whether it may bypass a ruleset (plan
// section 5). The report is a warning (M7-Q74: "doctor warns"; M7-Q79:
// Omnigrex is not strict here), so it is a Notice of the passing check. The
// plan settles no wording; the scenarios assert that the Notice names the
// bypass and the default branch.
//
// The repository_publish part of the doctor check belongs to slice S7.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

const (
	// mergeBypassDeveloperAppID is the Developer App of the fixture
	// deployment.
	mergeBypassDeveloperAppID = 101
	// approvalRuleset is the ruleset that requires approving reviews.
	approvalRuleset = 7
)

// mergeDefinition merges the approved Change Proposal with a github_merge
// Stage (section 3.7).
const mergeDefinition = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it.
    inputs: [work_item, change_proposal, event]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_event: review.approved
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        ends_attempt: true
`

// reviewOnlyDefinition reviews the Change Proposal and merges nothing.
const reviewOnlyDefinition = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it.
    inputs: [work_item, change_proposal, event]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// mergeFiles is a repository whose Workflow Definition is definition.
func mergeFiles(definition string) map[string]string {
	return map[string]string{
		".omnigrex/team/developer.md": preflightProfile("developer", role.Developer, "openai/gpt-4o-mini"),
		".omnigrex/team/reviewer.md":  preflightProfile("reviewer", role.Reviewer, "openai/gpt-4o-mini"),
		preflightWorkflow:             definition,
	}
}

// branchPolicy is what GitHub serves about the default branch main: its
// classic protection, nil for a branch without one, its effective ruleset
// rules, and the repository's rulesets by ID.
type branchPolicy struct {
	classic  map[string]any
	rules    []map[string]any
	rulesets map[int]map[string]any
}

// approvalParameters are the parameters of a pull_request rule that
// requires approvals approving reviews.
func approvalParameters(approvals int) map[string]any {
	return map[string]any{
		"required_approving_review_count": approvals, "dismiss_stale_reviews_on_push": false, "require_code_owner_review": false,
		"require_last_push_approval": false, "required_review_thread_resolution": false, "allowed_merge_methods": []string{"merge", "squash", "rebase"},
	}
}

// rulesetRequiringApprovals is a default branch whose ruleset requires
// approvals approving reviews, and which the Developer App may bypass as
// canBypass says: never, always, pull_requests_only, or exempt. Its bypass
// list matches.
func rulesetRequiringApprovals(approvals int, canBypass string) branchPolicy {
	actors := []map[string]any{}
	if mode := map[string]string{"always": "always", "pull_requests_only": "pull_request", "exempt": "exempt"}[canBypass]; mode != "" {
		actors = append(actors, map[string]any{"actor_id": mergeBypassDeveloperAppID, "actor_type": "Integration", "bypass_mode": mode})
	}
	source := preflightOwner + "/" + preflightRepository
	return branchPolicy{
		rules: []map[string]any{{
			"type": "pull_request", "ruleset_id": approvalRuleset, "ruleset_source_type": "Repository", "ruleset_source": source,
			"parameters": approvalParameters(approvals),
		}},
		rulesets: map[int]map[string]any{approvalRuleset: {
			"id": approvalRuleset, "name": "Require approvals", "target": "branch", "source_type": "Repository", "source": source,
			"enforcement": "active", "bypass_actors": actors, "current_user_can_bypass": canBypass,
			"conditions": map[string]any{"ref_name": map[string]any{"include": []string{"~DEFAULT_BRANCH"}, "exclude": []string{}}},
			"rules":      []map[string]any{{"type": "pull_request", "parameters": approvalParameters(approvals)}},
		}},
	}
}

// classicRequiringApprovals is a default branch whose classic protection
// requires one approving review, with the Developer App on its list of
// those allowed to bypass required pull requests when allowed.
func classicRequiringApprovals(allowed bool) branchPolicy {
	apps := []map[string]any{}
	if allowed {
		apps = append(apps, map[string]any{"id": mergeBypassDeveloperAppID, "slug": "omnigrex-developer", "name": "Omnigrex Developer"})
	}
	return branchPolicy{classic: map[string]any{
		"url":                    "https://api.github.com/repos/acme/widgets/branches/main/protection",
		"required_status_checks": nil,
		"required_pull_request_reviews": map[string]any{
			"required_approving_review_count": 1, "dismiss_stale_reviews": false, "require_code_owner_reviews": false, "require_last_push_approval": false,
			"bypass_pull_request_allowances": map[string]any{"users": []any{}, "teams": []any{}, "apps": apps},
		},
		"enforce_admins": map[string]any{"enabled": false},
	}}
}

// mergeBypassGitHub serves the policy of the default branch main beside the
// repository files that contents serves.
type mergeBypassGitHub struct {
	contents *contentsGitHub
	policy   branchPolicy
}

func (fake *mergeBypassGitHub) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	repositoryPath := "/repos/" + preflightOwner + "/" + preflightRepository
	if request.Method != http.MethodGet {
		http.NotFound(response, request)
		return
	}
	switch request.URL.Path {
	case repositoryPath + "/branches/main":
		writeJSON(response, map[string]any{"name": "main", "commit": map[string]any{"sha": preflightCommit}, "protected": fake.policy.classic != nil || len(fake.policy.rules) > 0})
		return
	case repositoryPath + "/branches/main/protection":
		if fake.policy.classic == nil {
			response.Header().Set("Content-Type", "application/json")
			response.WriteHeader(http.StatusNotFound)
			_, _ = response.Write([]byte(`{"message":"Branch not protected"}`))
			return
		}
		writeJSON(response, fake.policy.classic)
		return
	case repositoryPath + "/rules/branches/main":
		writeJSON(response, append([]map[string]any{}, fake.policy.rules...))
		return
	case repositoryPath + "/rulesets":
		rulesets := []map[string]any{}
		for _, ruleset := range fake.policy.rulesets {
			rulesets = append(rulesets, ruleset)
		}
		writeJSON(response, rulesets)
		return
	}
	for id, ruleset := range fake.policy.rulesets {
		if request.URL.Path == repositoryPath+"/rulesets/"+strconv.Itoa(id) {
			writeJSON(response, ruleset)
			return
		}
	}
	fake.contents.ServeHTTP(response, request)
}

// mergeBypassResult runs the agent-profiles check of the repository with
// definition whose default branch has policy.
func mergeBypassResult(t *testing.T, definition string, policy branchPolicy) error {
	t.Helper()
	return bypassResult(t, mergeFiles(definition), policy)
}

// bypassResult runs the agent-profiles check of the repository with files
// whose default branch has policy.
func bypassResult(t *testing.T, files map[string]string, policy branchPolicy) error {
	t.Helper()
	state, contents, _ := repositoryPreflight(t, files)
	server := httptest.NewServer(&mergeBypassGitHub{contents: contents, policy: policy})
	t.Cleanup(server.Close)
	state.settings.GitHubAPIURL = server.URL
	state.settings.GitHubDeveloperAppID = mergeBypassDeveloperAppID
	return state.checkAgentProfiles(context.Background())
}

// wantMissingBypass checks that the check passed with a Notice that reports
// the missing bypass of the default branch main.
func wantMissingBypass(t *testing.T, what string, err error) {
	t.Helper()
	var notice Notice
	if !errors.As(err, &notice) {
		t.Errorf("%s: agent-profiles check error = %v, want it to pass with a Notice that reports the missing bypass", what, err)
		return
	}
	text := strings.ToLower(string(notice))
	if !strings.Contains(text, "bypass") || !strings.Contains(text, "main") {
		t.Errorf("%s: Notice %q does not report the Developer App's missing bypass of the default branch main", what, notice)
	}
}

// wantNoBypassReport checks that the check passed and reported nothing
// about a bypass.
func wantNoBypassReport(t *testing.T, what string, err error) {
	t.Helper()
	var notice Notice
	if err != nil && !errors.As(err, &notice) {
		t.Errorf("%s: agent-profiles check error = %v, want it to pass", what, err)
		return
	}
	if strings.Contains(strings.ToLower(string(notice)), "bypass") {
		t.Errorf("%s: Notice %q reports a bypass, want nothing about it", what, notice)
	}
}

// doctor-reports-missing-merge-bypass: a Definition with a github_merge
// Stage merges into a default branch that requires approving reviews, and
// the Developer App cannot bypass that requirement, through a ruleset or
// classic branch protection: doctor reports the missing bypass, as a
// warning that does not fail the check (M7-Q74, Q79).
func TestDoctorReportsMissingMergeBypass(t *testing.T) {
	for name, policy := range map[string]branchPolicy{
		"ruleset the Developer App cannot bypass":          rulesetRequiringApprovals(1, "never"),
		"classic protection without the Developer App":     classicRequiringApprovals(false),
		"ruleset requiring two approvals without a bypass": rulesetRequiringApprovals(2, "never"),
	} {
		t.Run(name, func(t *testing.T) {
			wantMissingBypass(t, name, mergeBypassResult(t, mergeDefinition, policy))
		})
	}
}

// Doctor reads the branch's rules with the repository's ID, which pins the
// pages GitHub links by it. A repository whose ID it cannot read leaves the
// bypass unconfirmed: the check passes with a Notice that says so and why.
func TestDoctorReportsAnUnreadableRepositoryIDAsAnUnconfirmedMergeBypass(t *testing.T) {
	state, contents, _ := repositoryPreflight(t, mergeFiles(mergeDefinition))
	github := &mergeBypassGitHub{contents: contents, policy: rulesetRequiringApprovals(1, "never")}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/repos/"+preflightOwner+"/"+preflightRepository {
			// The repository's default branch without its identity.
			writeJSON(response, map[string]any{"default_branch": "main"})
			return
		}
		github.ServeHTTP(response, request)
	}))
	t.Cleanup(server.Close)
	state.settings.GitHubAPIURL = server.URL
	state.settings.GitHubDeveloperAppID = mergeBypassDeveloperAppID
	err := state.checkAgentProfiles(context.Background())
	var notice Notice
	if !errors.As(err, &notice) {
		t.Fatalf("agent-profiles check error = %v, want it to pass with a Notice", err)
	}
	text := string(notice)
	for _, want := range []string{"could not read the repository's ID", "bypass", "repository response is incomplete"} {
		if !strings.Contains(text, want) {
			t.Errorf("Notice %q lacks %q", text, want)
		}
	}
}

// doctor-accepts-any-merge-bypass: any bypass that lets the Developer App
// merge past the required approvals is accepted, the narrow pull-requests-
// only mode and the wider ones alike, through a ruleset or classic branch
// protection: doctor reports nothing for it (M7-Q79). Nor does it for a
// default branch that requires no approving review, or a Definition that
// merges nothing (M7-Q74). Each case checks against the same repository
// without the bypass, or with the merge or the approvals, that doctor
// reports the missing bypass there, so the silence is the bypass's doing.
func TestDoctorAcceptsAnyMergeBypass(t *testing.T) {
	type pair struct {
		definition string
		accepted   branchPolicy
		missing    branchPolicy
		control    string
	}
	for name, tc := range map[string]pair{
		"ruleset bypass mode always": {
			definition: mergeDefinition, accepted: rulesetRequiringApprovals(1, "always"), missing: rulesetRequiringApprovals(1, "never"),
		},
		"ruleset bypass mode pull requests only": {
			definition: mergeDefinition, accepted: rulesetRequiringApprovals(1, "pull_requests_only"), missing: rulesetRequiringApprovals(1, "never"),
		},
		"ruleset bypass mode exempt": {
			definition: mergeDefinition, accepted: rulesetRequiringApprovals(1, "exempt"), missing: rulesetRequiringApprovals(1, "never"),
		},
		"classic protection allowing the Developer App": {
			definition: mergeDefinition, accepted: classicRequiringApprovals(true), missing: classicRequiringApprovals(false),
		},
		"ruleset requiring no approving review": {
			definition: mergeDefinition, accepted: rulesetRequiringApprovals(0, "never"), missing: rulesetRequiringApprovals(1, "never"),
		},
		"Definition that merges nothing": {
			definition: reviewOnlyDefinition, accepted: rulesetRequiringApprovals(1, "never"), missing: rulesetRequiringApprovals(1, "never"), control: mergeDefinition,
		},
	} {
		t.Run(name, func(t *testing.T) {
			control := tc.control
			if control == "" {
				control = tc.definition
			}
			wantMissingBypass(t, "control without the bypass", mergeBypassResult(t, control, tc.missing))
			wantNoBypassReport(t, name, mergeBypassResult(t, tc.definition, tc.accepted))
		})
	}
}
