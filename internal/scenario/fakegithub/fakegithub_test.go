package fakegithub_test

// Fidelity self-tests of the fake GitHub (plan section 6.3): the real
// github.APIClient reaches it through its base URL, its mutations change the
// semantic projection and the ordered mutation log, and it emits signed
// webhooks for its own mutations, including App-authored ones, whose
// payloads the real webhook Handler accepts and webhook.Normalize parses.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/store"
)

const (
	owner          = "acme"
	repository     = "widgets"
	repositoryID   = 9123
	developerApp   = "omnigrex-developer"
	installationID = 501
	developerBot   = developerApp + "[bot]"
)

var (
	secret = []byte("fake-github-webhook-secret")
	start  = time.Date(2026, time.January, 5, 9, 0, 0, 0, time.UTC)
)

// recordingInbox is the durable inbox behind the real webhook Handler.
type recordingInbox struct{ deliveries []store.WebhookDelivery }

func (inbox *recordingInbox) InsertWebhookDelivery(_ context.Context, delivery store.WebhookDelivery) (bool, error) {
	for _, existing := range inbox.deliveries {
		if existing.DeliveryID == delivery.DeliveryID {
			return false, nil
		}
	}
	inbox.deliveries = append(inbox.deliveries, delivery)
	return true, nil
}

