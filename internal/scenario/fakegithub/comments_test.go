package fakegithub_test

// M8 slice S2 test support: humans edit and delete their comments and
// rename Issues, which GitHub reports with issue_comment.edited,
// issue_comment.deleted, and issues.edited.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestHumansEditAndDeleteCommentsAndRenameIssues(t *testing.T) {
	t.Parallel()
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Add a greeting", "")
	fixture.must(err)
	fixture.must(fixture.fake.Comment(alice, issue, "In German."))
	fixture.must(fixture.fake.Comment(alice, issue, "Add a joke."))
	comments, err := fixture.client.ListIssueComments(t.Context(), fixture.token, owner, repository, issue)
	fixture.must(err)

	fixture.must(fixture.fake.EditComment(alice, comments[0].ID, "In Polish."))
	fixture.must(fixture.fake.DeleteComment(alice, comments[1].ID))
	fixture.must(fixture.fake.EditIssueTitle(alice, issue, "Add a Polish greeting"))
	if err := fixture.fake.EditComment(alice, comments[1].ID, "Again."); err == nil {
		t.Error("EditComment of a deleted comment succeeded, want an error")
	}
	fixture.deliver()

	left, err := fixture.client.ListIssueComments(t.Context(), fixture.token, owner, repository, issue)
	fixture.must(err)
	if len(left) != 1 || left[0].ID != comments[0].ID || left[0].Body != "In Polish." {
		t.Errorf("comments = %+v, want the first one edited and the second one gone", left)
	}
	renamed, err := fixture.client.GetIssue(t.Context(), fixture.token, owner, repository, issue)
	fixture.must(err)
	if renamed.Title != "Add a Polish greeting" {
		t.Errorf("title = %q, want the new one", renamed.Title)
	}

	unmarked := map[string]string{"class": string(fakegithub.CommentUnmarked), "number": "1"}
	mutations := fixture.fake.Mutations()
	requireMutations(t, mutations[len(mutations)-3:], []semanticMutation{
		{actorRequest{"alice", http.MethodPatch, path("/issues/comments")}, unmarked},
		{actorRequest{"alice", http.MethodDelete, path("/issues/comments")}, unmarked},
		{actorRequest{"alice", http.MethodPatch, path("/issues/1")}, nil},
	})
	type change struct {
		From string `json:"from"`
	}
	var events []string
	for _, delivery := range fixture.inbox.deliveries[len(fixture.inbox.deliveries)-3:] {
		var payload struct {
			Comment struct {
				ID   int64  `json:"id"`
				Body string `json:"body"`
			} `json:"comment"`
			Changes struct {
				Body  change `json:"body"`
				Title change `json:"title"`
			} `json:"changes"`
		}
		fixture.must(json.Unmarshal(delivery.Payload, &payload))
		events = append(events, delivery.EventName+"."+delivery.Action)
		switch delivery.Action {
		case "deleted":
			if payload.Comment.ID != comments[1].ID || payload.Comment.Body != "Add a joke." {
				t.Errorf("issue_comment.deleted reports %+v, want the deleted comment", payload.Comment)
			}
		default:
			if delivery.EventName == "issue_comment" && (payload.Comment.Body != "In Polish." || payload.Changes.Body.From != "In German.") ||
				delivery.EventName == "issues" && payload.Changes.Title.From != "Add a greeting" {
				t.Errorf("%s.edited = %+v, want the new text with the former one as its change", delivery.EventName, payload)
			}
		}
	}
	if len(events) != 3 || events[0] != "issue_comment.edited" || events[1] != "issue_comment.deleted" || events[2] != "issues.edited" {
		t.Errorf("deliveries = %q, want the edit, the deletion, and the rename", events)
	}
}
