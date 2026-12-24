package fakegithub_test

// M8 slice S3: mirroring writes the title of an Issue beside its body, and
// goes on when an outage of a part of GitHub ends.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestAnAppUpdatesTheTitleAndTheBodyAtOnce(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Greet", "The original request.")
	fixture.must(err)
	for range 2 {
		if status := fixture.patchIssue(issue, map[string]string{"title": "Greet all", "body": "In Polish."}); status != http.StatusOK {
			t.Fatalf("PATCH of the title and the body = %d, want 200", status)
		}
	}
	if status := fixture.patchIssue(issue, map[string]string{"title": " "}); status != http.StatusUnprocessableEntity {
		t.Errorf("PATCH of a blank title = %d, want 422", status)
	}

	var edits [][]byte
	for _, delivery := range fixture.fake.Deliveries() {
		if delivery.Event == "issues" && delivery.Action == "edited" {
			edits = append(edits, delivery.Payload)
		}
	}
	if len(edits) != 1 {
		t.Fatalf("issues.edited deliveries = %d, want one for the update that changed something", len(edits))
	}
	type from struct {
		From string `json:"from"`
	}
	var payload struct {
		Changes struct{ Title, Body from } `json:"changes"`
		Issue   struct{ Title, Body string }
	}
	fixture.must(json.Unmarshal(edits[0], &payload))
	if payload.Changes.Title.From != "Greet" || payload.Changes.Body.From != "The original request." || payload.Issue.Title != "Greet all" || payload.Issue.Body != "In Polish." {
		t.Errorf("the delivery = %+v, want both texts before and after", payload)
	}
}

func TestAnOutageLastsUntilItEnds(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Greet", "The original request.")
	fixture.must(err)
	end := fixture.fake.InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: path("/issues/1"), Status: http.StatusServiceUnavailable})
	for range 3 {
		if status := fixture.patchIssue(issue, map[string]string{"body": "In Polish."}); status != http.StatusServiceUnavailable {
			t.Errorf("PATCH during the outage = %d, want 503", status)
		}
	}
	if body := fixture.issueBody(issue); body != "The original request." {
		t.Errorf("body = %q, want it unchanged by the refused updates", body)
	}
	end()
	if status := fixture.patchIssue(issue, map[string]string{"body": "In Polish."}); status != http.StatusOK {
		t.Errorf("PATCH after the outage = %d, want 200", status)
	}
}
