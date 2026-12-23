package webhook

import (
	"context"
	"encoding/json"
	"testing"
)

// editRecorder records the edits of Issues.
type editRecorder struct {
	Conversation
	edits []IssueEdit
}

func (recorder *editRecorder) IngestEdit(_ context.Context, edit IssueEdit) error {
	recorder.edits = append(recorder.edits, edit)
	return nil
}

// An edit tells the body that it replaced, an empty one included, and none when
// only the title changed, and whether that did.
func TestAnIssueEditTellsTheBodyItReplaced(t *testing.T) {
	text := func(value string) *string { return &value }
	for name, test := range map[string]struct {
		changes map[string]any
		want    *string
	}{
		"the body":       {map[string]any{"body": map[string]any{"from": "Hello"}}, text("Hello")},
		"an empty body":  {map[string]any{"body": map[string]any{"from": ""}}, text("")},
		"only the title": {map[string]any{"title": map[string]any{"from": "Greet"}}, nil},
		"both":           {map[string]any{"title": map[string]any{"from": "Greet"}, "body": map[string]any{"from": "Hello"}}, text("Hello")},
	} {
		payload, err := json.Marshal(map[string]any{
			"issue": map[string]any{"id": 2, "number": 3, "body": "Hello all"}, "sender": map[string]any{"id": 42, "login": "alice"}, "changes": test.changes,
		})
		if err != nil {
			t.Fatal(err)
		}
		recorder := &editRecorder{}
		adapter := &IssueCollaboration{Conversation: recorder}
		if err := adapter.ingestEdit(t.Context(), Claim{Delivery: Delivery{EventName: "issues", Action: "edited", RepositoryID: 1, IssueID: 2, IssueNumber: 3, Payload: payload}}); err != nil {
			t.Fatal(err)
		}
		if len(recorder.edits) != 1 || recorder.edits[0].Editor.Login != "alice" || recorder.edits[0].Issue.Body != "Hello all" {
			t.Fatalf("%s: edits = %+v, want one by alice", name, recorder.edits)
		}
		if _, title := test.changes["title"]; recorder.edits[0].TitleEdited != title {
			t.Errorf("%s: TitleEdited = %t, want %t", name, !title, title)
		}
		if got := recorder.edits[0].BodyBefore; (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
			t.Errorf("%s: BodyBefore = %v, want %v", name, got, test.want)
		}
	}
}
