package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// ciRepositoryID is the GitHub ID of acme/widgets in the CI pagination
// tests.
const ciRepositoryID = 9123

// GitHub links the next page of a repository's collections by the
// repository's ID, not its name: the first page of
// /repos/acme/widgets/commits/<sha>/check-runs links
// /repositories/<id>/commits/<sha>/check-runs?...&page=2. Every CI evidence
// read follows such a link of its own repository to the end of the
// collection.
func TestCIReadsFollowPagesLinkedByTheRepositoryID(t *testing.T) {
	byID := fmt.Sprintf("/repositories/%d", ciRepositoryID)
	// pages are the two pages of each collection: the first by the
	// repository's name, linking the second by its ID.
	pages := map[string][2]string{
		"/commits/" + ciHeadSHA + "/check-runs": {
			fmt.Sprintf(`{"total_count":2,"check_runs":[{"id":501,"node_id":"CR_501","name":"test","head_sha":%q,"status":"in_progress","conclusion":null,"html_url":"https://github.test/acme/widgets/runs/501"}]}`, ciHeadSHA),
			fmt.Sprintf(`{"total_count":2,"check_runs":[{"id":502,"node_id":"CR_502","name":"lint","head_sha":%q,"status":"completed","conclusion":"success","html_url":"https://github.test/acme/widgets/runs/502","completed_at":"2026-10-06T11:00:00Z"}]}`, ciHeadSHA),
		},
		"/commits/" + ciHeadSHA + "/check-suites": {
			fmt.Sprintf(`{"total_count":2,"check_suites":[{"id":801,"node_id":"CS_801","head_sha":%q,"status":"queued","conclusion":null}]}`, ciHeadSHA),
			fmt.Sprintf(`{"total_count":2,"check_suites":[{"id":802,"node_id":"CS_802","head_sha":%q,"status":"completed","conclusion":"success"}]}`, ciHeadSHA),
		},
		"/commits/" + ciHeadSHA + "/statuses": {
			fmt.Sprintf(`[{"id":1,"node_id":"CS_1","context":"legacy","state":"success","url":"https://api.github.test/repos/acme/widgets/statuses/%s","created_at":"2026-10-06T10:00:00Z","updated_at":"2026-10-06T10:00:00Z"}]`, ciHeadSHA),
			fmt.Sprintf(`[{"id":2,"node_id":"CS_2","context":"docs","state":"pending","url":"https://api.github.test/repos/acme/widgets/statuses/%s","created_at":"2026-10-06T11:00:00Z","updated_at":"2026-10-06T11:00:00Z"}]`, ciHeadSHA),
		},
		"/actions/runs": {
			fmt.Sprintf(`{"total_count":2,"workflow_runs":[{"id":601,"head_sha":%q,"status":"queued","html_url":"https://github.test/run/601","run_number":1,"run_attempt":1}]}`, ciHeadSHA),
			fmt.Sprintf(`{"total_count":2,"workflow_runs":[{"id":602,"head_sha":%q,"status":"queued","html_url":"https://github.test/run/602","run_number":2,"run_attempt":1}]}`, ciHeadSHA),
		},
		"/actions/runs/601/jobs": {
			fmt.Sprintf(`{"total_count":2,"jobs":[{"id":701,"run_id":601,"run_attempt":1,"head_sha":%q,"name":"build","status":"queued","html_url":"https://github.test/job/701"}]}`, ciHeadSHA),
			fmt.Sprintf(`{"total_count":2,"jobs":[{"id":702,"run_id":601,"run_attempt":1,"head_sha":%q,"name":"test","status":"queued","html_url":"https://github.test/job/702"}]}`, ciHeadSHA),
		},
		"/check-runs/501/annotations": {
			`[{"path":"a.go","start_line":1,"end_line":1,"annotation_level":"failure","message":"first"}]`,
			`[{"path":"b.go","start_line":2,"end_line":2,"annotation_level":"warning","message":"second"}]`,
		},
		"/rules/branches/main": {
			`[{"type":"required_status_checks","ruleset_id":1,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets","parameters":{"required_status_checks":[{"context":"build"}],"strict_required_status_checks_policy":false}}]`,
			`[{"type":"pull_request","ruleset_id":2,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets","parameters":{"required_approving_review_count":1,"require_code_owner_review":false}}]`,
		},
	}
	client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/widgets/check-runs/501":
			fmt.Fprintf(w, `{"id":501,"node_id":"CR_501","name":"build","head_sha":%q,"status":"completed","conclusion":"failure","html_url":"https://github.test/run","completed_at":"2026-10-06T10:00:00Z","output":{"title":"Build failed","summary":"2 failures"}}`, ciHeadSHA)
			return
		case "/repos/acme/widgets/actions/runs/601":
			fmt.Fprintf(w, `{"id":601,"head_sha":%q,"status":"queued","html_url":"https://github.test/run/601","run_number":1,"run_attempt":1}`, ciHeadSHA)
			return
		case "/repos/acme/widgets/branches/main":
			fmt.Fprintf(w, `{"name":"main","protected":false,"commit":{"sha":%q}}`, ciHeadSHA)
			return
		case "/repos/acme/widgets/branches/main/protection":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Branch not protected"}`)
			return
		case "/repos/acme/widgets/rulesets/2":
			fmt.Fprint(w, `{"id":2,"name":"reviews","current_user_can_bypass":"never"}`)
			return
		}
		for rest, page := range pages {
			switch {
			case r.URL.Path == "/repos/acme/widgets"+rest && r.URL.Query().Get("page") == "":
				next := r.URL.Query()
				next.Set("page", "2")
				w.Header().Set("Link", fmt.Sprintf(`<http://%s%s%s?%s>; rel="next"`, r.Host, byID, rest, next.Encode()))
				fmt.Fprint(w, page[0])
				return
			case r.URL.Path == byID+rest && r.URL.Query().Get("page") == "2":
				fmt.Fprint(w, page[1])
				return
			}
		}
		t.Errorf("unexpected request %s?%s", r.URL.Path, r.URL.RawQuery)
		http.NotFound(w, r)
	}))
	defer done()
	ctx := context.Background()

	checks, err := client.GetCheckRuns(ctx, "token", "acme", "widgets", ciRepositoryID, ciHeadSHA)
	if err != nil || len(checks) != 2 || checks[0].ID != 501 || checks[1].ID != 502 {
		t.Errorf("GetCheckRuns() = %+v, %v, want check runs 501 and 502 of both pages", checks, err)
	}
	suites, err := client.GetCheckSuites(ctx, "token", "acme", "widgets", ciRepositoryID, ciHeadSHA)
	if err != nil || len(suites) != 2 || suites[0].ID != 801 || suites[1].ID != 802 {
		t.Errorf("GetCheckSuites() = %+v, %v, want check suites 801 and 802 of both pages", suites, err)
	}
	statuses, err := client.GetCommitStatuses(ctx, "token", "acme", "widgets", ciRepositoryID, ciHeadSHA)
	if err != nil || len(statuses) != 2 || statuses[0].ID != 1 || statuses[1].ID != 2 {
		t.Errorf("GetCommitStatuses() = %+v, %v, want statuses 1 and 2 of both pages", statuses, err)
	}
	runs, err := client.ListWorkflowRunsForHead(ctx, "token", "acme", "widgets", ciHeadSHA, "", ciRepositoryID)
	if err != nil || len(runs.Runs) != 2 || runs.Runs[0].ID+runs.Runs[1].ID != 601+602 {
		t.Errorf("ListWorkflowRunsForHead() = %+v, %v, want runs 601 and 602 of both pages", runs, err)
	}
	detail, err := client.GetWorkflowRunDetail(ctx, "token", "acme", "widgets", 601, 0, "", ciRepositoryID, ciHeadSHA)
	if err != nil || len(detail.Jobs) != 2 || detail.Jobs[0].ID+detail.Jobs[1].ID != 701+702 {
		t.Errorf("GetWorkflowRunDetail() = %+v, %v, want jobs 701 and 702 of both pages", detail, err)
	}
	diagnostics, err := client.GetCheckRunDiagnostics(ctx, "token", "acme", "widgets", 501, "", ciRepositoryID, ciHeadSHA)
	if err != nil || len(diagnostics.Annotations) != 2 || diagnostics.Annotations[0].Message != "first" || diagnostics.Annotations[1].Message != "second" {
		t.Errorf("GetCheckRunDiagnostics() = %+v, %v, want the annotations of both pages", diagnostics, err)
	}
	// The status-check rule is on the first page of the branch's rules, and
	// the approving-review rule on the second.
	inventory := client.DiscoverRequiredCI(ctx, "token", "acme", "widgets", ciRepositoryID, "main")
	if len(inventory.Failures) != 0 || len(inventory.Requirements) != 1 || inventory.Requirements[0].Context != "build" {
		t.Errorf("DiscoverRequiredCI() = %+v, want the required check build and both pages of the branch's rules read", inventory)
	}
	approvals, err := client.BranchApprovalRules(ctx, "token", "acme", "widgets", ciRepositoryID, "main", 101)
	if err != nil || len(approvals) != 1 || approvals[0].RulesetID != 2 || approvals[0].Approvals != 1 {
		t.Errorf("BranchApprovalRules() = %+v, %v, want the approving-review rule of the second page", approvals, err)
	}
}

