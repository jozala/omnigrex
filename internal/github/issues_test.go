package github_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

const createdMarker = "<!-- omnigrex:v1 workflow=w operation=o -->"

func TestAPIClientCreatesAnIssueWithItsMarkerAndLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/repos/acme/widgets/issues" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		raw, _ := io.ReadAll(request.Body)
		var payload struct {
			Title  string   `json:"title"`
			Body   string   `json:"body"`
			Labels []string `json:"labels"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Title != "Plan: greet" || payload.Body != "The plan.\n\n"+createdMarker || len(payload.Labels) != 1 || payload.Labels[0] != "planned" {
			t.Errorf("payload = %s", raw)
		}
		writer.WriteHeader(http.StatusCreated)
		response, _ := json.Marshal(map[string]any{
			"id": 9, "node_id": "I_9", "number": 12, "title": payload.Title, "body": payload.Body, "state": "open",
			"html_url": "https://github.test/acme/widgets/issues/12", "user": map[string]any{"id": 3, "login": "omnigrex-developer[bot]"},
		})
		_, _ = writer.Write(response)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.CreateIssue(t.Context(), "token", "acme", "widgets", githubapi.CreateIssueRequest{
		Title: "Plan: greet", Body: "The plan.", Labels: []string{"planned"}, Marker: createdMarker,
	})
	if err != nil || created.Number != 12 {
		t.Fatalf("CreateIssue() = %+v, %v, want Issue #12", created, err)
	}
}

func TestAPIClientRefusesAnIssueGitHubWouldRefuseOrAMismatchedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(writer, `{"id":9,"node_id":"I_9","number":12,"title":"another title","body":"x","state":"open","html_url":"https://github.test/acme/widgets/issues/12"}`)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var configuration *githubapi.ConfigurationError
	for name, request := range map[string]githubapi.CreateIssueRequest{
		"a blank title":    {Title: " ", Marker: createdMarker},
		"an invalid label": {Title: "t", Labels: []string{""}, Marker: createdMarker},
		"a broken marker":  {Title: "t", Marker: "<!-- a --> <!-- b -->"},
	} {
		if _, err := client.CreateIssue(t.Context(), "token", "acme", "widgets", request); !errors.As(err, &configuration) {
			t.Errorf("%s: CreateIssue() error = %v, want a configuration error", name, err)
		}
	}
	if _, err := client.CreateIssue(t.Context(), "token", "acme", "widgets", githubapi.CreateIssueRequest{Title: "t", Marker: createdMarker}); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
		t.Errorf("CreateIssue() with a mismatched response error = %v, want an invalid response", err)
	}
}

// listedIssue is an Issue, or with pull a Pull Request, as GitHub lists it.
func listedIssue(number int, pull bool) string {
	kind := "issues"
	if pull {
		kind = "pull"
	}
	return fmt.Sprintf(`{"id":%d,"node_id":"I_%d","number":%d,"title":"t","body":"b","state":"open","html_url":"https://github.test/acme/widgets/%s/%d","user":{"login":"octocat"},"created_at":"2026-12-15T10:00:00Z"}`, number, number, number, kind, number)
}

func TestAPIClientVisitsTheNewestIssuesAcrossPagesUntilTheVisitStops(t *testing.T) {
	var server *httptest.Server
	pages := 0
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		pages++
		query := request.URL.Query()
		if request.Method != http.MethodGet || request.URL.Path != "/repos/acme/widgets/issues" || query.Get("state") != "all" ||
			query.Get("sort") != "created" || query.Get("direction") != "desc" || query.Get("per_page") != "100" || query.Has("creator") {
			t.Errorf("request = %s %s?%s", request.Method, request.URL.Path, request.URL.RawQuery)
		}
		switch query.Get("page") {
		case "":
			writer.Header().Set("Link", fmt.Sprintf(`<%s/repositories/1/issues?page=2>; rel="next"`, server.URL))
			_, _ = fmt.Fprintf(writer, "[%s,%s]", listedIssue(9, false), listedIssue(8, true))
		default:
			t.Errorf("page %s requested after the visit stopped", query.Get("page"))
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var visited []int
	err = client.VisitNewestIssues(t.Context(), "token", "acme", "widgets", func(issue githubapi.Issue) bool {
		visited = append(visited, issue.Number)
		return issue.Number > 8
	})
	if err != nil || len(visited) != 2 || visited[0] != 9 || visited[1] != 8 || pages != 1 {
		t.Fatalf("VisitNewestIssues() visited %v in %d pages, error %v; want 9 and the Pull Request 8 in one page", visited, pages, err)
	}
}

func TestAPIClientVisitsEveryPageOfTheNewestIssues(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/repositories/1/issues" {
			_, _ = fmt.Fprintf(writer, "[%s]", listedIssue(1, false))
			return
		}
		writer.Header().Set("Link", fmt.Sprintf(`<%s/repositories/1/issues?page=2>; rel="next"`, server.URL))
		_, _ = fmt.Fprintf(writer, "[%s]", listedIssue(2, false))
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var visited []int
	if err := client.VisitNewestIssues(t.Context(), "token", "acme", "widgets", func(issue githubapi.Issue) bool {
		visited = append(visited, issue.Number)
		return true
	}); err != nil || len(visited) != 2 || visited[0] != 2 || visited[1] != 1 {
		t.Fatalf("VisitNewestIssues() visited %v, error %v; want 2 and then 1", visited, err)
	}
}

// A page boundary that moves while Issues are created lists an Issue
// again on the next page; it is visited once.
func TestAPIClientVisitsARepeatedIssueOnce(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/repositories/1/issues" {
			_, _ = fmt.Fprintf(writer, "[%s,%s]", listedIssue(2, false), listedIssue(1, false))
			return
		}
		writer.Header().Set("Link", fmt.Sprintf(`<%s/repositories/1/issues?page=2>; rel="next"`, server.URL))
		_, _ = fmt.Fprintf(writer, "[%s,%s]", listedIssue(3, false), listedIssue(2, false))
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var visited []int
	if err := client.VisitNewestIssues(t.Context(), "token", "acme", "widgets", func(issue githubapi.Issue) bool {
		visited = append(visited, issue.Number)
		return true
	}); err != nil || len(visited) != 3 || visited[0] != 3 || visited[1] != 2 || visited[2] != 1 {
		t.Fatalf("VisitNewestIssues() visited %v, error %v; want 3, 2, and 1 once each", visited, err)
	}
}

func TestAPIClientRefusesAListedIssueOfAnotherRepositoryOrWithoutItsCreation(t *testing.T) {
	for name, page := range map[string]string{
		"another repository": `[{"id":1,"node_id":"I_1","number":1,"html_url":"https://github.test/acme/other/issues/1","created_at":"2026-12-15T10:00:00Z"}]`,
		"no creation time":   `[{"id":1,"node_id":"I_1","number":1,"html_url":"https://github.test/acme/widgets/issues/1"}]`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(writer, page)
		}))
		client, err := githubapi.NewAPIClient(server.Client(), server.URL)
		if err != nil {
			t.Fatal(err)
		}
		err = client.VisitNewestIssues(t.Context(), "token", "acme", "widgets", func(githubapi.Issue) bool { return true })
		server.Close()
		if !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
			t.Errorf("%s: VisitNewestIssues() error = %v, want an invalid response", name, err)
		}
	}
}

// M7 slice S2 (M7-Q64): a sub-issue is added by the Issue's ID, not its
// number, and GitHub's refusal is returned as its APIError.
func TestAPIClientAddsASubIssueByItsID(t *testing.T) {
	refuse := false
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/repos/acme/widgets/issues/1/sub_issues" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		raw, _ := io.ReadAll(request.Body)
		if string(raw) != `{"sub_issue_id":9}` {
			t.Errorf("payload = %s", raw)
		}
		if refuse {
			writer.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = fmt.Fprint(writer, `{"message":"Validation Failed"}`)
			return
		}
		writer.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(writer, `{"id":1,"number":1}`)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.AddSubIssue(t.Context(), "token", "acme", "widgets", 1, 9); err != nil {
		t.Fatalf("AddSubIssue() error = %v", err)
	}
	refuse = true
	var apiError *githubapi.APIError
	if err := client.AddSubIssue(t.Context(), "token", "acme", "widgets", 1, 9); !errors.As(err, &apiError) || apiError.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("AddSubIssue() of a refused sub-issue error = %v, want its 422 APIError", err)
	}
	var configuration *githubapi.ConfigurationError
	if err := client.AddSubIssue(t.Context(), "token", "acme", "widgets", 1, 0); !errors.As(err, &configuration) {
		t.Errorf("AddSubIssue() without a sub-issue ID error = %v, want a ConfigurationError", err)
	}
}
