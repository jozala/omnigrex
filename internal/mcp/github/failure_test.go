package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
)

type diagnosticDoer func(*http.Request) (*http.Response, error)

func (do diagnosticDoer) Do(request *http.Request) (*http.Response, error) { return do(request) }

func TestSuccessfulResponseMetadataDoesNotChangeMutationClassification(t *testing.T) {
	client, err := githubapi.NewAPIClient(diagnosticDoer(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"X-Github-Request-Id": []string{"A41A:2AF0FB:6AAAD0:6A71D9:6ABC2962"}}, Body: io.NopCloser(strings.NewReader(`{"id":0}`))}, nil
	}), "https://github.test")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetIssue(context.Background(), "credential-sentinel", "acme", "widgets", 12)
	if err == nil {
		t.Fatal("expected validation failure")
	}
	var classified mcp.ClassifiedReadFailure
	if !errors.As(newGitHubReadError(err), &classified) {
		t.Fatal("GitHub read failure is not classified")
	}
	read := classified.ReadFailure()
	status := slices.Index(read.Details, any("github_http_status"))
	if read.Code != "github_invalid_response" || status < 0 || status+1 >= len(read.Details) || read.Details[status+1] != 200 {
		t.Fatalf("read = %+v", read)
	}
	mutation := githubMutationFailure(err)
	if mutation.code != "github_dependency_failed" || mutation.httpCode != 0 || mutation.requestID != "" {
		t.Fatalf("mutation changed: %+v", mutation)
	}
	observation := githubObservationFailure(err)
	if observation.httpCode != 0 || observation.requestID != "" {
		t.Fatalf("observation changed: %+v", observation)
	}
}

func TestReadClassificationDiscardsUntrustedDiagnosticValues(t *testing.T) {
	read := readFailure{
		code: "secret-code", stage: "secret-stage", reason: "secret-reason", field: "secret-field", requestID: "secret-header", httpStatus: 999,
	}.classified()
	if read.Code != "unclassified" || read.Stage != "unclassified" || read.Reason != "unclassified" || len(read.Details) != 0 {
		t.Fatalf("untrusted diagnostic values escaped the provider allowlist: %+v", read)
	}
}

// A call again with the same operation_id reads what the first call read, for
// every code.
func TestEveryMutationFailureIsReplayedWithItsFirstMessage(t *testing.T) {
	for code := range mutationMessages {
		failure := mutationFailure{code: code}
		if code == failurePullRequestClosesOpenIssue {
			failure.openIssue = 12
		}
		first := failure.ToolMessage()
		if again, known := failureRecordMessage(failure.Error()); first == "" || !known || again != first {
			t.Errorf("failureRecordMessage(%q) = %q, %t, want the first message %q", failure.Error(), again, known, first)
		}
	}
}

// A record without the number of the Issue is one of an earlier release.
func TestOnlyACanonicalRecordNamesTheIssueThatStaysOpen(t *testing.T) {
	const record = failurePullRequestClosesOpenIssue + " issue=12"
	if message, known := failureRecordMessage(record); !known || strings.Count(message, "#12") != 3 || strings.Contains(message, "%") {
		t.Errorf("failureRecordMessage(%q) = %q, %t, want it to name Issue #12", record, message, known)
	}
	for _, record := range []string{
		failurePullRequestClosesOpenIssue,
		failurePullRequestClosesOpenIssue + " issue=",
		failurePullRequestClosesOpenIssue + " issue=0",
		failurePullRequestClosesOpenIssue + " issue=-12",
		failurePullRequestClosesOpenIssue + " issue=012",
		failurePullRequestClosesOpenIssue + " issue=99999999999999999999",
		failurePullRequestClosesOpenIssue + " issue=12 issue=12",
		failurePullRequestClosesOpenIssue + " issue=12 text",
		"publication_invalid_history issue=12",
	} {
		if message, known := failureRecordMessage(record); known {
			t.Errorf("failureRecordMessage(%q) = %q, want it unknown", record, message)
		}
	}
}
