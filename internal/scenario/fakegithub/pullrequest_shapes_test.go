package fakegithub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// rawPullRequests reads the JSON objects that GET path returns: one object,
// or each of a list.
func (fixture *fixture) rawPullRequests(endpoint string) []map[string]any {
	fixture.t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fixture.fake.URL()+path(endpoint), nil)
	fixture.must(err)
	request.Header.Set("Authorization", "Bearer "+fixture.token)
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := http.DefaultClient.Do(request)
	fixture.must(err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		fixture.t.Fatalf("GET %s = %d, want 200", endpoint, response.StatusCode)
	}
	var raw json.RawMessage
	fixture.must(json.NewDecoder(response.Body).Decode(&raw))
	var list []map[string]any
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var one map[string]any
	fixture.must(json.Unmarshal(raw, &one))
	return []map[string]any{one}
}

// The list endpoint returns GitHub's pull-request-simple shape: a merged Pull
// Request is told by merged_at, and the shape has no merged field. The single
// Pull Request endpoint keeps the full shape, with merged.
func TestThePullRequestListHasTheSimpleShape(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("maintainer", fakegithub.Write)
	opened, _ := openPullRequest(fixture)
	listed := func() map[string]any {
		t.Helper()
		pulls := fixture.rawPullRequests("/pulls?state=all&head=" + owner + ":omnigrex/issue-1")
		if len(pulls) != 1 {
			t.Fatalf("listed Pull Requests = %v, want one", pulls)
		}
		return pulls[0]
	}
	if pull := listed(); pull["merged_at"] != nil {
		t.Errorf("listed open Pull Request merged_at = %v, want null", pull["merged_at"])
	}
	fixture.must(fixture.fake.MergePullRequest(alice, opened.Number))
	pull := listed()
	if _, found := pull["merged"]; found {
		t.Errorf("listed Pull Request = %v, want no merged field", pull)
	}
	if at, ok := pull["merged_at"].(string); !ok || at == "" || pull["state"] != "closed" {
		t.Errorf("listed merged Pull Request = %v, want closed with merged_at", pull)
	}
	single := fixture.rawPullRequests(fmt.Sprintf("/pulls/%d", opened.Number))[0]
	if single["merged"] != true || single["merged_at"] == nil {
		t.Errorf("single Pull Request = %v, want merged true and merged_at", single)
	}
}