// A continuation by ID is followed only to the same collection of the same
// repository: another repository's ID or name, another path, or another
// query is refused as an inconsistent response and never requested.
func TestCIReadsRefuseContinuationsOutsideTheCollection(t *testing.T) {
	first := "/repos/acme/widgets/commits/" + ciHeadSHA + "/check-runs"
	const otherSHA = "fedcba9876543210fedcba9876543210fedcba98"
	tests := map[string]string{
		"another repository ID":       fmt.Sprintf("/repositories/%d/commits/%s/check-runs?per_page=100&filter=all&page=2", ciRepositoryID+1, ciHeadSHA),
		"another repository name":     "/repos/acme/foreign/commits/" + ciHeadSHA + "/check-runs?per_page=100&filter=all&page=2",
		"another commit by ID":        fmt.Sprintf("/repositories/%d/commits/%s/check-runs?per_page=100&filter=all&page=2", ciRepositoryID, otherSHA),
		"another collection by ID":    fmt.Sprintf("/repositories/%d/commits/%s/statuses?per_page=100&filter=all&page=2", ciRepositoryID, ciHeadSHA),
		"the repository itself by ID": fmt.Sprintf("/repositories/%d?per_page=100&filter=all&page=2", ciRepositoryID),
		"another query by ID":         fmt.Sprintf("/repositories/%d/commits/%s/check-runs?per_page=100&filter=latest&page=2", ciRepositoryID, ciHeadSHA),
		"an added query by ID":        fmt.Sprintf("/repositories/%d/commits/%s/check-runs?per_page=100&filter=all&check_name=x&page=2", ciRepositoryID, ciHeadSHA),
	}
	for name, continuation := range tests {
		t.Run(name, func(t *testing.T) {
			client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != first || r.URL.Query().Get("page") != "" {
					t.Errorf("the refused continuation %s?%s was requested", r.URL.Path, r.URL.RawQuery)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Link", fmt.Sprintf(`<http://%s%s>; rel="next"`, r.Host, continuation))
				fmt.Fprintf(w, `{"total_count":2,"check_runs":[{"id":501,"node_id":"CR_501","name":"test","head_sha":%q,"status":"in_progress","conclusion":null,"html_url":"https://github.test/acme/widgets/runs/501"}]}`, ciHeadSHA)
			}))
			defer done()
			checks, err := client.GetCheckRuns(context.Background(), "token", "acme", "widgets", ciRepositoryID, ciHeadSHA)
			if !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
				t.Errorf("GetCheckRuns() = %+v, %v, want ErrInvalidAPIResponse", checks, err)
			}
		})
	}
}

