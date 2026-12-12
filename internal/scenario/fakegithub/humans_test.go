package fakegithub_test

// Phase-two slice V5 review fix round 1 (G1, G5, D6): an Organization
// collaborator acts on an Issue as a human does but is reported as an
// Organization, never a User; a human may open a Pull Request of an existing
// branch, which is theirs, not an App's; and a human may close a Pull
// Request without merging it.

import (
	"context"
	"encoding/json"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestAnOrganizationActsAsACollaboratorButIsNoUser(t *testing.T) {
	fixture := newFixture(t)
	writer := fixture.fake.AddUser("wendy", fakegithub.Write)
	organization := fixture.fake.AddOrganization("acme-org", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(writer, "Add a greeting", "Body.")
	fixture.must(err)
	fixture.must(fixture.fake.AddLabel(organization, issue, "work:notes"))
	fixture.must(fixture.fake.Comment(organization, issue, "/omnigrex notes"))
	fixture.deliver()
	senders := map[string]string{}
	for _, delivery := range fixture.inbox.deliveries {
		var payload struct {
			Sender struct {
				ID    int64  `json:"id"`
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"sender"`
		}
		fixture.must(json.Unmarshal(delivery.Payload, &payload))
		if payload.Sender.ID == organization.ID {
			senders[delivery.EventName+"."+delivery.Action] = payload.Sender.Login + " " + payload.Sender.Type
		}
	}
	for _, event := range []string{"issues.labeled", "issue_comment.created"} {
		if got := senders[event]; got != "acme-org Organization" {
			t.Errorf("%s sender = %q, want the Organization acme-org", event, got)
		}
	}
	if got, err := fixture.client.CanDecideWorkItem(context.Background(), fixture.token, owner, repository, organization.Login, organization.ID); err != nil || !got {
		t.Errorf("CanDecideWorkItem(%s) = (%t, %v), want its write permission reported", organization.Login, got, err)
	}
}

func TestAHumanOpensAndClosesAPullRequest(t *testing.T) {
	fixture := newFixture(t)
	writer := fixture.fake.AddUser("wendy", fakegithub.Write)
	head, err := fixture.fake.PushBranch(writer, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)
	if _, err := fixture.fake.OpenPullRequest(writer, "missing", "main", "Title", "Body."); err == nil {
		t.Error("OpenPullRequest() of a missing branch succeeded")
	}
	number, err := fixture.fake.OpenPullRequest(writer, "omnigrex/issue-1", "main", "Add a greeting", "Body.")
	fixture.must(err)
	if _, err := fixture.fake.OpenPullRequest(writer, "omnigrex/issue-1", "main", "Again", "Body."); err == nil {
		t.Error("OpenPullRequest() of a branch with an open Pull Request succeeded")
	}
	pull, err := fixture.client.GetPullRequest(context.Background(), fixture.token, owner, repository, number)
	fixture.must(err)
	if pull.User.Login != "wendy" || pull.State != "open" || pull.Head.Ref != "omnigrex/issue-1" || pull.Head.SHA != head {
		t.Errorf("opened Pull Request = %+v, want wendy's open Pull Request of omnigrex/issue-1 at %s", pull, head)
	}

	fixture.must(fixture.fake.ClosePullRequest(writer, number))
	if err := fixture.fake.ClosePullRequest(writer, number); err == nil {
		t.Error("ClosePullRequest() of a closed Pull Request succeeded")
	}
	pull, err = fixture.client.GetPullRequest(context.Background(), fixture.token, owner, repository, number)
	fixture.must(err)
	if pull.State != "closed" {
		t.Errorf("closed Pull Request state = %q, want closed", pull.State)
	}
	listed, err := fixture.client.ListPullRequests(context.Background(), fixture.token, owner, repository, githubapi.ListPullRequestsRequest{Head: "omnigrex/issue-1"})
	fixture.must(err)
	for _, listed := range listed {
		if listed.Number == number && listed.State != "closed" {
			t.Errorf("listed Pull Request = %+v, want it closed", listed)
		}
	}
	fixture.deliver()
	closed := false
	for _, delivery := range fixture.inbox.deliveries {
		closed = closed || delivery.EventName == "pull_request" && delivery.Action == "closed"
	}
	if !closed {
		t.Error("no pull_request.closed delivery")
	}

	fixture.must(fixture.fake.ReopenPullRequest(writer, number))
	if err := fixture.fake.ReopenPullRequest(writer, number); err == nil {
		t.Error("ReopenPullRequest() of an open Pull Request succeeded")
	}
	pull, err = fixture.client.GetPullRequest(context.Background(), fixture.token, owner, repository, number)
	fixture.must(err)
	if pull.State != "open" {
		t.Errorf("reopened Pull Request state = %q, want open", pull.State)
	}
	fixture.deliver()
	reopened := false
	for _, delivery := range fixture.inbox.deliveries {
		reopened = reopened || delivery.EventName == "pull_request" && delivery.Action == "reopened"
	}
	if !reopened {
		t.Error("no pull_request.reopened delivery")
	}
	fixture.must(fixture.fake.MergePullRequest(writer, number))
	if err := fixture.fake.ReopenPullRequest(writer, number); err == nil {
		t.Error("ReopenPullRequest() of a merged Pull Request succeeded")
	}
}
