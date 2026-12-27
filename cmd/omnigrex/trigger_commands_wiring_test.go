package main

// Phase-two slice V5 review fix round 2 (integrity test gap D11c): the
// production composition gives the webhook Processor's Issue collaboration
// the configurable coordinator's trigger commands, so that a /omnigrex
// command that a Stage subscribes to is the coordinator's, and any other
// gets the collaboration feedback (V5 r1 D11). The test composes the
// Processor through configureGitHub, as run does, and reads the
// collaboration it was given.

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/store"
)

// triggerConsumer is a webhook consumer that decides its own trigger
// commands and records the conversations, as the configurable coordinator
// does.
type triggerConsumer struct{ webhook.Conversation }

func (triggerConsumer) ApplyPending(context.Context) (bool, error) { return false, nil }

func (triggerConsumer) Complete(context.Context, webhook.Claim, webhook.NormalizedEvent, json.RawMessage) error {
	return nil
}

func (triggerConsumer) SubscribesTriggerCommand(context.Context, string, string) (bool, error) {
	return true, nil
}

func (triggerConsumer) WorkflowTriggerCommands(context.Context, string) ([]collaboration.TriggerCommand, error) {
	return nil, nil
}

func TestTheProcessorsCollaborationTakesTheCoordinatorsTriggerCommands(t *testing.T) {
	const developerID, reviewerID = 101, 102
	directory := t.TempDir()
	developerKey, developerPublic := writeAppKey(t, directory, "developer.pem")
	reviewerKey, reviewerPublic := writeAppKey(t, directory, "reviewer.pem")
	secret := filepath.Join(directory, "webhook-secret")
	if err := os.WriteFile(secret, []byte("webhook-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	github := httptest.NewServer(authenticatingGitHub{
		keys:  map[int64]*rsa.PublicKey{developerID: developerPublic, reviewerID: reviewerPublic},
		slugs: map[int64]string{developerID: "acme-developer", reviewerID: "acme-reviewer"},
	})
	t.Cleanup(github.Close)
	services, err := configureGitHub(config.Config{
		GitHubAPIURL:         github.URL,
		GitHubDeveloperAppID: developerID, GitHubDeveloperPrivateKeyFile: developerKey,
		GitHubReviewerAppID: reviewerID, GitHubReviewerPrivateKeyFile: reviewerKey,
		GitHubWebhookSecretFile: secret,
		WebhookLeaseDuration:    30 * time.Second, WebhookPollInterval: time.Second, WorkflowEffectRetryDelay: 5 * time.Second,
	}, &store.Store{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("configureGitHub() error = %v", err)
	}
	processor, err := services.processor(triggerConsumer{})
	if err != nil {
		t.Fatalf("compose the webhook Processor: %v", err)
	}

	collaboration := reflect.ValueOf(processor).Elem().FieldByName("collaboration")
	if !collaboration.IsValid() || collaboration.IsNil() {
		t.Fatal("the webhook Processor has no Issue collaboration")
	}
	issue := collaboration.Elem()
	if issue.Kind() != reflect.Pointer || issue.Type() != reflect.TypeFor[*webhook.IssueCollaboration]() {
		t.Fatalf("the webhook Processor's collaboration is %s, want *webhook.IssueCollaboration", issue.Type())
	}
	triggers := issue.Elem().FieldByName("Triggers")
	if triggers.IsNil() || triggers.Elem().Type() != reflect.TypeFor[triggerConsumer]() {
		t.Errorf("the Issue collaboration's Triggers = %v, want the consumer's trigger commands", triggers)
	}
	conversation := issue.Elem().FieldByName("Conversation")
	if conversation.IsNil() || conversation.Elem().Type() != reflect.TypeFor[triggerConsumer]() {
		t.Errorf("the Issue collaboration's Conversation = %v, want the consumer's conversation", conversation)
	}
}
