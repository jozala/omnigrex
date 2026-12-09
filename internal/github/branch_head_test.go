package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// The coordinator reads the head of a Work Item's existing branch, which a
// Turn without a Change Proposal works on (V5 r2 E5).
func TestAPIClientResolvesABranchHead(t *testing.T) {
	const head = "0123456789abcdef0123456789abcdef01234567"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.EscapedPath() {
		case "/repos/acme/widgets/branches/omnigrex%2Fissue-7":
			_, _ = fmt.Fprintf(writer, `{"name":"omnigrex/issue-7","commit":{"sha":%q}}`, head)
		case "/repos/acme/widgets/branches/omnigrex%2Fissue-8":
			_, _ = fmt.Fprintf(writer, `{"name":"omnigrex/issue-9","commit":{"sha":%q}}`, head)
		case "/repos/acme/widgets/branches/omnigrex%2Fissue-10":
			_, _ = fmt.Fprint(writer, `{"name":"omnigrex/issue-10","commit":{"sha":"main"}}`)
		default:
			writer.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(writer, `{"message":"Branch not found"}`)
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}

	got, err := client.ResolveBranchHead(context.Background(), "installation-token", "acme", "widgets", "omnigrex/issue-7")
	if err != nil || got != head {
		t.Errorf("ResolveBranchHead(omnigrex/issue-7) = %q, %v, want %s", got, err, head)
	}
	_, err = client.ResolveBranchHead(context.Background(), "installation-token", "acme", "widgets", "omnigrex/issue-1")
	var apiError *githubapi.APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusNotFound {
		t.Errorf("ResolveBranchHead of a missing branch: error = %v, want a 404 APIError", err)
	}
	// GitHub redirects a renamed branch to its new name (V5 r3 N5).
	if _, err := client.ResolveBranchHead(context.Background(), "installation-token", "acme", "widgets", "omnigrex/issue-8"); !errors.Is(err, githubapi.ErrBranchRenamed) {
		t.Errorf("ResolveBranchHead of a response naming another branch: error = %v, want ErrBranchRenamed", err)
	}
	if _, err := client.ResolveBranchHead(context.Background(), "installation-token", "acme", "widgets", "omnigrex/issue-10"); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
		t.Errorf("ResolveBranchHead of a response without a commit SHA: error = %v, want ErrInvalidAPIResponse", err)
	}
	if _, err := client.ResolveBranchHead(context.Background(), "installation-token", "acme", "widgets", "bad..ref"); !errors.Is(err, githubapi.ErrInvalidBranch) {
		t.Errorf("ResolveBranchHead of an invalid branch name: error = %v, want ErrInvalidBranch", err)
	}
}
