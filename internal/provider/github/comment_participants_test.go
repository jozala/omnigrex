package github

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// participantsGitHub serves the Issues, Pull Requests, and comments that
// publishing a Stage output reads, records the reads and the posted
// comments, and fails the reads it is told to. Any other call panics.
type participantsGitHub struct {
	GitHub
	issues      map[int]githubapi.Issue
	comments    map[int][]githubapi.IssueComment
	failIssue   error
	failListing map[int]error
	reads       []string
	posted      map[int][]string
}

func (fake *participantsGitHub) GetIssue(_ context.Context, _, _, _ string, number int) (githubapi.Issue, error) {
	fake.reads = append(fake.reads, fmt.Sprintf("issue %d", number))
	if fake.failIssue != nil {
		return githubapi.Issue{}, fake.failIssue
	}
	return fake.issues[number], nil
}

func (fake *participantsGitHub) ListIssueComments(_ context.Context, _, _, _ string, number int) ([]githubapi.IssueComment, error) {
	fake.reads = append(fake.reads, fmt.Sprintf("comments %d", number))
	if err := fake.failListing[number]; err != nil {
		return nil, err
	}
	return fake.comments[number], nil
}

func (fake *participantsGitHub) CreateIssueComment(_ context.Context, _, _, _ string, number int, comment githubapi.CommentRequest) (githubapi.IssueComment, error) {
	if fake.posted == nil {
		fake.posted = map[int][]string{}
	}
	fake.posted[number] = append(fake.posted[number], comment.Body)
	return githubapi.IssueComment{Body: comment.Body}, nil
}

func human(login string) githubapi.User { return githubapi.User{Login: login, Type: "User"} }
func bot(login string) githubapi.User   { return githubapi.User{Login: login, Type: "Bot"} }

// participantsProvider is a provider that reads and comments through fake.
func participantsProvider(fake *participantsGitHub) *Integration {
	return &Integration{config: Config{
		GitHub:         fake,
		Credential:     func(context.Context, string, string, int64) (string, error) { return "token", nil },
		DeveloperLogin: func(context.Context) (string, error) { return "developer[bot]", nil },
	}}
}

// outputComment is a github_comment request of the Work Item of Issue #3
// that shows output, on the Pull Request pullRequest unless it is 0.
func outputComment(t *testing.T, output string, pullRequest int64) integration.ActionRequest {
	t.Helper()
	reference := integration.WorkItemReference{ID: "work-item-1", Number: 1, Repository: Repository{ID: 1, Owner: "acme", Name: "app"}, Issue: Issue{ID: 30, Number: 3}}
	request := integration.ActionRequest{
		Kind: ActionComment, Key: "k", WorkItem: reference, Value: "The plan.", IncludeAgentOutput: true, Unredacted: true,
		Context: integration.ActionContext{AgentOutput: "Planned.", Output: output},
	}
	if pullRequest != 0 {
		encoded, err := EncodePullRequest(PullRequest{ID: 70, Number: pullRequest})
		if err != nil {
			t.Fatal(err)
		}
		request.ChangeProposal = encoded
	}
	return request
}

// The participants are the Issue's author, assignees, and commenters that
// GitHub reports as Users: no App or other bot, whether an author, an
// assignee, or a commenter. The comments of the Issue that the comment
// action already listed are not read again (decision 0093).
func TestParticipantsAreTheIssuesHumans(t *testing.T) {
	fake := &participantsGitHub{issues: map[int]githubapi.Issue{
		3: {Number: 3, User: human("Alice"), Assignees: []githubapi.User{human("carol"), bot("Copilot")}},
	}}
	issue := issueOf{provider: participantsProvider(fake), repository: Repository{ID: 1, Owner: "acme", Name: "app"}, number: 3, workItemIssue: 3, noun: "Issue"}
	listed := []githubapi.IssueComment{{User: human("bob")}, {User: bot("developer[bot]")}, {User: bot("renovate")}}
	live, err := issue.participants(t.Context(), listed)
	if err != nil {
		t.Fatal(err)
	}
	if want := (mentionable{"alice": true, "bob": true, "carol": true}); !maps.Equal(live, want) {
		t.Errorf("participants() = %v, want %v", live, want)
	}
	if want := []string{"issue 3"}; !slices.Equal(fake.reads, want) {
		t.Errorf("reads = %q, want %q, the listed comments reused", fake.reads, want)
	}
}

// A comment on the Change Proposal mentions the participants of the Work
// Item's Issue, not those of the Pull Request it is posted on.
func TestCommentOnTheChangeProposalMentionsTheIssuesParticipants(t *testing.T) {
	fake := &participantsGitHub{
		issues: map[int]githubapi.Issue{3: {Number: 3, User: human("alice")}, 7: {Number: 7, User: human("mallory")}},
		comments: map[int][]githubapi.IssueComment{
			3: {{User: human("bob")}},
			7: {{User: human("eve")}},
		},
	}
	if _, err := participantsProvider(fake).Act(t.Context(), outputComment(t, "Thanks @alice and @bob, not @eve or @mallory.", 7)); err != nil {
		t.Fatal(err)
	}
	if len(fake.posted[7]) != 1 {
		t.Fatalf("comments posted on #7 = %q, want one", fake.posted[7])
	}
	if body, want := fake.posted[7][0], "Thanks @alice and @bob, not @"+zwsp+"eve or @"+zwsp+"mallory."; !strings.Contains(body, want) {
		t.Errorf("posted %q, want it to contain %q", body, want)
	}
}

// A retry after the comment was posted reads no participants, and a
// failed read of them fails the action for a retry, posting nothing.
func TestCommentReadsParticipantsOnlyBeforePostingAndRetriesTheirReads(t *testing.T) {
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: outputComment(t, "", 0).WorkItem.ID, OperationID: "k"})
	if err != nil {
		t.Fatal(err)
	}
	posted := &participantsGitHub{comments: map[int][]githubapi.IssueComment{3: {{User: bot("developer[bot]"), Body: "The plan.\n\n" + marker}}}}
	if _, err := participantsProvider(posted).Act(t.Context(), outputComment(t, "Thanks @alice.", 0)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"comments 3"}; !slices.Equal(posted.reads, want) || len(posted.posted) != 0 {
		t.Errorf("a retry after the post read %q and posted %v, want only %q", posted.reads, posted.posted, want)
	}

	unavailable := &githubapi.APIError{StatusCode: 502, Message: "Bad Gateway"}
	for name, fake := range map[string]*participantsGitHub{
		"the Issue":                      {failIssue: unavailable},
		"the Issue's comments beside #7": {failListing: map[int]error{3: unavailable}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := participantsProvider(fake).Act(t.Context(), outputComment(t, "Thanks @alice.", 7))
			if !errors.Is(err, unavailable) || errors.Is(err, integration.ErrPermanent) {
				t.Errorf("Act() error = %v, want the read's failure, retryable", err)
			}
			if len(fake.posted) != 0 {
				t.Errorf("posted %v, want nothing", fake.posted)
			}
		})
	}
}
