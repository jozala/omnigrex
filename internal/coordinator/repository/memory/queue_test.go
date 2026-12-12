package memory_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// TestMemoryRepositoriesStoreTheActivationQueue runs the activation queue
// checks (V5) on the memory binding.
func TestMemoryRepositoriesStoreTheActivationQueue(t *testing.T) {
	repositorytest.RunActivationQueue(t, func(*testing.T) repository.Repositories { return memory.New() })
}
