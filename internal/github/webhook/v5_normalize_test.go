package webhook_test

// Phase-two slice V5 (plan sections 3.5 and 6.6): normalization of the
// deliveries behind the human triggers. V5 extends Normalize with
// issue_comment trigger commands and push, and passes every issues.labeled
// delivery to the coordinator, which decides whether a Stage subscribes to the
// label (github_label). The tests are written from the plan before the
// implementation.
//
// Expected API of package internal/github/webhook, beside the current one:
//
//	type NormalizedEvent struct {
//		...
//		// Command is set for an issue_comment.created delivery whose first
//		// nonblank line is "/omnigrex <name>" with a trigger command name.
//		Command *Command `json:"command,omitempty"`
//		// Push is set for a push delivery to a branch.
//		Push *Push `json:"push,omitempty"`
//	}
//	// Command is a trigger command and the comment that carries it; the
//	// comment's author is the event's Sender.
//	type Command struct {
//		Name string `json:"name"`
//	}
//	// Push is the branch a push updated, with its new head.
//	type Push struct {
//		Branch string `json:"branch"`
//		After  string `json:"after"`
//	}
//	// Actor gains the GitHub account type (User, Bot, Organization), so
//	// the coordinator ignores events that no User caused (Q16).
//	type Actor struct { ID int64; Login string; Type string `json:"type,omitempty"` }
//
// A trigger command name is a lowercase word of letters, digits, and inner
// hyphens, at most 32 characters, other than the clarification commands
// answer, steer, and amend (decision 0062), which the collaboration handler
// keeps.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

const (
	v5Repository = `"repository":{"id":9123,"name":"widgets","owner":{"login":"acme"}}`
	v5Issue      = `"issue":{"id":456,"number":12}`
	v5Sender     = `"sender":{"id":77,"login":"alice","type":"User"}`
)

func commentDelivery(action, issue, body, author string) webhook.Delivery {
	return webhook.Delivery{
		DeliveryID: validDeliveryID(), EventName: "issue_comment", Action: action,
		Payload: []byte(`{"action":"` + action + `",` + v5Repository + `,` + issue + `,"sender":` + author +
			`,"comment":{"id":3301,"body":` + quoted(body) + `,"created_at":"2026-12-01T10:00:00Z","user":` + author + `}}`),
	}
}

func quoted(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(text) + `"`
}

const alice = `{"id":77,"login":"alice","type":"User"}`

func normalized(t *testing.T, what string, delivery webhook.Delivery) *webhook.NormalizedEvent {
	t.Helper()
	result, err := webhook.Normalize(delivery)
	if err != nil {
		t.Fatalf("%s: Normalize() error = %v", what, err)
	}
	if result.Outcome != webhook.NormalizationSupported || result.Event == nil {
		t.Fatalf("%s: Normalize() = %#v, want a supported event", what, result)
	}
	return result.Event
}

func wantIgnored(t *testing.T, what string, delivery webhook.Delivery) {
	t.Helper()
	result, err := webhook.Normalize(delivery)
	if err != nil {
		t.Errorf("%s: Normalize() error = %v, want ignored", what, err)
		return
	}
	if result.Outcome != webhook.NormalizationIgnored || result.Event != nil {
		t.Errorf("%s: Normalize() = %#v, want ignored", what, result)
	}
}

func TestNormalizeIgnoresCommentsThatAreNoTriggerCommand(t *testing.T) {
	for name, delivery := range map[string]webhook.Delivery{
		"plain comment":                 commentDelivery("created", v5Issue, "Looks good to me.", alice),
		"command on a later line":       commentDelivery("created", v5Issue, "Please run it.\n/omnigrex release-notes", alice),
		"quoted command":                commentDelivery("created", v5Issue, "> /omnigrex release-notes", alice),
		"indented code command":         commentDelivery("created", v5Issue, "    /omnigrex release-notes", alice),
		"command with arguments":        commentDelivery("created", v5Issue, "/omnigrex release-notes now", alice),
		"bare /omnigrex":                commentDelivery("created", v5Issue, "/omnigrex", alice),
		"uppercase command":             commentDelivery("created", v5Issue, "/omnigrex Notes", alice),
		"command ending in a hyphen":    commentDelivery("created", v5Issue, "/omnigrex notes-", alice),
		"overlong command":              commentDelivery("created", v5Issue, "/omnigrex "+strings.Repeat("n", 33), alice),
		"another prefix":                commentDelivery("created", v5Issue, "/omnigrexx release-notes", alice),
		"answer command":                commentDelivery("created", v5Issue, "/omnigrex answer R1\n1. Yes.", alice),
		"steer command":                 commentDelivery("created", v5Issue, "/omnigrex steer\nKeep it small.", alice),
		"amend command":                 commentDelivery("created", v5Issue, "/omnigrex amend A1\nNo.", alice),
		"edited command":                commentDelivery("edited", v5Issue, "/omnigrex release-notes", alice),
		"deleted command":               commentDelivery("deleted", v5Issue, "/omnigrex release-notes", alice),
		"command on a Pull Request":     commentDelivery("created", `"issue":{"id":456,"number":12,"pull_request":{"url":"https://api.github.com/repos/acme/widgets/pulls/12"}}`, "/omnigrex release-notes", alice),
		"comment without a command, PR": commentDelivery("created", `"issue":{"id":456,"number":12,"pull_request":{"url":"x"}}`, "Nice.", alice),
	} {
		wantIgnored(t, name, delivery)
	}
}

