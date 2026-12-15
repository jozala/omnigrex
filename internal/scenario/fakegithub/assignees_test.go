package fakegithub_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// Assigning an Issue records the request as POST
// /repos/{owner}/{repo}/issues/{number}/assignees does, with its assignees
// as an array, and the Issue then reports its assignees once.
func TestAssignRecordsTheAssigneesArrayAndReportsThem(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	carol := fixture.fake.AddUser("carol", fakegithub.Read)
	issue, err := fixture.fake.CreateIssue(alice, "Assignees", "Body")
	fixture.must(err)
	fixture.must(fixture.fake.Assign(alice, carol, issue))
	fixture.must(fixture.fake.Assign(alice, carol, issue))

	read, err := fixture.client.GetIssue(context.Background(), fixture.token, owner, repository, issue)
	fixture.must(err)
	if len(read.Assignees) != 1 || read.Assignees[0].Login != "carol" || read.Assignees[0].Type != "User" {
		t.Errorf("Issue assignees = %+v, want carol once", read.Assignees)
	}
	var bodies []string
	for _, mutation := range fixture.fake.Mutations() {
		if mutation.Method == "POST" && mutation.Path == fmt.Sprintf("/repos/%s/%s/issues/%d/assignees", owner, repository, issue) {
			bodies = append(bodies, mutation.Details["assignees"])
		}
	}
	if want := []string{`["carol"]`, `["carol"]`}; !slices.Equal(bodies, want) {
		t.Errorf("assignee requests = %q, want %q", bodies, want)
	}
}
