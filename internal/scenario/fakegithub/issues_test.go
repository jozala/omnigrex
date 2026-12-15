package fakegithub_test

// M6 slice P5 test support: an App creates an Issue and lists the
// repository's Issues as GitHub's REST API does, with POST and GET
// /repos/{owner}/{repo}/issues, so a scenario can prove that a retried
// Issue creation finds the Issue it created before.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// listedIssue is the part of a listed or created Issue these tests read.
type listedIssue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	User   struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest *struct{} `json:"pull_request"`
}

// call makes one REST call as the developer App and decodes its JSON answer
// into destination, returning the status and the Link header.
func (fixture *fixture) call(method, target string, body any, destination any) (int, string) {
	fixture.t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(body)
		fixture.must(err)
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(context.Background(), method, fixture.fake.URL()+target, reader)
	fixture.must(err)
	request.Header.Set("Authorization", "Bearer "+fixture.token)
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := http.DefaultClient.Do(request)
	fixture.must(err)
	defer response.Body.Close()
	if destination != nil && response.StatusCode < http.StatusBadRequest {
		fixture.must(json.NewDecoder(response.Body).Decode(destination))
	}
	return response.StatusCode, response.Header.Get("Link")
}

func numbersOf(issues []listedIssue) []int {
	numbers := make([]int, 0, len(issues))
	for _, issue := range issues {
		numbers = append(numbers, issue.Number)
	}
	return numbers
}

// An App creates an Issue with its title, body, and labels: the Issue is
// the App bot's, open, with the labels, its creation is one mutation with
// the labels, and the issues.opened delivery, which carries the labels, is
// followed by one issues.labeled delivery per label, as on GitHub.
func TestAppCreatesAnIssueWithLabels(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	source, err := fixture.fake.CreateIssue(alice, "Source", "The request.")
	fixture.must(err)

	var created listedIssue
	status, _ := fixture.call(http.MethodPost, path("/issues"), map[string]any{
		"title": "Implement: Source", "body": "The plan.\n\nPlanned in #1", "labels": []string{"planned", "needs-implementation"},
	}, &created)
	if status != http.StatusCreated || created.Number != source+1 || created.Title != "Implement: Source" || created.Body != "The plan.\n\nPlanned in #1" ||
		created.State != "open" || created.User.Login != developerBot || created.User.Type != "Bot" {
		t.Fatalf("POST /issues = %d %+v, want 201 with the App bot's open Issue #%d", status, created, source+1)
	}
	read, err := fixture.client.GetIssue(context.Background(), fixture.token, owner, repository, created.Number)
	fixture.must(err)
	var labels []string
	for _, label := range read.Labels {
		labels = append(labels, label.Name)
	}
	if read.Body != created.Body || !slices.Equal(labels, []string{"planned", "needs-implementation"}) {
		t.Errorf("GET the created Issue = %+v, want its body and labels", read)
	}
	fixture.deliver()
	requireMutations(t, fixture.fake.Mutations(), []semanticMutation{
		{actorRequest{"alice", http.MethodPost, path("/issues")}, nil},
		{actorRequest{developerBot, http.MethodPost, path("/issues")}, map[string]string{"labels": "planned,needs-implementation"}},
	})
	opened := 0
	for _, delivery := range fixture.inbox.deliveries {
		if delivery.EventName != "issues" || delivery.Action != "opened" {
			continue
		}
		var payload struct {
			Issue  listedIssue `json:"issue"`
			Sender struct {
				Login string `json:"login"`
			} `json:"sender"`
		}
		fixture.must(json.Unmarshal(delivery.Payload, &payload))
		if payload.Issue.Number != created.Number {
			continue
		}
		opened++
		if payload.Sender.Login != developerBot {
			t.Errorf("issues.opened of the created Issue = %s, want the App bot as its sender", delivery.Payload)
		}
		if !strings.Contains(string(delivery.Payload), `"name":"planned"`) {
			t.Errorf("issues.opened of the created Issue does not carry its labels: %s", delivery.Payload)
		}
	}
	labeled := 0
	for _, delivery := range fixture.inbox.deliveries {
		if delivery.EventName == "issues" && delivery.Action == "labeled" {
			labeled++
		}
	}
	if opened != 1 || labeled != 2 {
		t.Errorf("deliveries of the created Issue: %d issues.opened and %d issues.labeled, want 1 and 2", opened, labeled)
	}
}