func TestNormalizeRejectsIncompleteTriggerCommands(t *testing.T) {
	for name, delivery := range map[string]webhook.Delivery{
		"no Issue":          commentDelivery("created", `"issue":null`, "/omnigrex release-notes", alice),
		"no Issue number":   commentDelivery("created", `"issue":{"id":456}`, "/omnigrex release-notes", alice),
		"no comment author": commentDelivery("created", v5Issue, "/omnigrex release-notes", `null`),
		"anonymous author":  commentDelivery("created", v5Issue, "/omnigrex release-notes", `{"id":0,"login":""}`),
		"no comment identity": {
			DeliveryID: validDeliveryID(), EventName: "issue_comment", Action: "created",
			Payload: []byte(`{"action":"created",` + v5Repository + `,` + v5Issue + `,` + v5Sender + `,"comment":{"body":"/omnigrex release-notes","user":` + alice + `}}`),
		},
		"no action": {
			DeliveryID: validDeliveryID(), EventName: "issue_comment",
			Payload: []byte(`{` + v5Repository + `,` + v5Issue + `,` + v5Sender + `,"comment":{"id":1,"body":"/omnigrex release-notes","user":` + alice + `}}`),
		},
	} {
		if _, err := webhook.Normalize(delivery); !errors.Is(err, webhook.ErrMalformedPayload) {
			t.Errorf("%s: Normalize() error = %v, want ErrMalformedPayload", name, err)
		}
	}
}

func pushDelivery(fields string) webhook.Delivery {
	return webhook.Delivery{DeliveryID: validDeliveryID(), EventName: "push", Payload: []byte(`{` + v5Repository + `,` + fields + `}`)}
}

const (
	before = "1111111111111111111111111111111111111111"
	after  = "2222222222222222222222222222222222222222"
	zero   = "0000000000000000000000000000000000000000"
)

func TestNormalizeIgnoresPushesThatUpdateNoBranchHead(t *testing.T) {
	for name, delivery := range map[string]webhook.Delivery{
		"tag":            pushDelivery(`"ref":"refs/tags/v1.0.0","before":"` + zero + `","after":"` + after + `",` + v5Sender),
		"deleted branch": pushDelivery(`"ref":"refs/heads/feature","before":"` + before + `","after":"` + zero + `","deleted":true,` + v5Sender),
		"other ref":      pushDelivery(`"ref":"refs/notes/commits","before":"` + before + `","after":"` + after + `",` + v5Sender),
	} {
		wantIgnored(t, name, delivery)
	}
}

func TestNormalizeRejectsIncompletePushes(t *testing.T) {
	for name, delivery := range map[string]webhook.Delivery{
		"no ref":        pushDelivery(`"before":"` + before + `","after":"` + after + `",` + v5Sender),
		"no head":       pushDelivery(`"ref":"refs/heads/feature","before":"` + before + `",` + v5Sender),
		"no sender":     pushDelivery(`"ref":"refs/heads/feature","before":"` + before + `","after":"` + after + `"`),
		"empty branch":  pushDelivery(`"ref":"refs/heads/","before":"` + before + `","after":"` + after + `",` + v5Sender),
		"no repository": {DeliveryID: validDeliveryID(), EventName: "push", Payload: []byte(`{"ref":"refs/heads/feature","before":"` + before + `","after":"` + after + `",` + v5Sender + `}`)},
		"not JSON":      {DeliveryID: validDeliveryID(), EventName: "push", Payload: []byte(`{`)},
	} {
		if _, err := webhook.Normalize(delivery); !errors.Is(err, webhook.ErrMalformedPayload) {
			t.Errorf("%s: Normalize() error = %v, want ErrMalformedPayload", name, err)
		}
	}
}

// Every label added to an Issue may be a github_label trigger, which only the
// Work Item's Definition can tell, so Normalize passes it on with its sender.
func TestNormalizePassesEveryIssueLabelOn(t *testing.T) {
	for _, label := range []string{"bug", "work:redo", "needs release notes", "Omnigrex:Notes"} {
		event := normalized(t, label, bindingDelivery(bindingRepository+`,`+v5Sender+`,"issue":{"id":456,"number":12},"label":{"name":"`+label+`"}`))
		if event.Label != label || event.WorkflowBinding != nil {
			t.Errorf("Normalize(%s) = label %q binding %#v, want the label without a binding", label, event.Label, event.WorkflowBinding)
		}
		if event.Sender == nil || event.Sender.ID != 77 {
			t.Errorf("Normalize(%s) Sender = %#v, want the sender", label, event.Sender)
		}
	}
	// A removed label triggers nothing (edge-triggered on addition), but it
	// may be an indicator, which Omnigrex restores (V12, plan section 3.11),
	// so its removal is passed on with its sender.
	removed := normalized(t, "removed label", webhook.Delivery{
		DeliveryID: validDeliveryID(), EventName: "issues", Action: "unlabeled",
		Payload: []byte(`{"action":"unlabeled",` + bindingRepository + `,` + v5Sender + `,"issue":{"id":456,"number":12},"label":{"name":"work:redo"}}`),
	})
	if removed.Action != "unlabeled" || removed.Label != "work:redo" || removed.WorkflowBinding != nil || removed.Sender == nil || removed.Sender.ID != 77 {
		t.Errorf("Normalize(removed label) = %#v, want the removal of work:redo by its sender, without a binding", removed)
	}
}
