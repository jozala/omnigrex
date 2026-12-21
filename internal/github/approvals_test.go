package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// Doctor reads which rules of the default branch require approving reviews
// and whether the Developer App may bypass each (M7-Q74, Q79): classic
// protection through its bypass_pull_request_allowances, a ruleset through
// current_user_can_bypass, whatever its bypass mode.
func TestAPIClientReadsTheApprovalRulesOfABranch(t *testing.T) {
	const developer = 101
	rulesets := map[int]string{
		7: `{"id":7,"name":"Require approvals","current_user_can_bypass":"never"}`,
		8: `{"id":8,"name":"Narrow bypass","current_user_can_bypass":"pull_requests_only"}`,
		9: `{"id":9,"name":"Organization approvals","current_user_can_bypass":"always"}`,
	}
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		paths = append(paths, request.URL.RequestURI())
		switch request.URL.Path {
		case "/repos/acme/widgets/branches/main/protection":
			_, _ = fmt.Fprint(writer, `{"required_pull_request_reviews":{"required_approving_review_count":1,
				"bypass_pull_request_allowances":{"users":[],"teams":[],"apps":[{"id":55},{"id":101}]}}}`)
		case "/repos/acme/widgets/branches/release/protection":
			writer.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(writer, `{"message":"Branch not protected"}`)
		case "/repos/acme/widgets/branches/locked/protection":
			writer.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(writer, `{"message":"Resource not accessible by integration"}`)
		case "/repos/acme/widgets/rules/branches/main":
			_, _ = fmt.Fprint(writer, `[{"type":"pull_request","ruleset_id":7,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets","parameters":{"required_approving_review_count":2}},
				{"type":"pull_request","ruleset_id":8,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets","parameters":{"required_approving_review_count":1}},
				{"type":"pull_request","ruleset_id":9,"ruleset_source_type":"Organization","ruleset_source":"acme","parameters":{"required_approving_review_count":1}},
				{"type":"pull_request","ruleset_id":10,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets","parameters":{"required_approving_review_count":0}},
				{"type":"required_status_checks","ruleset_id":11,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets","parameters":{"required_status_checks":[]}}]`)
		case "/repos/acme/widgets/rules/branches/release":
			_, _ = fmt.Fprint(writer, `[]`)
		default:
			for id, body := range rulesets {
				if request.URL.Path == fmt.Sprintf("/repos/acme/widgets/rulesets/%d", id) {
					_, _ = fmt.Fprint(writer, body)
					return
				}
			}
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	ctx := context.Background()

	got, err := client.BranchApprovalRules(ctx, "installation-token", "acme", "widgets", 9123, "main", developer)
	want := []githubapi.ApprovalRule{
		{Approvals: 1, Bypass: true},
		{Ruleset: "Require approvals", RulesetID: 7, Approvals: 2},
		{Ruleset: "Narrow bypass", RulesetID: 8, Approvals: 1, Bypass: true},
		{Ruleset: "Organization approvals", RulesetID: 9, Approvals: 1, Bypass: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("BranchApprovalRules(main) = %+v, %v, want %+v", got, err, want)
	}
	for _, read := range []string{"/repos/acme/widgets/rulesets/7?includes_parents=true", "/repos/acme/widgets/rulesets/9?includes_parents=true"} {
		found := false
		for _, path := range paths {
			found = found || path == read
		}
		if !found {
			t.Errorf("reads = %q, want %s, which includes the rulesets of the organization", paths, read)
		}
	}
	if got, err := client.BranchApprovalRules(ctx, "installation-token", "acme", "widgets", 9123, "main", 55); err != nil || !got[0].Bypass {
		t.Errorf("BranchApprovalRules(main) for App 55 = %+v, %v, want the classic protection bypassed", got, err)
	}
	if got, err := client.BranchApprovalRules(ctx, "installation-token", "acme", "widgets", 9123, "main", 56); err != nil || got[0].Bypass {
		t.Errorf("BranchApprovalRules(main) for App 56 = %+v, %v, want the classic protection not bypassed", got, err)
	}
	if got, err := client.BranchApprovalRules(ctx, "installation-token", "acme", "widgets", 9123, "release", developer); err != nil || len(got) != 0 {
		t.Errorf("BranchApprovalRules(release) = %+v, %v, want none for a branch without protection or rules", got, err)
	}
	var permission *githubapi.PermissionError
	if _, err := client.BranchApprovalRules(ctx, "installation-token", "acme", "widgets", 9123, "locked", developer); !errors.As(err, &permission) {
		t.Errorf("BranchApprovalRules(locked) error = %v, want the PermissionError of the protection read", err)
	}
}

// A rule that requires only a code owner's approving review, with no count
// of approving reviews, is an approval rule too, in classic protection and
// in a ruleset.
func TestAPIClientReadsACodeOwnerReviewAsAnApprovalRule(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/repos/acme/widgets/branches/main/protection":
			_, _ = fmt.Fprint(writer, `{"required_pull_request_reviews":{"required_approving_review_count":0,"require_code_owner_reviews":true}}`)
		case "/repos/acme/widgets/rules/branches/main":
			_, _ = fmt.Fprint(writer, `[{"type":"pull_request","ruleset_id":12,"parameters":{"required_approving_review_count":0,"require_code_owner_review":true}}]`)
		case "/repos/acme/widgets/rulesets/12":
			_, _ = fmt.Fprint(writer, `{"id":12,"name":"Code owners","current_user_can_bypass":"never"}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	got, err := client.BranchApprovalRules(context.Background(), "installation-token", "acme", "widgets", 9123, "main", 101)
	want := []githubapi.ApprovalRule{{CodeOwners: true}, {Ruleset: "Code owners", RulesetID: 12, CodeOwners: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("BranchApprovalRules(main) = %+v, %v, want %+v", got, err, want)
	}
}