type fixture struct {
	t      *testing.T
	fake   *fakegithub.Server
	client *githubapi.APIClient
	inbox  *recordingInbox
	token  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	fake, err := fakegithub.New(fakegithub.Config{
		Owner: owner, Repository: repository, RepositoryID: repositoryID, DefaultBranch: "main",
		Files: map[string]string{
			"README.md":                   "widgets\n",
			".omnigrex/team/developer.md": "developer v1\n",
		},
		Apps:          []fakegithub.App{{Slug: developerApp, ID: 101, InstallationID: installationID}},
		WebhookSecret: secret,
		Now:           func() time.Time { return start },
	})
	if err != nil {
		t.Fatalf("fakegithub.New() error = %v", err)
	}
	t.Cleanup(fake.Close)
	inbox := &recordingInbox{}
	handler, err := webhook.NewHandler(secret, inbox, func(err error) { t.Errorf("webhook handler error: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	fake.SetWebhookReceiver(handler)
	client, err := githubapi.NewAPIClient(nil, fake.URL())
	if err != nil {
		t.Fatalf("NewAPIClient(%s) error = %v", fake.URL(), err)
	}
	token, err := client.CreateInstallationToken(context.Background(), fake.AppJWT(developerApp), installationID)
	if err != nil {
		t.Fatalf("CreateInstallationToken() error = %v", err)
	}
	if token.Token == "" || !token.ExpiresAt.After(start) {
		t.Fatalf("installation token = %+v, want a token expiring after the fake clock", token)
	}
	return &fixture{t: t, fake: fake, client: client, inbox: inbox, token: token.Token}
}

func (fixture *fixture) must(err error) {
	fixture.t.Helper()
	if err != nil {
		fixture.t.Fatal(err)
	}
}

// deliver posts every pending webhook to the real Handler, which must
// accept each one.
func (fixture *fixture) deliver() {
	fixture.t.Helper()
	for range 100 {
		processed, err := fixture.fake.ProcessNext(context.Background())
		if err != nil {
			fixture.t.Fatalf("ProcessNext() error = %v", err)
		}
		if !processed {
			return
		}
	}
	fixture.t.Fatal("the fake kept emitting webhooks")
}

func (fixture *fixture) delivery(event, action string) store.WebhookDelivery {
	fixture.t.Helper()
	var found []store.WebhookDelivery
	for _, delivery := range fixture.inbox.deliveries {
		if delivery.EventName == event && delivery.Action == action {
			found = append(found, delivery)
		}
	}
	if len(found) != 1 {
		fixture.t.Fatalf("inbox has %d %s.%s deliveries, want one", len(found), event, action)
	}
	return found[0]
}

func normalize(t *testing.T, delivery store.WebhookDelivery) *webhook.NormalizedEvent {
	t.Helper()
	normalized, err := webhook.Normalize(webhook.Delivery{DeliveryID: delivery.DeliveryID, EventName: delivery.EventName, Action: delivery.Action, Payload: delivery.Payload})
	if err != nil || normalized.Outcome != webhook.NormalizationSupported {
		t.Fatalf("Normalize(%s.%s) = (%+v, %v), want a supported event", delivery.EventName, delivery.Action, normalized, err)
	}
	return normalized.Event
}

type actorRequest struct{ Actor, Method, Path string }

func actorRequests(mutations []fakegithub.Mutation) []actorRequest {
	requests := make([]actorRequest, 0, len(mutations))
	for _, mutation := range mutations {
		requests = append(requests, actorRequest{mutation.Actor, mutation.Method, mutation.Path})
	}
	return requests
}

// semanticMutation is an expected mutation with the normalized semantic
// payload keys it must carry: "labels" (label names in request order,
// comma-joined) for label adds and removals, "class" (the comment marker
// class, never the text) for comments, "state" for reviews, "head" and
// "base" refs for opened Pull Requests, and "name", "head_sha", "status",
// and "conclusion" for check runs.
type semanticMutation struct {
	actorRequest
	details map[string]string
}

func (want semanticMutation) matches(got fakegithub.Mutation) bool {
	if (actorRequest{got.Actor, got.Method, got.Path}) != want.actorRequest {
		return false
	}
	for key, value := range want.details {
		if got.Details[key] != value {
			return false
		}
	}
	return true
}

func requireMutations(t *testing.T, got []fakegithub.Mutation, want []semanticMutation) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("mutation log = %+v, want %+v", got, want)
	}
	for index := range want {
		if !want[index].matches(got[index]) {
			t.Fatalf("mutation %d = %+v, want %+v", index+1, got[index], want[index])
		}
	}
}

func requireMutation(t *testing.T, got []fakegithub.Mutation, want semanticMutation) {
	t.Helper()
	for _, mutation := range got {
		if want.matches(mutation) {
			return
		}
	}
	t.Errorf("mutation log %+v has no %+v", got, want)
}

func path(suffix string) string { return fmt.Sprintf("/repos/%s/%s%s", owner, repository, suffix) }

func TestAppMutationsChangeTheProjectionAndEmitBotWebhooks(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	number, err := fixture.fake.CreateIssue(alice, "Add widgets", "Please add widgets.")
	fixture.must(err)
	if number != 1 {
		t.Fatalf("first Issue number = %d, want 1", number)
	}

	issue, err := fixture.client.GetIssue(ctx, fixture.token, owner, repository, number)
	fixture.must(err)
	if issue.Title != "Add widgets" || issue.State != "open" || issue.User.Login != "alice" || issue.User.ID != alice.ID {
		t.Fatalf("GetIssue() = %+v, want alice's open Issue", issue)
	}
	if _, err := fixture.client.AddIssueLabels(ctx, fixture.token, owner, repository, number, []string{"omnigrex:run"}); err != nil {
		t.Fatalf("AddIssueLabels() error = %v", err)
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "70000000-0000-4000-8000-000000000001", OperationID: "ack"})
	fixture.must(err)
	posted, err := fixture.client.CreateIssueComment(ctx, fixture.token, owner, repository, number, githubapi.CommentRequest{Body: "Acknowledged.", Marker: marker})
	if err != nil {
		t.Fatalf("CreateIssueComment() error = %v", err)
	}
	if posted.User.Login != developerBot || !posted.CreatedAt.Equal(start) {
		t.Fatalf("posted comment = %+v, want the App bot author at the fake clock", posted)
	}
	fixture.must(fixture.fake.Comment(alice, number, "Thanks!"))

	comments, err := fixture.client.ListIssueComments(ctx, fixture.token, owner, repository, number)
	fixture.must(err)
	if len(comments) != 2 || comments[0].ID != posted.ID || comments[1].User.Login != "alice" {
		t.Fatalf("ListIssueComments() = %+v, want the bot comment then alice's", comments)
	}

	projection := fixture.fake.Projection()
	want := []fakegithub.ProjectedIssue{{
		Number: 1, State: "open", Labels: []string{"omnigrex:run"},
		Comments: []fakegithub.ProjectedComment{
			{Author: developerBot, Class: fakegithub.CommentOmnigrex},
			{Author: "alice", Class: fakegithub.CommentUnmarked},
		},
	}}
	if len(projection.Issues) != 1 || projection.Issues[0].Number != want[0].Number || projection.Issues[0].State != want[0].State ||
		!slices.Equal(projection.Issues[0].Labels, want[0].Labels) || !slices.Equal(projection.Issues[0].Comments, want[0].Comments) {
		t.Fatalf("projection Issues = %+v, want %+v", projection.Issues, want)
	}

	// Token minting and reads are not repository mutations.
	wantMutations := []actorRequest{
		{"alice", http.MethodPost, path("/issues")},
		{developerBot, http.MethodPost, path("/issues/1/labels")},
		{developerBot, http.MethodPost, path("/issues/1/comments")},
		{"alice", http.MethodPost, path("/issues/1/comments")},
	}
	if got := actorRequests(fixture.fake.Mutations()); !slices.Equal(got, wantMutations) {
		t.Fatalf("mutation log = %+v, want %+v", got, wantMutations)
	}
	requireMutations(t, fixture.fake.Mutations(), []semanticMutation{
		{wantMutations[0], nil},
		{wantMutations[1], map[string]string{"labels": "omnigrex:run"}},
		{wantMutations[2], map[string]string{"class": string(fakegithub.CommentOmnigrex)}},
		{wantMutations[3], map[string]string{"class": string(fakegithub.CommentUnmarked)}},
	})
	for _, mutation := range fixture.fake.Mutations() {
		for key, value := range mutation.Details {
			if strings.Contains(value, "Acknowledged") || strings.Contains(value, "Thanks") {
				t.Fatalf("mutation %+v records comment text in %s; the log keeps only the marker class", mutation, key)
			}
		}
	}

	fixture.deliver()
	var events []string
	for _, delivery := range fixture.inbox.deliveries {
		events = append(events, delivery.EventName+"."+delivery.Action)
	}
	wantEvents := []string{"issues.opened", "issues.labeled", "issue_comment.created", "issue_comment.created"}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("delivered webhooks = %v, want %v", events, wantEvents)
	}
	var emitted []string
	for _, delivery := range fixture.fake.Deliveries() {
		emitted = append(emitted, delivery.ID)
	}
	var received []string
	for _, delivery := range fixture.inbox.deliveries {
		received = append(received, delivery.DeliveryID)
	}
	if !slices.Equal(emitted, received) {
		t.Fatalf("delivery IDs emitted %v, received %v", emitted, received)
	}

	labeled := normalize(t, fixture.delivery("issues", "labeled"))
	if labeled.Sender == nil || labeled.Sender.Login != developerBot || labeled.Issue == nil || labeled.Issue.Number != 1 || labeled.Issue.ID != issue.ID ||
		labeled.Label != "omnigrex:run" || labeled.Repository != (webhook.Repository{ID: repositoryID, Owner: owner, Name: repository}) {
		t.Fatalf("normalized issues.labeled = %+v, want the bot labeling Issue #1", labeled)
	}

	type commentPayload struct {
		Sender struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"sender"`
		Comment struct {
			ID   int64 `json:"id"`
			User struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
		} `json:"comment"`
	}
	var authors []string
	for _, delivery := range fixture.inbox.deliveries {
		if delivery.EventName != "issue_comment" {
			continue
		}
		if delivery.IssueNumber != 1 || delivery.RepositoryID != repositoryID {
			t.Fatalf("issue_comment delivery identity = Issue %d in repository %d", delivery.IssueNumber, delivery.RepositoryID)
		}
		var payload commentPayload
		fixture.must(json.Unmarshal(delivery.Payload, &payload))
		authors = append(authors, fmt.Sprintf("%s/%s %s/%s", payload.Sender.Login, payload.Sender.Type, payload.Comment.User.Login, payload.Comment.User.Type))
	}
	wantAuthors := []string{developerBot + "/Bot " + developerBot + "/Bot", "alice/User alice/User"}
	if !slices.Equal(authors, wantAuthors) {
		t.Fatalf("issue_comment senders and authors = %v, want %v", authors, wantAuthors)
	}
}

func TestContentsAreServedAtExactCommitsAndOmnigrexChangesEmitPush(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	first := fixture.fake.DefaultBranchHead()

	branch, err := fixture.client.ResolveDefaultBranch(ctx, fixture.token, owner, repository)
	fixture.must(err)
	if branch != (githubapi.DefaultBranch{Name: "main", CommitSHA: first}) {
		t.Fatalf("ResolveDefaultBranch() = %+v, want main at %s", branch, first)
	}

	second, err := fixture.fake.CommitDefaultBranch(alice, map[string]string{
		".omnigrex/team/developer.md": "developer v2\n",
		".omnigrex/workflows/x.yaml":  "version: 1\n",
	})
	fixture.must(err)
	if second == first || len(second) != 40 {
		t.Fatalf("new commit = %q after %q, want a distinct 40-character SHA", second, first)
	}

	for _, tc := range []struct {
		commit, path, want string
	}{
		{first, ".omnigrex/team/developer.md", "developer v1\n"},
		{second, ".omnigrex/team/developer.md", "developer v2\n"},
		{second, ".omnigrex/workflows/x.yaml", "version: 1\n"},
		{second, "README.md", "widgets\n"},
	} {
		content, err := fixture.client.FetchRepositoryFile(ctx, fixture.token, owner, repository, tc.path, tc.commit)
		if err != nil || string(content) != tc.want {
			t.Errorf("FetchRepositoryFile(%s@%s) = (%q, %v), want %q", tc.path, tc.commit, content, err, tc.want)
		}
	}
	if _, err := fixture.client.FetchRepositoryFile(ctx, fixture.token, owner, repository, ".omnigrex/workflows/x.yaml", first); err == nil {
		t.Error("FetchRepositoryFile() served a file at a commit that does not contain it")
	}
	files, err := fixture.client.ListRepositoryDirectoryFiles(ctx, fixture.token, owner, repository, ".omnigrex/workflows", second)
	if err != nil || !slices.Equal(files, []string{".omnigrex/workflows/x.yaml"}) {
		t.Fatalf("ListRepositoryDirectoryFiles(.omnigrex/workflows@second) = (%v, %v)", files, err)
	}
	branch, err = fixture.client.ResolveDefaultBranch(ctx, fixture.token, owner, repository)
	fixture.must(err)
	if branch.CommitSHA != second {
		t.Fatalf("default branch head = %s, want the new commit %s", branch.CommitSHA, second)
	}

	fixture.deliver()
	push := fixture.delivery("push", "")
	var payload struct {
		Ref        string `json:"ref"`
		Before     string `json:"before"`
		After      string `json:"after"`
		Repository struct {
			ID            int64  `json:"id"`
			Name          string `json:"name"`
			DefaultBranch string `json:"default_branch"`
			Owner         struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repository"`
		Sender struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"sender"`
		HeadCommit struct {
			ID       string   `json:"id"`
			Added    []string `json:"added"`
			Modified []string `json:"modified"`
		} `json:"head_commit"`
	}
	fixture.must(json.Unmarshal(push.Payload, &payload))
	if payload.Ref != "refs/heads/main" || payload.Before != first || payload.After != second || payload.HeadCommit.ID != second {
		t.Fatalf("push payload = %+v, want main moving from %s to %s", payload, first, second)
	}
	if payload.Repository.ID != repositoryID || payload.Repository.Name != repository || payload.Repository.Owner.Login != owner || payload.Repository.DefaultBranch != "main" {
		t.Fatalf("push repository = %+v", payload.Repository)
	}
	if payload.Sender.Login != "alice" || payload.Sender.Type != "User" {
		t.Fatalf("push sender = %+v, want alice", payload.Sender)
	}
	if !slices.Equal(payload.HeadCommit.Added, []string{".omnigrex/workflows/x.yaml"}) || !slices.Equal(payload.HeadCommit.Modified, []string{".omnigrex/team/developer.md"}) {
		t.Fatalf("push head commit = %+v, want the added Definition and modified Profile", payload.HeadCommit)
	}
}

func TestPullRequestsReviewsAndCheckRunsMatchTheClientAndNormalizer(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Add widgets", "Please add widgets.")
	fixture.must(err)
	base := fixture.fake.DefaultBranchHead()
	head, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)

	workflowID := "70000000-0000-4000-8000-000000000001"
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workflowID})
	fixture.must(err)
	opened, err := fixture.client.OpenPullRequest(ctx, fixture.token, owner, repository, githubapi.OpenPullRequestRequest{
		Title: "Add widgets", Body: "Adds widgets.", Head: "omnigrex/issue-1", Base: "main", IssueNumber: issue, Marker: marker,
	})
	if err != nil {
		t.Fatalf("OpenPullRequest() error = %v", err)
	}
	if opened.Number != 2 || opened.Head.SHA != head || opened.Base.SHA != base || opened.User.Login != developerBot {
		t.Fatalf("opened Pull Request = %+v, want #2 from %s onto %s by the bot", opened, head, base)
	}

	fixture.must(fixture.fake.SubmitReview(bob, opened.Number, githubapi.ReviewApprove, "Looks good."))
	fixture.must(fixture.fake.SetCheckRun(head, "ci/test", "completed", "success"))

	reviews, err := fixture.client.ListPullRequestReviews(ctx, fixture.token, owner, repository, opened.Number)
	fixture.must(err)
	if len(reviews) != 1 || reviews[0].State != "APPROVED" || reviews[0].CommitID != head || reviews[0].User.Login != "bob" {
		t.Fatalf("ListPullRequestReviews() = %+v, want bob's approval of %s", reviews, head)
	}
	checks, err := fixture.client.GetCheckRuns(ctx, fixture.token, owner, repository, head)
	fixture.must(err)
	if len(checks) != 1 || checks[0].Name != "ci/test" || checks[0].Status != "completed" || checks[0].Conclusion != "success" {
		t.Fatalf("GetCheckRuns() = %+v, want one successful ci/test", checks)
	}
	for login, want := range map[string]bool{"alice": true, "rita": false, "nobody": false} {
		user := alice
		if login == "rita" {
			user = fixture.fake.AddUser("rita", fakegithub.Read)
		} else if login == "nobody" {
			user = fakegithub.User{ID: 99999, Login: "nobody"}
		}
		got, err := fixture.client.CanDecideWorkItem(ctx, fixture.token, owner, repository, user.Login, user.ID)
		if err != nil || got != want {
			t.Errorf("CanDecideWorkItem(%s) = (%t, %v), want %t", login, got, err, want)
		}
	}

	projection := fixture.fake.Projection()
	if len(projection.PullRequests) != 1 {
		t.Fatalf("projection Pull Requests = %+v, want one", projection.PullRequests)
	}
	pullRequest := projection.PullRequests[0]
	if pullRequest.Number != 2 || pullRequest.State != "open" || pullRequest.Author != developerBot || pullRequest.Head != "omnigrex/issue-1" ||
		pullRequest.HeadSHA != head || pullRequest.Base != "main" ||
		!slices.Equal(pullRequest.Reviews, []fakegithub.ProjectedReview{{Author: "bob", State: "APPROVED", CommitID: head}}) {
		t.Fatalf("projected Pull Request = %+v", pullRequest)
	}
	if !slices.Equal(projection.CheckRuns, []fakegithub.ProjectedCheckRun{{HeadSHA: head, Name: "ci/test", Status: "completed", Conclusion: "success"}}) {
		t.Fatalf("projected check runs = %+v", projection.CheckRuns)
	}
	mutations := actorRequests(fixture.fake.Mutations())
	for _, want := range []actorRequest{
		{developerBot, http.MethodPost, path("/pulls")},
		{"bob", http.MethodPost, path("/pulls/2/reviews")},
	} {
		if !slices.Contains(mutations, want) {
			t.Errorf("mutation log %+v has no %+v", mutations, want)
		}
	}
	for _, want := range []semanticMutation{
		{actorRequest{developerBot, http.MethodPost, path("/pulls")}, map[string]string{"head": "omnigrex/issue-1", "base": "main"}},
		{actorRequest{"bob", http.MethodPost, path("/pulls/2/reviews")}, map[string]string{"state": "APPROVED"}},
		{actorRequest{"github-actions[bot]", http.MethodPost, path("/check-runs")}, map[string]string{"name": "ci/test", "head_sha": head, "status": "completed", "conclusion": "success"}},
	} {
		requireMutation(t, fixture.fake.Mutations(), want)
	}

	fixture.deliver()
	openedEvent := normalize(t, fixture.delivery("pull_request", "opened"))
	if openedEvent.PullRequest == nil || openedEvent.PullRequest.Number != 2 || openedEvent.PullRequest.HeadSHA != head || openedEvent.PullRequest.BaseSHA != base ||
		openedEvent.PullRequest.HeadRef != "omnigrex/issue-1" || openedEvent.PullRequest.WorkflowMarkerID != workflowID || openedEvent.Sender == nil || openedEvent.Sender.Login != developerBot {
		t.Fatalf("normalized pull_request.opened = %+v", openedEvent)
	}
	reviewEvent := normalize(t, fixture.delivery("pull_request_review", "submitted"))
	if reviewEvent.Review == nil || reviewEvent.Review.State != "approved" || reviewEvent.Review.CommitID != head || reviewEvent.Review.User == nil || reviewEvent.Review.User.Login != "bob" {
		t.Fatalf("normalized pull_request_review.submitted = %+v", reviewEvent)
	}
	check := fixture.delivery("check_run", "completed")
	var checkPayload struct {
		CheckRun struct {
			Name       string `json:"name"`
			HeadSHA    string `json:"head_sha"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"check_run"`
	}
	fixture.must(json.Unmarshal(check.Payload, &checkPayload))
	if checkPayload.CheckRun.Name != "ci/test" || checkPayload.CheckRun.HeadSHA != head || checkPayload.CheckRun.Conclusion != "success" {
		t.Fatalf("check_run payload = %+v", checkPayload.CheckRun)
	}
}

func TestWebhooksAreSignedWithTheConfiguredSecret(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	_, err := fixture.fake.CreateIssue(alice, "Signed", "Body")
	fixture.must(err)

	other, err := webhook.NewHandler([]byte("another-secret"), &recordingInbox{}, nil)
	fixture.must(err)
	fixture.fake.SetWebhookReceiver(other)
	if _, err := fixture.fake.ProcessNext(context.Background()); err == nil {
		t.Fatal("ProcessNext() reported success although the receiver rejected the signature")
	}
}
