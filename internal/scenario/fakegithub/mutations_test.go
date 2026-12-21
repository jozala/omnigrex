package fakegithub_test

// The mutation log is the ordered effect record that goldens and the F2
// parity checks compare, so each entry carries a normalized semantic payload
// and never depends on object identities the fake allocates for other
// reasons, such as token minting or unrelated objects.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestMutationLogNamesLabelsInRequestOrder(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Labels", "Body")
	fixture.must(err)

	if _, err := fixture.client.AddIssueLabels(ctx, fixture.token, owner, repository, issue, []string{"zeta", "alpha"}); err != nil {
		t.Fatalf("AddIssueLabels() error = %v", err)
	}
	fixture.must(fixture.fake.AddLabel(alice, issue, "omnigrex:run"))
	if err := fixture.client.RemoveIssueLabel(ctx, fixture.token, owner, repository, issue, "zeta"); err != nil {
		t.Fatalf("RemoveIssueLabel() error = %v", err)
	}

	requireMutations(t, fixture.fake.Mutations(), []semanticMutation{
		{actorRequest{"alice", http.MethodPost, path("/issues")}, nil},
		{actorRequest{developerBot, http.MethodPost, path("/issues/1/labels")}, map[string]string{"labels": "zeta,alpha"}},
		{actorRequest{"alice", http.MethodPost, path("/issues/1/labels")}, map[string]string{"labels": "omnigrex:run"}},
		{actorRequest{developerBot, http.MethodDelete, path("/issues/1/labels/zeta")}, map[string]string{"labels": "zeta"}},
	})
}

// checkRunScenario creates an Issue and reports one check run twice on the
// default-branch head. With noise it first mints installation tokens, reads,
// and creates unrelated objects, none of which concerns the check run.
func checkRunScenario(t *testing.T, noise bool) (*fixture, string) {
	t.Helper()
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Checks", "Body")
	fixture.must(err)
	if noise {
		for range 3 {
			if _, err := fixture.client.CreateInstallationToken(ctx, fixture.fake.AppJWT(developerApp), installationID); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.client.GetIssue(ctx, fixture.token, owner, repository, issue); err != nil {
				t.Fatal(err)
			}
		}
		unrelated, err := fixture.fake.CreateIssue(alice, "Unrelated", "Body")
		fixture.must(err)
		fixture.must(fixture.fake.Comment(alice, unrelated, "Unrelated comment."))
	}
	head := fixture.fake.DefaultBranchHead()
	fixture.must(fixture.fake.SetCheckRun(head, "ci/test", "in_progress", ""))
	fixture.must(fixture.fake.SetCheckRun(head, "ci/test", "completed", "failure"))
	return fixture, head
}

func checkRunMutations(mutations []fakegithub.Mutation) []fakegithub.Mutation {
	var selected []fakegithub.Mutation
	for _, mutation := range mutations {
		if strings.Contains(mutation.Path, "/check-runs") {
			selected = append(selected, mutation)
		}
	}
	return selected
}

func TestMutationLogIsIndependentOfTokenMintingAndUnrelatedObjects(t *testing.T) {
	quiet, head := checkRunScenario(t, false)
	noisy, noisyHead := checkRunScenario(t, true)
	if head != noisyHead {
		t.Fatalf("default-branch heads differ: %s and %s", head, noisyHead)
	}

	want := checkRunMutations(quiet.fake.Mutations())
	got := checkRunMutations(noisy.fake.Mutations())
	if len(want) != 2 || len(got) != len(want) {
		t.Fatalf("check-run mutations = %+v and %+v, want the creation and the update in both", want, got)
	}
	for index := range want {
		if want[index].Actor != got[index].Actor || want[index].Method != got[index].Method || want[index].Path != got[index].Path ||
			len(want[index].Details) != len(got[index].Details) {
			t.Fatalf("check-run mutation %d differs with unrelated activity: %+v and %+v", index+1, want[index], got[index])
		}
		for key, value := range want[index].Details {
			if got[index].Details[key] != value {
				t.Fatalf("check-run mutation %d differs with unrelated activity: %+v and %+v", index+1, want[index], got[index])
			}
		}
	}

	// The update is identified by the check run's head SHA and name, never
	// by the numeric identity the fake allocated for it.
	update := want[1]
	for key, value := range map[string]string{"name": "ci/test", "head_sha": head, "status": "completed", "conclusion": "failure"} {
		if update.Details[key] != value {
			t.Fatalf("check-run update %+v has %s=%q, want %q", update, key, update.Details[key], value)
		}
	}
	checks, err := quiet.client.GetCheckRuns(context.Background(), quiet.token, owner, repository, repositoryID, head)
	quiet.must(err)
	if len(checks) != 1 {
		t.Fatalf("GetCheckRuns() = %+v, want one check run", checks)
	}
	if id := strconv.FormatInt(checks[0].ID, 10); strings.Contains(update.Path, id) {
		t.Fatalf("check-run update path %s embeds the allocated check-run ID %s", update.Path, id)
	}
}
