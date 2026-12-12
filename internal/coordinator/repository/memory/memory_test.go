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

// The memory binding validates the fence under its own lock, the same lock
// as the write, so the suite controls its fences.
func TestMemoryRepositoriesConform(t *testing.T) {
	binding := repositorytest.Binding{
		Open:      func(*testing.T) repository.Repositories { return memory.New() },
		Execution: repositorytest.ControlledExecution,
		Turns:     repositorytest.ControlledTurns,
	}
	repositorytest.Run(t, binding)
	t.Run("ProjectionAndGrants", func(t *testing.T) { repositorytest.RunProjectionAndGrants(t, binding) })
	t.Run("ChecksEvaluation", func(t *testing.T) { repositorytest.RunChecksEvaluation(t, binding) })
}
