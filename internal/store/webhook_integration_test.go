//go:build integration

package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/store"
)

func TestInsertWebhookDeliveryDeduplicatesDeliveryID(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	delivery := webhookDelivery(uuid.NewString())
	if inserted, err := inbox.InsertWebhookDelivery(ctx, delivery); err != nil || !inserted {
		t.Fatalf("first InsertWebhookDelivery() = (%t, %v), want inserted", inserted, err)
	}
	changed := delivery
	changed.Payload = []byte(`{"action":"reopened"}`)
	if inserted, err := inbox.InsertWebhookDelivery(ctx, changed); err != nil || inserted {
		t.Fatalf("duplicate InsertWebhookDelivery() = (%t, %v), want deduplicated", inserted, err)
	}
	var count int
	var payload []byte
	if err := pool.QueryRow(ctx, `SELECT count(*), min(payload) FROM webhook_deliveries WHERE delivery_id = $1`, delivery.DeliveryID).Scan(&count, &payload); err != nil {
		t.Fatal(err)
	}
	if count != 1 || string(payload) != string(delivery.Payload) {
		t.Fatalf("stored deliveries = %d with payload %s, want the first delivery once", count, payload)
	}
	claim := claimWebhook(t, inbox, ctx, "processor")
	if claim.DeliveryID != delivery.DeliveryID || claim.EventName != delivery.EventName || claim.Action != delivery.Action ||
		claim.RepositoryID != delivery.RepositoryID || claim.IssueNumber != delivery.IssueNumber ||
		claim.Headers["X-GitHub-Event"] != "issues" || string(claim.Payload) != string(delivery.Payload) || claim.AttemptCount != 1 {
		t.Fatalf("claimed delivery = %#v, want the inserted delivery", claim)
	}
}

func TestClaimWebhookDeliveryReclaimsExpiredLeaseAndFencesOldOwner(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	insertWebhook(t, inbox, ctx, uuid.NewString())
	first := claimWebhook(t, inbox, ctx, "first-processor")
	if claim, err := inbox.ClaimDelivery(ctx, "second-processor", time.Minute); err != nil || claim != nil {
		t.Fatalf("ClaimDelivery() under a live lease = (%#v, %v), want nothing", claim, err)
	}
	expireWebhookLease(t, pool, ctx, first.DeliveryID)
	second := claimWebhook(t, inbox, ctx, "second-processor")
	if second.DeliveryID != first.DeliveryID || second.ClaimToken == first.ClaimToken || second.AttemptCount != 2 {
		t.Fatalf("reclaimed delivery = %#v, want a new claim of the same delivery", second)
	}
	if err := inbox.CompleteIgnored(ctx, first.DeliveryID, first.ClaimToken); !errors.Is(err, store.ErrWebhookClaimLost) {
		t.Fatalf("old owner CompleteIgnored() error = %v, want ErrWebhookClaimLost", err)
	}
	if err := inbox.AcknowledgeFailure(ctx, first.DeliveryID, first.ClaimToken, first.AttemptCount, errors.New("stale"), true, 0); !errors.Is(err, store.ErrWebhookClaimLost) {
		t.Fatalf("old owner AcknowledgeFailure() error = %v, want ErrWebhookClaimLost", err)
	}
	if err := inbox.CompleteIgnored(ctx, second.DeliveryID, second.ClaimToken); err != nil {
		t.Fatalf("new owner CompleteIgnored() error = %v", err)
	}
	if status, _ := webhookStatus(t, pool, ctx, second.DeliveryID); status != "IGNORED" {
		t.Fatalf("completed delivery status = %s, want IGNORED", status)
	}
}

func TestClaimWebhookDeliveryAllowsConcurrentProcessorsToSkipLockedRows(t *testing.T) {
	t.Parallel()
	databases, _ := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const deliveries = 6
	for range deliveries {
		insertWebhook(t, databases[0].WebhookInbox(), ctx, uuid.NewString())
	}
	var mutex sync.Mutex
	claimed := map[string]int{}
	var wait sync.WaitGroup
	for index := range 2 * deliveries {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			claim, err := databases[index%2].WebhookInbox().ClaimDelivery(ctx, fmt.Sprintf("processor-%d", index), time.Minute)
			if err != nil {
				t.Errorf("concurrent ClaimDelivery() error = %v", err)
				return
			}
			if claim != nil {
				mutex.Lock()
				claimed[claim.DeliveryID]++
				mutex.Unlock()
			}
		}(index)
	}
	wait.Wait()
	if len(claimed) != deliveries {
		t.Fatalf("concurrent processors claimed %d distinct deliveries, want %d", len(claimed), deliveries)
	}
	for deliveryID, claims := range claimed {
		if claims != 1 {
			t.Fatalf("delivery %s was claimed %d times", deliveryID, claims)
		}
	}
}

