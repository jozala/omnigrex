package scenario_test

// Effects carry what goldens and parity checks compare: the order of
// mutations with their normalized semantic payloads, independent of object
// identities the fake allocates for unrelated reasons. The Run DSL drives
// every plan 6.3 input without reaching into the fake.

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func recordingStub(created **stubTarget) scenario.TargetFactory {
	return func(environment scenario.Environment) (scenario.Target, error) {
		stub := &stubTarget{environment: environment}
		*created = stub
		return stub, nil
	}
}

func developerClient(t *testing.T, run *scenario.Run) (*githubapi.APIClient, string) {
	t.Helper()
	client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
	if err != nil {
		t.Fatal(err)
	}
	app, found := run.GitHub().App(scenario.DeveloperApp)
	if !found {
		t.Fatalf("the Run has no %s App", scenario.DeveloperApp)
	}
	token, err := client.CreateInstallationToken(context.Background(), run.GitHub().AppJWT(scenario.DeveloperApp), app.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	return client, token.Token
}

func TestLabelOrderAndCommentClassReachTheTranscript(t *testing.T) {
	play := func(labels ...string) *scenario.Run {
		var stub *stubTarget
		run := scenario.New(t, scenario.Config{Target: recordingStub(&stub)})
		alice := run.User("alice", fakegithub.Write)
		issue := run.OpenIssue(alice, "Order", "Labels are applied in order.")
		for _, label := range labels {
			run.AddLabel(alice, issue, label)
		}
		run.Comment(alice, issue, "Private comment wording.")
		run.Step()
		return run
	}
	forward := play("first", "second")
	backward := play("second", "first")
	if bytes.Equal(forward.Transcript(), backward.Transcript()) {
		t.Fatalf("labels applied in opposite orders yield the same transcript:\n%s", forward.Transcript())
	}

	mutations := forward.Effects().Mutations
	var labels []string
	for _, mutation := range mutations {
		if mutation.Path == repositoryPath("/issues/1/labels") {
			labels = append(labels, mutation.Details["labels"])
		}
	}
	if !slices.Equal(labels, []string{"first", "second"}) {
		t.Fatalf("label mutations name %v, want first then second", labels)
	}
	last := mutations[len(mutations)-1]
	if last.Path != repositoryPath("/issues/1/comments") || last.Details["class"] != string(fakegithub.CommentUnmarked) {
		t.Fatalf("comment mutation = %+v, want its marker class", last)
	}
	if bytes.Contains(forward.Transcript(), []byte("Private comment wording")) {
		t.Fatalf("transcript records comment text:\n%s", forward.Transcript())
	}
}

func TestTranscriptIsIndependentOfTokenMintingAndReads(t *testing.T) {
	play := func(noise bool) []byte {
		var stub *stubTarget
		run := scenario.New(t, scenario.Config{Target: recordingStub(&stub), Files: map[string]string{"README.md": "checks\n"}})
		alice := run.User("alice", fakegithub.Write)
		issue := run.OpenIssue(alice, "Checks", "Body")
		if noise {
			for range 3 {
				client, token := developerClient(t, run)
				if _, err := client.GetIssue(context.Background(), token, scenario.Owner, scenario.Repository, issue); err != nil {
					t.Fatal(err)
				}
			}
		}
		head := run.GitHub().DefaultBranchHead()
		run.SetCheckRun(head, "ci/test", "in_progress", "")
		run.SetCheckRun(head, "ci/test", "completed", "success")
		run.Step()
		return run.Transcript()
	}
	quiet, noisy := play(false), play(true)
	if !bytes.Equal(quiet, noisy) {
		t.Fatalf("token minting and reads changed the transcript\nquiet:\n%s\nnoisy:\n%s", quiet, noisy)
	}
}

// inOrder reports whether want is a subsequence of got.
func inOrder(got, want []string) bool {
	next := 0
	for _, value := range got {
		if next < len(want) && value == want[next] {
			next++
		}
	}
	return next == len(want)
}

func TestRunDrivesDefinitionCommitsPushesReviewsAndCheckRuns(t *testing.T) {
	var stub *stubTarget
	run := scenario.New(t, scenario.Config{Target: recordingStub(&stub), Files: map[string]string{"README.md": "widgets\n"}})
	alice := run.User("alice", fakegithub.Write)
	bob := run.User("bob", fakegithub.Write)
	issue := run.OpenIssue(alice, "Add widgets", "Please add widgets.")

	definition := run.CommitDefaultBranch(alice, map[string]string{".omnigrex/workflows/x.yaml": "version: 1\n"})
	if got := run.GitHub().DefaultBranchHead(); got != definition {
		t.Fatalf("default-branch head = %s, want the Definition commit %s", got, definition)
	}
	head := run.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	client, token := developerClient(t, run)
	opened, err := client.OpenPullRequest(context.Background(), token, scenario.Owner, scenario.Repository, githubapi.OpenPullRequestRequest{
		Title: "Add widgets", Body: "Adds widgets.", Head: "omnigrex/issue-1", Base: "main", IssueNumber: issue,
	})
	if err != nil {
		t.Fatalf("OpenPullRequest() error = %v", err)
	}
	run.SubmitReview(bob, opened.Number, githubapi.ReviewApprove, "Looks good.")
	run.SetCheckRun(head, "ci/test", "completed", "success")
	run.Step()

	want := []string{"issues.opened", "push.", "push.", "pull_request.opened", "pull_request_review.submitted", "check_run.completed"}
	if !inOrder(stub.received, want) {
		t.Fatalf("target webhooks = %v, want in order %v", stub.received, want)
	}
	effects := run.Effects()
	if len(effects.GitHub.PullRequests) != 1 ||
		!slices.Equal(effects.GitHub.PullRequests[0].Reviews, []fakegithub.ProjectedReview{{Author: "bob", State: "APPROVED", CommitID: head}}) {
		t.Fatalf("projected Pull Requests = %+v, want bob's approval of %s", effects.GitHub.PullRequests, head)
	}
	if !slices.Equal(effects.GitHub.CheckRuns, []fakegithub.ProjectedCheckRun{{HeadSHA: head, Name: "ci/test", Status: "completed", Conclusion: "success"}}) {
		t.Fatalf("projected check runs = %+v", effects.GitHub.CheckRuns)
	}
}

func TestHumansCloseAndReopenIssues(t *testing.T) {
	var stub *stubTarget
	run := scenario.New(t, scenario.Config{Target: recordingStub(&stub)})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Close me", "Body")

	run.CloseIssue(alice, issue)
	run.Step()
	if state := issueProjection(t, run.Effects(), issue).State; state != "closed" {
		t.Fatalf("projected Issue state = %q after closing, want closed", state)
	}
	if event := normalizedDelivery(t, run, "issues", "closed"); event.Issue == nil || event.Issue.Number != int64(issue) || event.Sender == nil || event.Sender.Login != "alice" {
		t.Fatalf("normalized issues.closed = %+v, want alice closing #%d", event, issue)
	}

	run.ReopenIssue(alice, issue)
	run.Step()
	if state := issueProjection(t, run.Effects(), issue).State; state != "open" {
		t.Fatalf("projected Issue state = %q after reopening, want open", state)
	}
	if event := normalizedDelivery(t, run, "issues", "reopened"); event.Issue == nil || event.Issue.Number != int64(issue) {
		t.Fatalf("normalized issues.reopened = %+v, want #%d", event, issue)
	}
	if !inOrder(stub.received, []string{"issues.opened", "issues.closed", "issues.reopened"}) {
		t.Fatalf("target webhooks = %v, want the close and the reopen in order", stub.received)
	}

	var states []string
	for _, mutation := range run.Effects().Mutations {
		if mutation.Actor == "alice" && mutation.Method == "PATCH" && mutation.Path == repositoryPath("/issues/1") {
			states = append(states, mutation.Details["state"])
		}
	}
	if !slices.Equal(states, []string{"closed", "open"}) {
		t.Fatalf("alice's Issue state mutations = %v in %+v, want closed then open", states, run.Effects().Mutations)
	}
}

func TestBotCommentIsAuthoredByTheAppsBot(t *testing.T) {
	var stub *stubTarget
	run := scenario.New(t, scenario.Config{Target: recordingStub(&stub)})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Question", "Body")

	run.BotComment(scenario.DeveloperApp, issue, "Not an answer from a human.")
	run.Step()

	comments := issueProjection(t, run.Effects(), issue).Comments
	if len(comments) != 1 || comments[0].Author != developerBot || comments[0].Class != fakegithub.CommentUnmarked {
		t.Fatalf("projected comments = %+v, want one unmarked comment by %s", comments, developerBot)
	}
	mutations := run.Effects().Mutations
	last := mutations[len(mutations)-1]
	if last.Actor != developerBot || last.Method != "POST" || last.Path != repositoryPath("/issues/1/comments") || last.Details["class"] != string(fakegithub.CommentUnmarked) {
		t.Fatalf("last mutation = %+v, want the bot's comment", last)
	}

	var created []fakegithub.Delivery
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event == "issue_comment" && delivery.Action == "created" {
			created = append(created, delivery)
		}
	}
	if len(created) != 1 {
		t.Fatalf("issue_comment.created deliveries = %d, want one", len(created))
	}
	var payload struct {
		Sender struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"sender"`
		Comment struct {
			User struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
		} `json:"comment"`
	}
	if err := json.Unmarshal(created[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Sender.Login != developerBot || payload.Sender.Type != "Bot" || payload.Comment.User.Login != developerBot || payload.Comment.User.Type != "Bot" {
		t.Fatalf("issue_comment.created sender and author = %+v, want the Bot %s", payload, developerBot)
	}
	if !slices.Contains(stub.received, "issue_comment.created") {
		t.Fatalf("target webhooks = %v, want the bot's comment", stub.received)
	}
}
