package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// activity is one activity of refs/heads/main as GitHub's repository
// activity serves it.
func activity(id int64, before, after, timestamp, kind string) string {
	return fmt.Sprintf(`{"id":%d,"node_id":"PSH_%d","before":%q,"after":%q,"ref":"refs/heads/main","timestamp":%q,"activity_type":%q,"actor":{"login":"octocat","id":1}}`,
		id, id, before, after, timestamp, kind)
}

// A github_checks Stage on the default branch reads the branch's activity
// to tell its head when the activation started (M7-Q66): newest first,
// across pages that GitHub links by the repository's ID, up to and
// including the newest change at or before the time.
func TestAPIClientListsBranchActivityBackToATime(t *testing.T) {
	const (
		first  = "1111111111111111111111111111111111111111"
		second = "2222222222222222222222222222222222222222"
		third  = "3333333333333333333333333333333333333333"
		fourth = "4444444444444444444444444444444444444444"
	)
	var server *httptest.Server
	pages := 0
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		pages++
		query := request.URL.Query()
		if request.Method != http.MethodGet || query.Get("ref") != "refs/heads/main" || query.Get("per_page") != "100" {
			t.Errorf("request = %s %s?%s", request.Method, request.URL.Path, request.URL.RawQuery)
		}
		switch {
		case request.URL.Path == "/repos/acme/widgets/activity" && query.Get("after") == "":
			writer.Header().Set("Link", fmt.Sprintf(`<%s/repositories/42/activity?ref=refs%%2Fheads%%2Fmain&per_page=100&after=Y3Vyc29yOjI>; rel="next"`, server.URL))
			_, _ = fmt.Fprintf(writer, "[%s]", activity(4, third, fourth, "2026-12-21T12:10:00Z", "pr_merge"))
		case request.URL.Path == "/repositories/42/activity" && query.Get("after") == "Y3Vyc29yOjI":
			writer.Header().Set("Link", fmt.Sprintf(`<%s/repositories/42/activity?ref=refs%%2Fheads%%2Fmain&per_page=100&after=Y3Vyc29yOjM>; rel="next"`, server.URL))
			_, _ = fmt.Fprintf(writer, "[%s,%s]", activity(3, second, third, "2026-12-21T12:05:00Z", "push"), activity(2, first, second, "2026-12-21T12:00:00Z", "force_push"))
		default:
			t.Errorf("unexpected page %s?%s, after the change at the time", request.URL.Path, request.URL.RawQuery)
			_, _ = fmt.Fprint(writer, "[]")
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}

	since := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	activities, err := client.ListBranchActivity(context.Background(), "installation-token", "acme", "widgets", 42, "main", since)
	if err != nil {
		t.Fatalf("ListBranchActivity() error = %v", err)
	}
	if len(activities) != 3 || activities[0].After != fourth || activities[2].Before != first || activities[2].ActivityType != "force_push" || !activities[2].Timestamp.Equal(since) || pages != 2 {
		t.Errorf("ListBranchActivity() = %#v after %d pages, want the three changes since the one at the time, in two pages", activities, pages)
	}

	// A branch without a change that old yields all of its changes.
	empty := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(writer, "[%s]", activity(4, third, fourth, "2026-12-21T12:10:00Z", "push"))
	}))
	defer empty.Close()
	client, err = githubapi.NewAPIClient(empty.Client(), empty.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	if activities, err := client.ListBranchActivity(context.Background(), "installation-token", "acme", "widgets", 42, "main", since); err != nil || len(activities) != 1 {
		t.Errorf("ListBranchActivity() of newer changes only = %#v, %v, want the one change", activities, err)
	}
}

