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
