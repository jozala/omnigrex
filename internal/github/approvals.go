package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ApprovalRule is a rule of a branch that requires approving reviews before
// a Pull Request merges into it: its classic branch protection, with an
// empty Ruleset, or a ruleset, by name and ID. Approvals is the number of
// approving reviews it requires, CodeOwners whether it requires an
// approving review from a code owner, which a rule may require with no
// count of its own, and Bypass whether the App that read it may merge past
// it (M7-Q74, Q79).
type ApprovalRule struct {
	Ruleset    string
	RulesetID  int64
	Approvals  int
	CodeOwners bool
	Bypass     bool
}

// BranchApprovalRules reads the rules of branch that require at least one
// approving review, by count or from a code owner, with the installation token of the App appID: the
// branch's classic protection, which that App may bypass when its
// bypass_pull_request_allowances list it, and the pull_request rules of the
// branch's effective rulesets, inherited ones included, each of which the
// App may bypass when GitHub reports any bypass of its ruleset for it
// (current_user_can_bypass always, pull_requests_only, or exempt). Reading
// classic protection needs the App's Administration read permission. GitHub
// links the pages of the effective rules by the repository's ID, which must
// be repositoryID.
func (client *APIClient) BranchApprovalRules(ctx context.Context, installationToken, owner, repository string, repositoryID int64, branch string, appID int64) ([]ApprovalRule, error) {
	if err := validateRepository(owner, repository); err != nil {
		return nil, err
	}
	if repositoryID <= 0 {
		return nil, &ConfigurationError{Cause: ErrInvalidRepositoryID}
	}
	if !validGitRefName(branch) {
		return nil, &ConfigurationError{Cause: ErrInvalidBranch}
	}
	root := fmt.Sprintf("/repos/%s/%s", url.PathEscape(owner), url.PathEscape(repository))
	var rules []ApprovalRule
	var protection struct {
		Reviews *struct {
			Approvals  int  `json:"required_approving_review_count"`
			CodeOwners bool `json:"require_code_owner_reviews"`
			Allowances *struct {
				Apps []struct {
					ID int64 `json:"id"`
				} `json:"apps"`
			} `json:"bypass_pull_request_allowances"`
		} `json:"required_pull_request_reviews"`
	}
	err := client.doJSON(ctx, http.MethodGet, root+"/branches/"+url.PathEscape(branch)+"/protection", installationToken, nil, &protection)
	var apiError *APIError
	switch {
	case errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound && strings.EqualFold(strings.TrimSpace(apiError.Message), "Branch not protected"):
	case err != nil:
		return nil, fmt.Errorf("read the branch protection of %s: %w", branch, err)
	case protection.Reviews != nil && (protection.Reviews.Approvals > 0 || protection.Reviews.CodeOwners):
		rule := ApprovalRule{Approvals: protection.Reviews.Approvals, CodeOwners: protection.Reviews.CodeOwners}
		if allowances := protection.Reviews.Allowances; allowances != nil {
			for _, app := range allowances.Apps {
				rule.Bypass = rule.Bypass || app.ID == appID
			}
		}
		rules = append(rules, rule)
	}

	type effectiveRule struct {
		Type       string `json:"type"`
		RulesetID  int64  `json:"ruleset_id"`
		Parameters *struct {
			Approvals  int  `json:"required_approving_review_count"`
			CodeOwners bool `json:"require_code_owner_review"`
		} `json:"parameters"`
	}
	effective, err := ciArray(client, ctx, installationToken, root+"/rules/branches/"+url.PathEscape(branch)+"?per_page=100", repositoryID, func(rule effectiveRule) error {
		if rule.Type == "" || rule.RulesetID <= 0 || rule.Type == "pull_request" && rule.Parameters == nil {
			return fmt.Errorf("%w: invalid branch rule", ErrInvalidAPIResponse)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the rules of %s: %w", branch, err)
	}
	read := map[int64]bool{}
	for _, rule := range effective {
		if rule.Type != "pull_request" || rule.Parameters.Approvals <= 0 && !rule.Parameters.CodeOwners || read[rule.RulesetID] {
			continue
		}
		read[rule.RulesetID] = true
		var ruleset struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			CanBypass string `json:"current_user_can_bypass"`
		}
		if err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("%s/rulesets/%d?includes_parents=true", root, rule.RulesetID), installationToken, nil, &ruleset); err != nil {
			return nil, fmt.Errorf("read ruleset %d: %w", rule.RulesetID, err)
		}
		if ruleset.ID != rule.RulesetID {
			return nil, fmt.Errorf("%w: ruleset response does not match request", ErrInvalidAPIResponse)
		}
		bypass := ruleset.CanBypass == "always" || ruleset.CanBypass == "pull_requests_only" || ruleset.CanBypass == "exempt"
		rules = append(rules, ApprovalRule{
			Ruleset: ruleset.Name, RulesetID: ruleset.ID, Approvals: rule.Parameters.Approvals, CodeOwners: rule.Parameters.CodeOwners, Bypass: bypass,
		})
	}
	return rules, nil
}