func TestAPIClientRejectsInvalidBranchActivity(t *testing.T) {
	const (
		first  = "1111111111111111111111111111111111111111"
		second = "2222222222222222222222222222222222222222"
	)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, body := range map[string]string{
		"another branch":  "[" + strings.Replace(activity(1, first, second, "2026-12-21T12:00:00Z", "push"), "refs/heads/main", "refs/heads/other", 1) + "]",
		"an unknown type": "[" + activity(1, first, second, "2026-12-21T12:00:00Z", "rebase") + "]",
		"a short commit":  "[" + activity(1, "main", second, "2026-12-21T12:00:00Z", "push") + "]",
		"no time":         `[{"id":1,"node_id":"PSH_1","before":"` + first + `","after":"` + second + `","ref":"refs/heads/main","activity_type":"push"}]`,
		"no list":         `{"message":"ok"}`,
		"oldest first":    "[" + activity(1, first, second, "2026-12-21T12:00:00Z", "push") + "," + activity(2, second, first, "2026-12-21T12:01:00Z", "push") + "]",
		"a duplicate":     "[" + activity(1, first, second, "2026-12-21T12:01:00Z", "push") + "," + activity(1, first, second, "2026-12-21T12:00:00Z", "push") + "]",
	} {
		invalid := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(writer, body) }))
		client, err := githubapi.NewAPIClient(invalid.Client(), invalid.URL)
		if err != nil {
			t.Fatalf("NewAPIClient() error = %v", err)
		}
		if _, err := client.ListBranchActivity(context.Background(), "token", "acme", "widgets", 42, "main", since); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
			t.Errorf("ListBranchActivity() with %s error = %v, want ErrInvalidAPIResponse", name, err)
		}
		invalid.Close()
	}
	client, err := githubapi.NewAPIClient(http.DefaultClient, "https://api.github.com")
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	if _, err := client.ListBranchActivity(context.Background(), "token", "acme", "widgets", 42, "bad..branch", since); err == nil {
		t.Error("ListBranchActivity() of an invalid branch name succeeded, want an error")
	}
	if _, err := client.ListBranchActivity(context.Background(), "token", "acme", "widgets", 0, "main", since); !errors.Is(err, githubapi.ErrInvalidRepositoryID) {
		t.Errorf("ListBranchActivity() without a repository ID error = %v, want ErrInvalidRepositoryID", err)
	}
}

// A continuation of the activity must stay on the same repository, by its
// name or its ID, the same endpoint, and the same query but its cursor: the
// client refuses any other link without following it, though the page
// behind it would continue the activity validly.
func TestAPIClientRefusesForeignActivityContinuations(t *testing.T) {
	const (
		first  = "1111111111111111111111111111111111111111"
		second = "2222222222222222222222222222222222222222"
		third  = "3333333333333333333333333333333333333333"
	)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, link := range map[string]string{
		"another branch":               "/repos/acme/widgets/activity?ref=refs%2Fheads%2Fother&per_page=100&after=x",
		"another page size":            "/repos/acme/widgets/activity?ref=refs%2Fheads%2Fmain&per_page=50&after=x",
		"another query parameter":      "/repos/acme/widgets/activity?ref=refs%2Fheads%2Fmain&per_page=100&actor=octocat&after=x",
		"another repository by its ID": "/repositories/43/activity?ref=refs%2Fheads%2Fmain&per_page=100&after=x",
		"another repository by name":   "/repos/acme/other/activity?ref=refs%2Fheads%2Fmain&per_page=100&after=x",
		"another endpoint":             "/repos/acme/widgets/events?ref=refs%2Fheads%2Fmain&per_page=100&after=x",
	} {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/repos/acme/widgets/activity" && request.URL.Query().Get("after") == "" {
				writer.Header().Set("Link", "<"+link+`>; rel="next"`)
				_, _ = fmt.Fprintf(writer, "[%s]", activity(2, second, third, "2026-12-21T12:00:00Z", "push"))
				return
			}
			t.Errorf("%s: the client followed the refused continuation %s?%s", name, request.URL.Path, request.URL.RawQuery)
			_, _ = fmt.Fprintf(writer, "[%s]", activity(1, first, second, "2026-11-21T12:00:00Z", "push"))
		}))
		client, err := githubapi.NewAPIClient(server.Client(), server.URL)
		if err != nil {
			t.Fatalf("NewAPIClient() error = %v", err)
		}
		if _, err := client.ListBranchActivity(context.Background(), "token", "acme", "widgets", 42, "main", since); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
			t.Errorf("ListBranchActivity() with %s error = %v, want ErrInvalidAPIResponse", name, err)
		}
		server.Close()
	}
}