// A read without the repository's ID could not tell its own continuations
// from another repository's, so it is refused before any request.
func TestCIReadsRequireTheRepositoryID(t *testing.T) {
	client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request %s without a repository ID", r.URL.Path)
		http.NotFound(w, r)
	}))
	defer done()
	ctx := context.Background()
	var configuration *githubapi.ConfigurationError
	if _, err := client.GetCheckRuns(ctx, "token", "acme", "widgets", 0, ciHeadSHA); !errors.As(err, &configuration) || !errors.Is(err, githubapi.ErrInvalidRepositoryID) {
		t.Errorf("GetCheckRuns() without a repository ID error = %v, want ErrInvalidRepositoryID", err)
	}
	if _, err := client.GetCheckSuites(ctx, "token", "acme", "widgets", 0, ciHeadSHA); !errors.Is(err, githubapi.ErrInvalidRepositoryID) {
		t.Errorf("GetCheckSuites() without a repository ID error = %v, want ErrInvalidRepositoryID", err)
	}
	if _, err := client.GetCommitStatuses(ctx, "token", "acme", "widgets", 0, ciHeadSHA); !errors.Is(err, githubapi.ErrInvalidRepositoryID) {
		t.Errorf("GetCommitStatuses() without a repository ID error = %v, want ErrInvalidRepositoryID", err)
	}
	if _, err := client.BranchApprovalRules(ctx, "token", "acme", "widgets", 0, "main", 1); !errors.Is(err, githubapi.ErrInvalidRepositoryID) {
		t.Errorf("BranchApprovalRules() without a repository ID error = %v, want ErrInvalidRepositoryID", err)
	}
	if inventory := client.DiscoverRequiredCI(ctx, "token", "acme", "widgets", 0, "main"); len(inventory.Failures) != 1 || !errors.Is(inventory.Failures[0].Err, githubapi.ErrInvalidRepositoryID) {
		t.Errorf("DiscoverRequiredCI() without a repository ID failures = %+v, want ErrInvalidRepositoryID", inventory.Failures)
	}
}