func TestWebhookFailureAcknowledgementBoundsRetryablePoisonAndFencesAttempt(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	deliveryID := uuid.NewString()
	insertWebhook(t, inbox, ctx, deliveryID)
	for attempt := 1; attempt <= 3; attempt++ {
		claim := claimWebhook(t, inbox, ctx, "poison-processor")
		if claim.AttemptCount != attempt {
			t.Fatalf("attempt %d claim = %#v", attempt, claim)
		}
		if err := inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount+1, errors.New("wrong attempt"), true, 0); !errors.Is(err, store.ErrWebhookClaimLost) {
			t.Fatalf("AcknowledgeFailure() with another attempt error = %v, want ErrWebhookClaimLost", err)
		}
		if err := inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, fmt.Errorf("poison %d", attempt), true, 0); err != nil {
			t.Fatalf("AcknowledgeFailure() attempt %d error = %v", attempt, err)
		}
	}
	if status, lastError := webhookStatus(t, pool, ctx, deliveryID); status != "FAILED" || lastError != "poison 3" {
		t.Fatalf("exhausted poison = (%s, %q), want FAILED with the last cause", status, lastError)
	}
	if claim, err := inbox.ClaimDelivery(ctx, "poison-processor", time.Minute); err != nil || claim != nil {
		t.Fatalf("ClaimDelivery() after exhaustion = (%#v, %v), want nothing", claim, err)
	}
}

func TestWebhookFailureAcknowledgementKeepsTransientFailureRetryableAfterDelay(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	deliveryID := uuid.NewString()
	insertWebhook(t, inbox, ctx, deliveryID)
	claim := claimWebhook(t, inbox, ctx, "transient-processor")
	if err := inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, errors.New("temporarily unavailable"), true, time.Minute); err != nil {
		t.Fatal(err)
	}
	if status, lastError := webhookStatus(t, pool, ctx, deliveryID); status != "PENDING" || lastError != "temporarily unavailable" {
		t.Fatalf("transient failure = (%s, %q), want PENDING with the cause", status, lastError)
	}
	if early, err := inbox.ClaimDelivery(ctx, "transient-processor", time.Minute); err != nil || early != nil {
		t.Fatalf("ClaimDelivery() before the retry delay = (%#v, %v), want nothing", early, err)
	}
	passTime(t, pool, ctx, time.Minute)
	if retried := claimWebhook(t, inbox, ctx, "transient-processor"); retried.DeliveryID != deliveryID || retried.AttemptCount != 2 {
		t.Fatalf("retried claim = %#v", retried)
	}
}

func TestWebhookFailureAcknowledgementTerminallyFailsDeterministicError(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	deliveryID := uuid.NewString()
	insertWebhook(t, inbox, ctx, deliveryID)
	claim := claimWebhook(t, inbox, ctx, "deterministic-processor")
	if err := inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, errors.New("malformed payload"), false, time.Minute); err != nil {
		t.Fatal(err)
	}
	if status, lastError := webhookStatus(t, pool, ctx, deliveryID); status != "FAILED" || lastError != "malformed payload" {
		t.Fatalf("deterministic failure = (%s, %q), want FAILED", status, lastError)
	}
}

