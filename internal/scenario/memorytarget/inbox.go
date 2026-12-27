package memorytarget

import (
	"context"
	"fmt"
	"slices"
	"sync"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// inbox is the in-memory durable inbox behind the real webhook Handler. It
// deduplicates deliveries by delivery ID and keeps new ones in arrival
// order until the target hands them to the coordinator. It records its
// decision on every delivery as a receipt.
type inbox struct {
	mutex    sync.Mutex
	seen     map[string]bool
	pending  []webhook.Delivery
	receipts []scenario.Receipt
}

func (inbox *inbox) InsertWebhookDelivery(_ context.Context, delivery webhook.Delivery) (bool, error) {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	if inbox.seen[delivery.DeliveryID] {
		inbox.receipts = append(inbox.receipts, scenario.Receipt{DeliveryID: delivery.DeliveryID})
		return false, nil
	}
	inbox.seen[delivery.DeliveryID] = true
	inbox.receipts = append(inbox.receipts, scenario.Receipt{DeliveryID: delivery.DeliveryID, Accepted: true})
	inbox.pending = append(inbox.pending, delivery)
	return true, nil
}

func (inbox *inbox) decisions() []scenario.Receipt {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	return slices.Clone(inbox.receipts)
}

func (inbox *inbox) next() (webhook.Delivery, bool) {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	if len(inbox.pending) == 0 {
		return webhook.Delivery{}, false
	}
	delivery := inbox.pending[0]
	inbox.pending = inbox.pending[1:]
	return delivery, true
}

// appCredentials mints installation tokens of the scenario Apps from the
// fake GitHub. It grants DeveloperApp credentials to the Developer
// repository authority and ReviewerApp credentials to the Reviewer one.
type appCredentials struct {
	github *fakegithub.Server
	client *githubapi.APIClient
}

func (apps appCredentials) token(ctx context.Context, slug string, repositoryID int64) (string, error) {
	var repositoryIDs []int64
	if repositoryID != 0 {
		repositoryIDs = []int64{repositoryID}
	}
	app, found := apps.github.App(slug)
	if !found {
		return "", fmt.Errorf("memorytarget: unknown App %q", slug)
	}
	minted, err := apps.client.CreateInstallationToken(ctx, apps.github.AppJWT(slug), app.InstallationID, repositoryIDs...)
	if err != nil {
		return "", err
	}
	return minted.Token, nil
}

func (apps appCredentials) installed(ctx context.Context) (githubapi.InstalledRepositories, error) {
	return apps.client.InstalledRepositories(ctx, apps.github.AppJWT(scenario.DeveloperApp), nil)
}

func (apps appCredentials) DeveloperCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return apps.repositoryToken(ctx, repository, scenario.DeveloperApp)
}

func (apps appCredentials) ReviewerCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return apps.repositoryToken(ctx, repository, scenario.ReviewerApp)
}

func (appCredentials) ReviewerLogin(context.Context) (string, error) {
	return scenario.ReviewerApp + "[bot]", nil
}

// repositoryToken mints a token only for a repository of the fake GitHub.
func (apps appCredentials) repositoryToken(ctx context.Context, repository mcpgithub.RepositoryScope, slug string) (string, error) {
	if !apps.github.HasRepository(repository.Owner, repository.Name) {
		return "", fmt.Errorf("memorytarget: no installation on repository %s/%s", repository.Owner, repository.Name)
	}
	return apps.token(ctx, slug, repository.ID)
}
