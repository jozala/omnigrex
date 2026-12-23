package github

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// descriptionGitHub is participantsGitHub that also records and applies the
// description updates.
type descriptionGitHub struct {
	participantsGitHub
	updated []string
}

func (fake *descriptionGitHub) UpdateIssueBody(_ context.Context, _, _, _ string, number int, description githubapi.CommentRequest) (githubapi.Issue, error) {
	body := githubapi.JoinBodyParts(description.Body, description.Marker)
	fake.updated = append(fake.updated, body)
	issue := fake.issues[number]
	issue.Body = body
	fake.issues[number] = issue
	return issue, nil
}

// descriptionUpdate is a github_issue_description_update request of the
// Work Item of Issue #3 under key that shows output.
func descriptionUpdate(t *testing.T, key, output string) integration.ActionRequest {
	t.Helper()
	request := outputComment(t, output, 0)
	request.Kind, request.Key, request.Value = ActionDescriptionUpdate, key, ""
	return request
}

// A retry of a description update whose earlier try GitHub applied, though
// its response was lost, finds the update's own marker in the body and
// writes nothing, so a human edit made since stays (plan section 3.4). The
// marker of another update, such as an earlier plan, does not stop it.
func TestDescriptionUpdateWritesOncePerAction(t *testing.T) {
	fake := &descriptionGitHub{participantsGitHub: participantsGitHub{
		issues: map[int]githubapi.Issue{3: {Number: 3, Body: "Add a greeting.", User: human("alice")}},
	}}
	provider := participantsProvider(&fake.participantsGitHub)
	provider.config.GitHub = fake
	ctx := context.Background()

	first := descriptionUpdate(t, "plan-1", "## Plan\n\nThe first plan.")
	if _, err := provider.Act(ctx, first); err != nil {
		t.Fatal(err)
	}
	if len(fake.updated) != 1 {
		t.Fatalf("updates = %q, want one", fake.updated)
	}
	issue := fake.issues[3]
	marker, _ := githubapi.RenderMarker(descriptionMarker(first.WorkItem.ID, "plan-1"))
	issue.Body = "## Plan\n\nThe first plan, edited by alice.\n\n" + marker
	fake.issues[3] = issue

	if _, err := provider.Act(ctx, first); err != nil {
		t.Fatal(err)
	}
	if len(fake.updated) != 1 || fake.issues[3].Body != issue.Body {
		t.Errorf("the retry wrote %q, want nothing and the human edit kept", fake.updated[1:])
	}

	if _, err := provider.Act(ctx, descriptionUpdate(t, "plan-2", "## Plan\n\nThe second plan.")); err != nil {
		t.Fatal(err)
	}
	if len(fake.updated) != 2 {
		t.Errorf("updates = %q, want the second plan to replace the edited first", fake.updated)
	}
}