// GitHub refuses an Issue without a title, with a body over 65,536
// characters, or with fields the fake does not model, and creates nothing.
func TestAppIssueCreationIsValidated(t *testing.T) {
	fixture := newFixture(t)
	for name, body := range map[string]map[string]any{
		"a blank title":      {"title": "  ", "body": "Body"},
		"a body too long":    {"title": "Long", "body": strings.Repeat("ф", 65_537)},
		"an unmodeled field": {"title": "Assigned", "assignees": []string{"alice"}},
	} {
		if status, _ := fixture.call(http.MethodPost, path("/issues"), body, nil); status != http.StatusUnprocessableEntity {
			t.Errorf("%s: POST /issues = %d, want 422", name, status)
		}
	}
	if status, _ := fixture.call(http.MethodPost, path("/issues"), map[string]any{"title": "At the limit", "body": strings.Repeat("ф", 65_536)}, nil); status != http.StatusCreated {
		t.Errorf("POST /issues with a body of 65,536 characters = %d, want 201", status)
	}
	if issues := fixture.fake.Projection().Issues; len(issues) != 1 {
		t.Errorf("Issues = %+v, want only the valid one", issues)
	}
}

// The Issue list filters by state, creator, and labels, includes Pull
// Requests as GitHub's does, sorts by creation newest first unless asked
// otherwise, and pages with a Link header to the next page.
func TestAppListsIssues(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	first, err := fixture.fake.CreateIssue(alice, "First", "By a human.")
	fixture.must(err)
	var byApp listedIssue
	fixture.call(http.MethodPost, path("/issues"), map[string]any{"title": "Second", "body": "By the App.", "labels": []string{"planned"}}, &byApp)
	_, err = fixture.fake.PushBranch(alice, "feature", map[string]string{"FEATURE.md": "feature\n"})
	fixture.must(err)
	pull, err := fixture.fake.OpenPullRequest(alice, "feature", "main", "Feature", "A Pull Request.")
	fixture.must(err)
	closed, err := fixture.fake.CreateIssue(alice, "Closed", "Closed by a human.")
	fixture.must(err)
	fixture.must(fixture.fake.CloseIssue(alice, closed))

	for name, tc := range map[string]struct {
		query string
		want  []int
	}{
		"open by default, newest first": {"", []int{pull, byApp.Number, first}},
		"every state":                   {"?state=all", []int{closed, pull, byApp.Number, first}},
		"closed":                        {"?state=closed", []int{closed}},
		"by the App's bot":              {"?state=all&creator=" + strings.ReplaceAll(developerBot, "[", "%5B"), []int{byApp.Number}},
		"by labels":                     {"?state=all&labels=PLANNED", []int{byApp.Number}},
		"oldest first":                  {"?state=all&sort=created&direction=asc", []int{first, byApp.Number, pull, closed}},
	} {
		var listed []listedIssue
		if status, _ := fixture.call(http.MethodGet, path("/issues")+tc.query, nil, &listed); status != http.StatusOK || !slices.Equal(numbersOf(listed), tc.want) {
			t.Errorf("%s: GET /issues%s = %d %v, want %v", name, tc.query, status, numbersOf(listed), tc.want)
		}
		for _, issue := range listed {
			if (issue.Number == pull) != (issue.PullRequest != nil) {
				t.Errorf("%s: listed #%d has pull_request %t, want it only on the Pull Request", name, issue.Number, issue.PullRequest != nil)
			}
		}
	}

	var page []listedIssue
	status, link := fixture.call(http.MethodGet, path("/issues")+"?state=all&per_page=3", nil, &page)
	if status != http.StatusOK || !slices.Equal(numbersOf(page), []int{closed, pull, byApp.Number}) || !strings.Contains(link, `rel="next"`) {
		t.Fatalf("first page = %d %v with Link %q, want the three newest and a next page", status, numbersOf(page), link)
	}
	next := strings.TrimPrefix(strings.Trim(strings.Split(link, ";")[0], "<>"), fixture.fake.URL())
	status, link = fixture.call(http.MethodGet, next, nil, &page)
	if status != http.StatusOK || !slices.Equal(numbersOf(page), []int{first}) || link != "" {
		t.Errorf("next page %s = %d %v with Link %q, want the oldest and no further page", next, status, numbersOf(page), link)
	}
	if status, _ := fixture.call(http.MethodGet, path("/issues")+"?since=2026-01-01T00:00:00Z", nil, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("GET /issues?since= = %d, want 422 for a parameter the fake does not model", status)
	}
}
