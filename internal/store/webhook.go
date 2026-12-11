package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/github/webhook"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/uuidtext"
)

// ErrWebhookClaimLost means a lease operation was attempted without the current claim token.
var ErrWebhookClaimLost = errors.New("webhook delivery claim lost")

const (
	maximumWebhookRetryDelay = 365 * 24 * time.Hour
	webhookMaxAttempts       = 3
)

// WebhookInbox is the PostgreSQL binding of webhook intake: the Handler's
// durable insert boundary, the Processor's inbox, and the deliveries the
// GitHub provider's intake completes for the configurable coordinator.
type WebhookInbox interface {
	webhook.DeliveryInbox
	webhook.Inbox
	githubprovider.Deliveries
}

// WebhookInbox binds webhook intake to the durable delivery inbox.
func (store *Store) WebhookInbox() WebhookInbox { return webhookInbox{store: store} }

type webhookInbox struct{ store *Store }

// InsertWebhookDelivery implements webhook.DeliveryInbox: it writes an
// authenticated delivery once, deduplicated by delivery ID.
func (inbox webhookInbox) InsertWebhookDelivery(ctx context.Context, delivery webhook.Delivery) (bool, error) {
	headers, err := json.Marshal(delivery.Headers)
	if err != nil {
		return false, fmt.Errorf("encode webhook headers: %w", err)
	}
	result, err := inbox.store.pool.Exec(ctx, `
INSERT INTO webhook_deliveries (
    delivery_id, event_name, action, repository_id, repository_owner,
    repository_name, issue_id, issue_number, headers, payload, max_attempts
)
VALUES ($1, $2, NULLIF($3, ''), NULLIF($4::BIGINT, 0), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7::BIGINT, 0), NULLIF($8::BIGINT, 0), $9, $10, $11)
ON CONFLICT (delivery_id) DO NOTHING`,
		delivery.DeliveryID, delivery.EventName, delivery.Action, delivery.RepositoryID, delivery.RepositoryOwner,
		delivery.RepositoryName, delivery.IssueID, delivery.IssueNumber, headers, delivery.Payload, webhookMaxAttempts)
	if err != nil {
		return false, fmt.Errorf("insert webhook delivery: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

// ClaimDelivery implements webhook.Inbox. It atomically fails exhausted
// deliveries and leases the next pending or expired one; a due delayed retry
// is ordered by its due time and an immediate retry stays behind fresh work.
func (inbox webhookInbox) ClaimDelivery(ctx context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	if strings.TrimSpace(owner) == "" {
		return nil, errors.New("claim webhook delivery: owner is empty")
	}
	if lease < time.Microsecond {
		return nil, errors.New("claim webhook delivery: lease must be at least one microsecond")
	}
	claimToken, err := randomUUID()
	if err != nil {
		return nil, fmt.Errorf("claim webhook delivery: %w", err)
	}

	var claim webhook.Claim
	var headers []byte
	err = inbox.store.pool.QueryRow(ctx, `
WITH exhausted AS (
    UPDATE webhook_deliveries AS delivery
    SET status = 'FAILED',
        retry_at = NULL,
        claim_owner = NULL,
        claim_token = NULL,
        claimed_at = NULL,
        lease_expires_at = NULL,
        processed_at = clock_timestamp(),
        last_error = COALESCE(last_error, 'webhook delivery attempt limit exhausted')
    WHERE (status = 'PENDING'
       OR (status = 'PROCESSING' AND lease_expires_at <= clock_timestamp()))
      AND attempt_count >= max_attempts
    RETURNING delivery_id
), claimable AS (
    SELECT delivery_id
    FROM webhook_deliveries AS delivery
    WHERE delivery.attempt_count < delivery.max_attempts
      AND (delivery.status = 'PENDING'
       OR (delivery.status = 'PROCESSING' AND delivery.lease_expires_at <= clock_timestamp()))
      AND (delivery.retry_at IS NULL OR delivery.retry_at <= clock_timestamp())
    -- A due delayed retry is ordered by its due time; immediate retries stay behind fresh work.
    ORDER BY CASE WHEN delivery.attempt_count > 0 AND delivery.retry_at IS NULL
                  THEN statement_timestamp() ELSE COALESCE(delivery.retry_at, delivery.received_at) END,
             delivery.attempt_count, delivery.delivery_id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE webhook_deliveries AS delivery
SET status = 'PROCESSING',
    retry_at = NULL,
    attempt_count = delivery.attempt_count + 1,
    claim_owner = $1,
    claim_token = $2,
    claimed_at = clock_timestamp(),
    lease_expires_at = clock_timestamp() + $3 * interval '1 microsecond',
    processed_at = NULL,
    last_error = NULL
FROM claimable
WHERE delivery.delivery_id = claimable.delivery_id
RETURNING delivery.delivery_id::text, delivery.event_name, COALESCE(delivery.action, ''),
          COALESCE(delivery.repository_id, 0), COALESCE(delivery.repository_owner, ''), COALESCE(delivery.repository_name, ''),
          COALESCE(delivery.issue_id, 0), COALESCE(delivery.issue_number, 0),
          delivery.headers, delivery.payload, delivery.claim_token::text, delivery.attempt_count,
          delivery.received_at`, owner, claimToken, lease.Microseconds()).Scan(
		&claim.DeliveryID,
		&claim.EventName,
		&claim.Action,
		&claim.RepositoryID,
		&claim.RepositoryOwner,
		&claim.RepositoryName,
		&claim.IssueID,
		&claim.IssueNumber,
		&headers,
		&claim.Payload,
		&claim.ClaimToken,
		&claim.AttemptCount,
		&claim.ReceivedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim webhook delivery: %w", err)
	}
	if err := json.Unmarshal(headers, &claim.Headers); err != nil {
		return nil, fmt.Errorf("decode claimed webhook headers: %w", err)
	}
	return &claim, nil
}

// CompleteIgnored implements webhook.Inbox: it completes a claimed delivery
// that carries no coordinator event.
func (inbox webhookInbox) CompleteIgnored(ctx context.Context, deliveryID, claimToken string) error {
	return inbox.complete(ctx, deliveryID, claimToken, "IGNORED", "complete ignored webhook delivery")
}

// CompleteDelivery implements githubprovider.Deliveries: it completes a claimed
// delivery whose event the coordinator applied.
func (inbox webhookInbox) CompleteDelivery(ctx context.Context, deliveryID, claimToken string) error {
	return inbox.complete(ctx, deliveryID, claimToken, "PROCESSED", "complete processed webhook delivery")
}

// complete settles a delivery that is still claimed under claimToken with a
// live lease in its final status.
func (inbox webhookInbox) complete(ctx context.Context, deliveryID, claimToken, status, action string) error {
	if !validUUID(deliveryID) || !validUUID(claimToken) {
		return ErrWebhookClaimLost
	}
	result, err := inbox.store.pool.Exec(ctx, `
UPDATE webhook_deliveries
SET status = $3, claim_owner = NULL, claim_token = NULL, claimed_at = NULL,
    lease_expires_at = NULL, processed_at = clock_timestamp(), last_error = NULL
WHERE delivery_id = $1 AND status = 'PROCESSING' AND claim_token = $2
  AND lease_expires_at > clock_timestamp()`, deliveryID, claimToken, status)
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	if result.RowsAffected() != 1 {
		return ErrWebhookClaimLost
	}
	return nil
}

// AcknowledgeFailure implements webhook.Inbox. A retryable failure within
// the attempt budget releases the delivery for a retry after retryDelay; any
// other failure fails it.
func (inbox webhookInbox) AcknowledgeFailure(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, retryDelay time.Duration) error {
	if cause == nil {
		return errors.New("acknowledge webhook delivery failure: cause is nil")
	}
	if retryDelay < 0 || retryDelay > maximumWebhookRetryDelay {
		return fmt.Errorf("acknowledge webhook delivery failure: retry delay must be between zero and %s", maximumWebhookRetryDelay)
	}
	if !validUUID(deliveryID) || !validUUID(claimToken) || attemptCount <= 0 {
		return ErrWebhookClaimLost
	}
	result, err := inbox.store.pool.Exec(ctx, `
UPDATE webhook_deliveries
SET status = CASE WHEN $5 AND attempt_count < max_attempts THEN 'PENDING' ELSE 'FAILED' END,
    retry_at = CASE WHEN $5 AND attempt_count < max_attempts AND $6::BIGINT > 0
                    THEN clock_timestamp() + $6 * interval '1 microsecond' ELSE NULL END,
    claim_owner = NULL,
    claim_token = NULL,
    claimed_at = NULL,
    lease_expires_at = NULL,
    processed_at = CASE WHEN $5 AND attempt_count < max_attempts THEN NULL ELSE clock_timestamp() END,
    last_error = $4
WHERE delivery_id = $1
  AND status = 'PROCESSING'
  AND claim_token = $2
  AND attempt_count = $3
  AND lease_expires_at > clock_timestamp()`, deliveryID, claimToken, attemptCount, cause.Error(), retryable, retryDelay.Microseconds())
	if err != nil {
		return fmt.Errorf("acknowledge webhook delivery failure: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrWebhookClaimLost
	}
	return nil
}

func randomUUID() (string, error) {
	value, err := uuidtext.NewRandom()
	if err != nil {
		return "", fmt.Errorf("generate claim token: %w", err)
	}
	return value, nil
}

func validUUID(value string) bool {
	return uuidtext.Valid(value)
}
