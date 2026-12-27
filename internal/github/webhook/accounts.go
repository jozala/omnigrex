package webhook

import (
	"cmp"
	"context"
	"encoding/json"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// AccountInbox stores in Inbox only the deliveries of Accounts, because anybody
// can install a public GitHub App. It drops those of another account, which
// GitHub still sees accepted, so that it neither retries nor reports them.
type AccountInbox struct {
	Inbox    DeliveryInbox
	Accounts githubapi.Accounts
}

// InsertWebhookDelivery implements DeliveryInbox. The account is the owner of
// the repository, or of the installation in an event about an installation. The
// rare delivery that names neither, such as a ping, is stored: nothing acts on it.
func (inbox AccountInbox) InsertWebhookDelivery(ctx context.Context, delivery Delivery) (bool, error) {
	if len(inbox.Accounts) == 0 {
		return inbox.Inbox.InsertWebhookDelivery(ctx, delivery)
	}
	type account struct {
		Login string `json:"login"`
	}
	var payload struct {
		Repository struct {
			Owner account `json:"owner"`
		} `json:"repository"`
		Installation struct {
			Account account `json:"account"`
		} `json:"installation"`
		// Account is the renamed one in an installation_target event.
		Account account `json:"account"`
	}
	// The Handler stores a payload that it cannot read, and so does this.
	_ = json.Unmarshal(delivery.Payload, &payload)
	login := cmp.Or(payload.Repository.Owner.Login, payload.Installation.Account.Login, payload.Account.Login)
	if login != "" && !inbox.Accounts.Allow(login) {
		return false, nil
	}
	return inbox.Inbox.InsertWebhookDelivery(ctx, delivery)
}
