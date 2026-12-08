package memory_test

// The memory repositories of the configurable coordinator pass the
// repository conformance suite (phase-two plan section 8, Q23); the
// PostgreSQL repositories of V1's PostgreSQL part run the same suite.
//
// Assumed API of package internal/coordinator/repository/memory:
//
//	// New returns empty in-memory repositories sharing one store.
//	func New() repository.Repositories

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

func TestMemoryRepositoriesConform(t *testing.T) {
	repositorytest.Run(t, func(*testing.T) repository.Repositories { return memory.New() })
}
