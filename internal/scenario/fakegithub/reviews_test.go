package fakegithub_test

// M8 slice S5: the fake models what recorded Reviews need of GitHub: inline
// comments of an App's review and on line ranges, dismissals, and the
// patches that an App's inline comments are checked against.

import (
	"net/http"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestReviewsCarryInlineCommentsAndAreDismissed(t *testing.T) {
	fixture := newFixture(t)
	writer := fixture.fake.AddUser("wendy", fakegithub.Write)
	_, err := fixture.fake.PushBranch(writer, "omnigrex/w-1", map[string]string{"greeting.txt": "Hello!\nWelcome!\n"})
	fixture.must(err)
	number, err := fixture.fake.OpenPullRequest(writer, "omnigrex/w-1", "main", "Add a greeting", "Body.")
	fixture.must(err)
	files := func() []githubapi.PullRequestFile {
		t.Helper()
		files, err := fixture.client.ListPullRequestFiles(t.Context(), fixture.token, owner, repository, number)
		fixture.must(err)
		if len(files) != 1 || files[0].Filename != "greeting.txt" {
			t.Fatalf("files = %+v, want greeting.txt", files)
		}
		return files
	}
	if patch := files()[0].Patch; patch != nil {
		t.Errorf("patch = %q, want none before ReportPatches", *patch)
	}
	fixture.fake.ReportPatches()
	if patch := files()[0].Patch; patch == nil || *patch != "@@ -0,0 +1,2 @@\n+Hello!\n+Welcome!" {
		t.Errorf("patch = %v, want the two added lines", patch)
	}

	for name, comment := range map[string]fakegithub.ReviewComment{
		"a range that ends before it starts": {Path: "greeting.txt", StartLine: 2, Line: 1, Body: "Which lines?"},
		"no side of the diff":                {Path: "greeting.txt", Line: 1, Side: "MIDDLE", Body: "Which side?"},
		"a line of a whole file":             {Path: "greeting.txt", SubjectType: "file", Line: 2, Body: "Which one?"},
		"no side for its start":              {Path: "greeting.txt", StartLine: 1, StartSide: "MIDDLE", Line: 2, Body: "Which side?"},
	} {
		if err := fixture.fake.BotReview(developerApp, number, "COMMENT", "Remarks.", comment); err == nil {
			t.Errorf("BotReview() with %s succeeded", name)
		}
	}
	head, _ := fixture.fake.Branch("omnigrex/w-1")
	submitted, err := fixture.client.SubmitReview(t.Context(), fixture.token, owner, repository, number, githubapi.ReviewRequest{
		CommitID: head, Event: githubapi.ReviewRequestChanges, Body: "Please use one line.",
		Comments: []githubapi.ReviewCommentRequest{{Path: "greeting.txt", StartLine: 1, StartSide: "RIGHT", Line: 2, Side: "RIGHT", Body: "Join these."}},
	})
	fixture.must(err)
	comments, err := fixture.client.ListPullRequestReviewComments(t.Context(), fixture.token, owner, repository, number, submitted.ID)
	fixture.must(err)
	if len(comments) != 1 || comments[0].StartLine == nil || *comments[0].StartLine != 1 || comments[0].Line == nil || *comments[0].Line != 2 || comments[0].Side != "RIGHT" || comments[0].Body != "Join these." {
		t.Errorf("inline comments = %+v, want the one on lines 1 to 2", comments)
	}

	// GitHub reports line 1 for a comment on a whole file, and its subject.
	fixture.must(fixture.fake.BotReview(developerApp, number, "COMMENT", "Remarks.", fakegithub.ReviewComment{Path: "greeting.txt", SubjectType: "file", Body: "Is this file needed?"}))
	reviews, err := fixture.client.ListPullRequestReviews(t.Context(), fixture.token, owner, repository, number)
	fixture.must(err)
	comments, err = fixture.client.ListPullRequestReviewComments(t.Context(), fixture.token, owner, repository, number, reviews[len(reviews)-1].ID)
	fixture.must(err)
	if len(comments) != 1 || comments[0].SubjectType != "file" || comments[0].Line == nil || *comments[0].Line != 1 || comments[0].OriginalLine == nil || *comments[0].OriginalLine != 1 || comments[0].Side != "RIGHT" || comments[0].StartLine != nil {
		t.Errorf("comments = %+v, want the one on the file, reported on line 1", comments)
	}

	fixture.must(fixture.fake.EditReview(writer, number, submitted.ID, "Please use two lines."))
	if edited, err := fixture.client.GetPullRequestReview(t.Context(), fixture.token, owner, repository, number, submitted.ID); err != nil || edited.Body != "Please use two lines." || edited.State != "CHANGES_REQUESTED" {
		t.Errorf("the edited review = %+v, %v, want its new text and its verdict", edited, err)
	}
	if deliveries := fixture.fake.Deliveries(); deliveries[len(deliveries)-1].Event != "pull_request_review" || deliveries[len(deliveries)-1].Action != "edited" {
		t.Errorf("last delivery = %+v, want pull_request_review.edited", deliveries[len(deliveries)-1])
	}
	fixture.must(fixture.fake.EditReview(writer, number, submitted.ID, "Please use one line."))

	fixture.must(fixture.fake.DismissReview(writer, number, submitted.ID, "Settled."))
	reviews, err = fixture.client.ListPullRequestReviews(t.Context(), fixture.token, owner, repository, number)
	fixture.must(err)
	if len(reviews) != 2 || reviews[0].State != "DISMISSED" || reviews[0].Body != "Please use one line." {
		t.Errorf("reviews = %+v, want the one review dismissed with its text", reviews)
	}
	deliveries := fixture.fake.Deliveries()
	if last := deliveries[len(deliveries)-1]; last.Event != "pull_request_review" || last.Action != "dismissed" {
		t.Errorf("last delivery = %s.%s, want pull_request_review.dismissed", last.Event, last.Action)
	}
	mutations := fixture.fake.Mutations()
	if last := mutations[len(mutations)-1]; last.Method != http.MethodPut || last.Actor != "wendy" {
		t.Errorf("last mutation = %+v, want wendy's dismissal", last)
	}
	if err := fixture.fake.DismissReview(writer, number, submitted.ID, "Again."); err == nil {
		t.Error("DismissReview() of a dismissed review succeeded")
	}
}
