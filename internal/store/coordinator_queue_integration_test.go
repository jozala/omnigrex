//go:build integration

package store_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// TestPostgresCoordinatorRepositoriesStoreTheActivationQueue runs the
// activation queue checks (V5) on PostgreSQL, each test on its own clean
// database.
func TestPostgresCoordinatorRepositoriesStoreTheActivationQueue(t *testing.T) {
	t.Parallel()
	repositorytest.RunActivationQueue(t, func(t *testing.T) repository.Repositories {
		database, _ := openCleanStore(t, conformanceRoute)
		return database.CoordinatorRepositories()
	})
}
