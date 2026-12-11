package memory_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// TestMemoryRepositoriesStoreTheEvidenceState runs the provider evidence
// state checks against the in-memory repositories.
func TestMemoryRepositoriesStoreTheEvidenceState(t *testing.T) {
	repositorytest.RunEvidenceState(t, func(*testing.T) repository.Repositories { return memory.New() })
}
