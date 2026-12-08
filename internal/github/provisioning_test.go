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

func TestAPIClientGetsRepositoryAndVerifiesIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.EscapedPath() != "/repos/acme/widgets" {
			t.Errorf("path = %s", request.URL.EscapedPath())
		}
		_, _ = fmt.Fprint(writer, `{"id":9123,"name":"widgets","full_name":"acme/widgets","owner":{"login":"acme"}}`)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}

	repository, err := client.GetRepository(context.Background(), "installation-token", "acme", "widgets")
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	if repository.ID != 9123 || repository.Owner != "acme" || repository.Name != "widgets" {
		t.Errorf("repository = %#v", repository)
	}

	mismatch := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(writer, `{"id":9999,"name":"widgets","full_name":"acme/widgets","owner":{"login":"acme"}}`)
	}))
	defer mismatch.Close()
	mismatchClient, err := githubapi.NewAPIClient(mismatch.Client(), mismatch.URL)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := mismatchClient.GetRepository(context.Background(), "installation-token", "acme", "widgets")
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	if observed.ID == 9123 {
		t.Errorf("mismatched repository ID was not observable: %#v", observed)
	}
}

func TestAPIClientGetsRepositoryByIDAfterRename(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/repositories/9123" {
			t.Errorf("request = %s %s, want GET /repositories/9123", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer installation-token" {
			t.Errorf("authorization = %q, want installation token", request.Header.Get("Authorization"))
		}
		_, _ = fmt.Fprint(writer, `{"id":9123,"name":"renamed","full_name":"acme/renamed","owner":{"login":"acme"}}`)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := client.GetRepositoryByID(context.Background(), "installation-token", 9123)
	if err != nil || observed.ID != 9123 || observed.Owner != "acme" || observed.Name != "renamed" {
		t.Errorf("GetRepositoryByID() = (%#v, %v), want renamed repository", observed, err)
	}
}

func TestAPIClientRejectsMismatchedRepositoryByID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(writer, `{"id":9999,"name":"widgets","full_name":"acme/widgets","owner":{"login":"acme"}}`)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.GetRepositoryByID(context.Background(), "installation-token", 9123); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
		t.Errorf("GetRepositoryByID() error = %v, want mismatched identity rejection", err)
	}
}
