package fakegithub_test

// Phase-two slice V9 (Q17): a human's review may carry inline comments,
// which the fake serves through GitHub's review comment endpoints, and the
// fake records every REST call of an App, read or mutation, so a scenario
// can count the reads a behavior costs.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// getJSON reads path of the repository with the fixture's installation
// token and decodes the answer into target.
func (fixture *fixture) getJSON(path string, target any) int {
	fixture.t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, fixture.fake.URL()+path, nil)
	fixture.must(err)
	request.Header.Set("Authorization", "Bearer "+fixture.token)
	response, err := http.DefaultClient.Do(request)
	fixture.must(err)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusOK {
		fixture.must(json.NewDecoder(response.Body).Decode(target))
	}
	return response.StatusCode
}

func TestAnInlineReviewServesItsCommentsAndRequestsAreRecorded(t *testing.T) {
	fixture := newFixture(t)
	writer := fixture.fake.AddUser("wendy", fakegithub.Write)
	_, err := fixture.fake.PushBranch(writer, "omnigrex/w-1", map[string]string{"greeting.txt": "Hallo!\n"})
	fixture.must(err)
	number, err := fixture.fake.OpenPullRequest(writer, "omnigrex/w-1", "main", "Add a greeting", "Body.")
	fixture.must(err)
	if err := fixture.fake.SubmitInlineReview(writer, number, githubapi.ReviewRequestChanges, "Please use English.", fakegithub.ReviewComment{Path: "greeting.txt"}); err == nil {
		t.Error("SubmitInlineReview() with an incomplete inline comment succeeded")
	}
	fixture.must(fixture.fake.SubmitInlineReview(writer, number, githubapi.ReviewRequestChanges, "Please use English.",
		fakegithub.ReviewComment{Path: "greeting.txt", Line: 1, Body: "Say hello in English here."},
		fakegithub.ReviewComment{Path: "greeting.txt", Line: 1, Body: "And end it with a newline."}))

	reviews, err := fixture.client.ListPullRequestReviews(context.Background(), fixture.token, owner, repository, number)
	fixture.must(err)
	if len(reviews) != 1 || reviews[0].Body != "Please use English." || reviews[0].State != "CHANGES_REQUESTED" {
		t.Fatalf("reviews = %+v, want the one inline review", reviews)
	}
	var single githubapi.Review
	if status := fixture.getJSON(path(fmt.Sprintf("/pulls/%d/reviews/%d", number, reviews[0].ID)), &single); status != http.StatusOK || single.ID != reviews[0].ID || single.Body != "Please use English." {
		t.Errorf("GET of the review = %d %+v, want the review", status, single)
	}
	var ofReview, ofPull []githubapi.ReviewComment
	if status := fixture.getJSON(path(fmt.Sprintf("/pulls/%d/reviews/%d/comments", number, reviews[0].ID)), &ofReview); status != http.StatusOK {
		t.Fatalf("GET of the review's comments = %d", status)
	}
	if status := fixture.getJSON(path(fmt.Sprintf("/pulls/%d/comments", number)), &ofPull); status != http.StatusOK {
		t.Fatalf("GET of the Pull Request's review comments = %d", status)
	}
	for what, comments := range map[string][]githubapi.ReviewComment{"the review's": ofReview, "the Pull Request's": ofPull} {
		var bodies []string
		for _, comment := range comments {
			bodies = append(bodies, comment.Body)
			if comment.Path != "greeting.txt" || comment.User.Login != "wendy" ||
				comment.PullRequestReviewID == nil || *comment.PullRequestReviewID != reviews[0].ID || comment.CommitID != reviews[0].CommitID {
				t.Errorf("%s inline comment = %+v, want wendy's comment on greeting.txt of the review", what, comment)
			}
			// As on GitHub, the list of one review tells no lines and sides.
			if located := what != "the review's"; (comment.Line != nil && *comment.Line == 1 && comment.OriginalLine != nil && comment.Side == "RIGHT") != located || !located && (comment.Line != nil || comment.OriginalLine != nil || comment.Side != "") {
				t.Errorf("%s inline comment = %+v, want its line and side: %t", what, comment, located)
			}
		}
		if want := []string{"Say hello in English here.", "And end it with a newline."}; !slices.Equal(bodies, want) {
			t.Errorf("%s inline comments = %q, want %q in order", what, bodies, want)
		}
	}
	if status := fixture.getJSON(path(fmt.Sprintf("/pulls/%d/reviews/%d", number, reviews[0].ID+1)), &single); status != http.StatusNotFound {
		t.Errorf("GET of a missing review = %d, want 404", status)
	}

	reads := 0
	for _, request := range fixture.fake.Requests() {
		if request.Method == http.MethodGet && request.Path == path(fmt.Sprintf("/pulls/%d/comments", number)) && request.Actor == developerApp+"[bot]" {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("recorded reads of the Pull Request's review comments = %d, want 1: %+v", reads, fixture.fake.Requests())
	}
}
