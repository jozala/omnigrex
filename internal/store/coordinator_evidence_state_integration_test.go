//go:build integration

package store_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// TestPostgresCoordinatorRepositoriesStoreTheEvidenceState runs the provider
// evidence state checks on PostgreSQL, each test on its own clean database.
func TestPostgresCoordinatorRepositoriesStoreTheEvidenceState(t *testing.T) {
	repositorytest.RunEvidenceState(t, func(t *testing.T) repository.Repositories {
		database, _ := openCleanStore(t, conformanceRoute)
		return database.CoordinatorRepositories()
	})
}
