package fakegithub_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// An App creates a branch at a commit and writes a file onto it through the
// contents API, as GitHub lets it: the first write adds the file, a second
// one needs the blob sha the contents API reports and adds a commit on top,
// each with its message. Writes to a missing branch, with a stale sha, or
// onto the default branch are refused, and so is a second branch of the same
// name. Each write and the branch creation are pushes by the App bot.
func TestAnAppWritesAFileOntoANewBranchThroughTheContentsAPI(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	const branch = "omnigrex/issue-1/publish-plan"
	const file = "docs/plans/plan-1.md"
	base := fixture.fake.DefaultBranchHead()
	write := func(content, sha, branch string) (int, map[string]any) {
		var answer map[string]any
		body := map[string]string{"message": "Add the plan", "content": base64.StdEncoding.EncodeToString([]byte(content)), "branch": branch}
		if sha != "" {
			body["sha"] = sha
		}
		status, _ := fixture.call(http.MethodPut, path("/contents/"+file), body, &answer)
		return status, answer
	}

	if status, _ := write("Plan one.\n", "", branch); status != http.StatusNotFound {
		t.Errorf("write onto a missing branch = HTTP %d, want 404", status)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/refs"), map[string]string{"ref": "refs/heads/" + branch, "sha": base}, nil); status != http.StatusCreated {
		t.Fatalf("branch creation = HTTP %d, want 201", status)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/refs"), map[string]string{"ref": "refs/heads/" + branch, "sha": base}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("second creation of the branch = HTTP %d, want 422", status)
	}
	if head, found := fixture.fake.Branch(branch); !found || head != base {
		t.Fatalf("branch head = %q (found %t), want the default branch head %s", head, found, base)
	}

	status, first := write("Plan one.\n", "", branch)
	if status != http.StatusCreated {
		t.Fatalf("first write = HTTP %d, want 201", status)
	}
	firstHead := first["commit"].(map[string]any)["sha"].(string)
	if head, _ := fixture.fake.Branch(branch); head != firstHead {
		t.Errorf("branch head = %s, want the written commit %s", head, firstHead)
	}
	if message, found := fixture.fake.CommitMessage(firstHead); !found || message != "Add the plan" {
		t.Errorf("CommitMessage(first) = %q, %t, want the written message", message, found)
	}
	if _, found := fixture.fake.CommitMessage(base); found {
		t.Error("CommitMessage(base) found a message for a commit no App wrote through the contents API")
	}
	content, err := fixture.client.FetchRepositoryFile(ctx, fixture.token, owner, repository, file, firstHead)
	fixture.must(err)
	if string(content) != "Plan one.\n" {
		t.Errorf("written file = %q, want the content as sent", content)
	}

	if status, _ := write("Plan two.\n", "", branch); status != http.StatusUnprocessableEntity {
		t.Errorf("update without the blob sha = HTTP %d, want 422", status)
	}
	if status, _ := write("Plan two.\n", "0000000000000000000000000000000000000001", branch); status != http.StatusConflict {
		t.Errorf("update with a stale blob sha = HTTP %d, want 409", status)
	}
	var existing map[string]any
	fixture.call(http.MethodGet, path("/contents/"+file+"?ref="+firstHead), nil, &existing)
	status, second := write("Plan two.\n", existing["sha"].(string), branch)
	if status != http.StatusOK {
		t.Fatalf("update with the blob sha = HTTP %d, want 200", status)
	}
	secondHead := second["commit"].(map[string]any)["sha"].(string)
	behind, err := fixture.client.CommitsBehind(ctx, fixture.token, owner, repository, firstHead, secondHead)
	fixture.must(err)
	if behind != 0 {
		t.Errorf("the second write lacks %d commits of the first, want a fast-forward", behind)
	}

	if status, _ := write("Plan one.\n", "", "main"); status != http.StatusConflict {
		t.Errorf("write onto the default branch = HTTP %d, want 409", status)
	}

	var pushes, writes []fakegithub.Mutation
	for _, mutation := range fixture.fake.Mutations() {
		switch {
		case mutation.Method == "PUSH" && mutation.Details["branch"] == branch:
			pushes = append(pushes, mutation)
		case mutation.Method == http.MethodPut && mutation.Path == path("/contents/"+file):
			writes = append(writes, mutation)
		}
	}
	if len(pushes) != 3 || pushes[0].Details["after"] != base || pushes[1].Details["before"] != base ||
		pushes[2].Details["before"] != firstHead || pushes[2].Details["after"] != secondHead {
		t.Errorf("pushes of %s = %+v, want the creation and the two fast-forward writes", branch, pushes)
	}
	for _, mutation := range append(pushes, writes...) {
		if mutation.Actor != developerBot {
			t.Errorf("mutation %+v, want it by %s", mutation, developerBot)
		}
	}
	if len(writes) != 2 || writes[0].Details["branch"] != branch || writes[0].Details["message"] != "Add the plan" || writes[1].Details["path"] != file {
		t.Errorf("contents writes = %+v, want the two writes with their branch, path, and message", writes)
	}
}
