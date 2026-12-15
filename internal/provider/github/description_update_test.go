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
	if err := provider.Act(ctx, first); err != nil {
		t.Fatal(err)
	}
	if len(fake.updated) != 1 {
		t.Fatalf("updates = %q, want one", fake.updated)
	}
	issue := fake.issues[3]
	marker, _ := githubapi.RenderMarker(descriptionMarker(first.WorkItem.ID, "plan-1"))
	issue.Body = "## Plan\n\nThe first plan, edited by alice.\n\n" + marker
	fake.issues[3] = issue

	if err := provider.Act(ctx, first); err != nil {
		t.Fatal(err)
	}
	if len(fake.updated) != 1 || fake.issues[3].Body != issue.Body {
		t.Errorf("the retry wrote %q, want nothing and the human edit kept", fake.updated[1:])
	}

	if err := provider.Act(ctx, descriptionUpdate(t, "plan-2", "## Plan\n\nThe second plan.")); err != nil {
		t.Fatal(err)
	}
	if len(fake.updated) != 2 {
		t.Errorf("updates = %q, want the second plan to replace the edited first", fake.updated)
	}
}

// The issue input says that Omnigrex wrote the description only for the
// marker of a description update of the Turn's own Work Item: a comment's
// marker, another Work Item's, or a malformed one, which a human may paste
// into a description, leaves it the opener's.
func TestOmnigrexWroteOnlyThisWorkItemsDescription(t *testing.T) {
	render := func(marker githubapi.Marker) string {
		rendered, err := githubapi.RenderMarker(marker)
		if err != nil {
			t.Fatal(err)
		}
		return rendered
	}
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"this Work Item's description":    {"## Plan\n\n" + render(descriptionMarker("item-1", "effect-1")), true},
		"another Work Item's description": {"## Plan\n\n" + render(descriptionMarker("item-2", "effect-1")), false},
		"a comment's marker":              {"Add a greeting.\n\n" + render(githubapi.Marker{WorkflowID: "item-1", OperationID: "effect-1"}), false},
		"a malformed marker":              {"Add a greeting.\n\n<!-- omnigrex:v1 workflow=item-1 operation=description:x", false},
		"no marker":                       {"Add a greeting.", false},
	} {
		if got := omnigrexWrote(tc.body, "item-1"); got != tc.want {
			t.Errorf("%s: omnigrexWrote() = %t, want %t", name, got, tc.want)
		}
	}
}