func TestClaimWebhookDeliveryOrdersDueRetriesAndKeepsImmediateRetriesBehindFreshWork(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	poisonID := uuid.NewString()
	insertWebhook(t, inbox, ctx, poisonID)
	poison := claimWebhook(t, inbox, ctx, "processor")
	if err := inbox.AcknowledgeFailure(ctx, poison.DeliveryID, poison.ClaimToken, poison.AttemptCount, errors.New("retrying poison"), true, 0); err != nil {
		t.Fatal(err)
	}
	freshID := uuid.NewString()
	insertWebhook(t, inbox, ctx, freshID)
	if next := claimWebhook(t, inbox, ctx, "processor"); next.DeliveryID != freshID {
		t.Fatalf("claim after an immediate retry = %s, want the fresh delivery %s", next.DeliveryID, freshID)
	}

	delayed := claimWebhook(t, inbox, ctx, "processor")
	if delayed.DeliveryID != poisonID {
		t.Fatalf("claim = %s, want the immediate retry %s once fresh work is claimed", delayed.DeliveryID, poisonID)
	}
	if err := inbox.AcknowledgeFailure(ctx, delayed.DeliveryID, delayed.ClaimToken, delayed.AttemptCount, errors.New("delayed"), true, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	passTime(t, pool, ctx, 150*time.Millisecond)
	laterID := uuid.NewString()
	insertWebhook(t, inbox, ctx, laterID)
	if next := claimWebhook(t, inbox, ctx, "processor"); next.DeliveryID != poisonID {
		t.Fatalf("claim = %s, want the due delayed retry %s before later fresh work", next.DeliveryID, poisonID)
	}
	if next := claimWebhook(t, inbox, ctx, "processor"); next.DeliveryID != laterID {
		t.Fatalf("claim = %s, want the later fresh delivery %s", next.DeliveryID, laterID)
	}
}

func TestClaimWebhookDeliveryFailsExpiredExhaustedPoisonBeforeClaimingValidWork(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	poisonID := uuid.NewString()
	insertWebhook(t, inbox, ctx, poisonID)
	for attempt := 1; attempt <= 3; attempt++ {
		claim := claimWebhook(t, inbox, ctx, "crashing-processor")
		if claim.DeliveryID != poisonID {
			t.Fatalf("attempt %d claimed %s", attempt, claim.DeliveryID)
		}
		expireWebhookLease(t, pool, ctx, poisonID)
	}
	validID := uuid.NewString()
	insertWebhook(t, inbox, ctx, validID)
	if next := claimWebhook(t, inbox, ctx, "processor"); next.DeliveryID != validID {
		t.Fatalf("claim = %s, want the valid delivery %s", next.DeliveryID, validID)
	}
	if status, lastError := webhookStatus(t, pool, ctx, poisonID); status != "FAILED" || lastError != "webhook delivery attempt limit exhausted" {
		t.Fatalf("exhausted crashing poison = (%s, %q), want FAILED", status, lastError)
	}
}

func TestExpiredWebhookClaimCannotCompleteOrFail(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	inbox := databases[0].WebhookInbox()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	deliveryID := uuid.NewString()
	insertWebhook(t, inbox, ctx, deliveryID)
	claim := claimWebhook(t, inbox, ctx, "expired-processor")
	expireWebhookLease(t, pool, ctx, deliveryID)
	if err := inbox.CompleteIgnored(ctx, claim.DeliveryID, claim.ClaimToken); !errors.Is(err, store.ErrWebhookClaimLost) {
		t.Fatalf("expired CompleteIgnored() error = %v, want ErrWebhookClaimLost", err)
	}
	if err := inbox.AcknowledgeFailure(ctx, claim.DeliveryID, claim.ClaimToken, claim.AttemptCount, errors.New("late"), false, 0); !errors.Is(err, store.ErrWebhookClaimLost) {
		t.Fatalf("expired AcknowledgeFailure() error = %v, want ErrWebhookClaimLost", err)
	}
	if status, _ := webhookStatus(t, pool, ctx, deliveryID); status != "PROCESSING" {
		t.Fatalf("expired claim changed the delivery to %s", status)
	}
}

func webhookDelivery(deliveryID string) webhook.Delivery {
	return webhook.Delivery{
		DeliveryID:      deliveryID,
		EventName:       "issues",
		Action:          "closed",
		RepositoryID:    9123,
		RepositoryOwner: "owner",
		RepositoryName:  "repo",
		IssueID:         456,
		IssueNumber:     12,
		Headers:         map[string]string{"X-GitHub-Event": "issues"},
		Payload:         []byte(`{"action":"closed"}`),
	}
}

func insertWebhook(t *testing.T, inbox store.WebhookInbox, ctx context.Context, deliveryID string) {
	t.Helper()
	if inserted, err := inbox.InsertWebhookDelivery(ctx, webhookDelivery(deliveryID)); err != nil || !inserted {
		t.Fatalf("InsertWebhookDelivery(%s) = (%t, %v), want inserted", deliveryID, inserted, err)
	}
	// Received times order fresh work; keep them distinct.
	time.Sleep(2 * time.Millisecond)
}

func claimWebhook(t *testing.T, inbox store.WebhookInbox, ctx context.Context, owner string) *webhook.Claim {
	t.Helper()
	claim, err := inbox.ClaimDelivery(ctx, owner, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("ClaimDelivery(%s) = (%#v, %v), want a claim", owner, claim, err)
	}
	return claim
}

func expireWebhookLease(t *testing.T, pool *pgxpool.Pool, ctx context.Context, deliveryID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE webhook_deliveries SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE delivery_id = $1`, deliveryID); err != nil {
		t.Fatal(err)
	}
}

func webhookStatus(t *testing.T, pool *pgxpool.Pool, ctx context.Context, deliveryID string) (string, string) {
	t.Helper()
	var status, lastError string
	if err := pool.QueryRow(ctx, `SELECT status, COALESCE(last_error, '') FROM webhook_deliveries WHERE delivery_id = $1`, deliveryID).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	return status, lastError
}
