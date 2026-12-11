package repositorytest

// Phase-two slice V13 (plan section 3.15, LL4): an Attempt records the Role
// bound to each of its agent Stages when it starts, so that its Human
// Handoffs are counted by Role without reading the Agent Profiles again.
//
//	type Attempt struct {
//		...
//		// StageRoles binds each agent Stage of the Attempt's Definition
//		// to the Role of its Agent Profile at SourceCommit. A Stage that
//		// runs no Turn has no Role. It never changes.
//		StageRoles map[string]role.ID
//	}

import (
	"errors"
	"maps"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/role"
)

// v13StageRoles is the Stage Roles of a Workflow with a developer and a
// reviewer Stage.
func v13StageRoles() map[string]role.ID {
	return map[string]role.ID{"development": "DEVELOPER", "review": "REVIEWER"}
}

func runStageRoles(t *testing.T, binding Binding) {
	t.Run("SaveStoresTheStageRolesOfAnAttempt", func(t *testing.T) {
		repositories := binding.Open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.Attempts[0].StageRoles = v13StageRoles()
		item = saved(t, repositories, item)
		// A later write of the Attempt keeps its Stage Roles.
		handOff(&item, repository.HandoffNoOutcome)
		saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got.Attempts[0].StageRoles, v13StageRoles()) {
			t.Fatalf("StageRoles = %v, want %v", got.Attempts[0].StageRoles, v13StageRoles())
		}
	})
	t.Run("AnAttemptWithoutStageRolesReadsNone", func(t *testing.T) {
		repositories := binding.Open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Attempts[0].StageRoles != nil {
			t.Fatalf("StageRoles = %v, want none", got.Attempts[0].StageRoles)
		}
	})
	t.Run("StoredStageRolesShareNoMemoryWithCallers", func(t *testing.T) {
		repositories := binding.Open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.Attempts[0].StageRoles = v13StageRoles()
		stored := saved(t, repositories, item)
		item.Attempts[0].StageRoles["development"] = "PLANNER"
		stored.Attempts[0].StageRoles["review"] = "PLANNER"
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got.Attempts[0].StageRoles, v13StageRoles()) {
			t.Fatalf("StageRoles after callers changed their copies = %v, want %v", got.Attempts[0].StageRoles, v13StageRoles())
		}
	})
	for name, change := range map[string]func(roles map[string]role.ID) map[string]role.ID{
		"AChangedStageRole": func(roles map[string]role.ID) map[string]role.ID {
			roles["review"] = "PLANNER"
			return roles
		},
		"AnAddedStageRole": func(roles map[string]role.ID) map[string]role.ID {
			roles["planning"] = "PLANNER"
			return roles
		},
		"RemovedStageRoles": func(map[string]role.ID) map[string]role.ID { return nil },
	} {
		t.Run("SaveRejects"+name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
			item.Attempts[0].StageRoles = v13StageRoles()
			item = saved(t, repositories, item)
			item.Attempts[0].StageRoles = change(v13StageRoles())
			if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid: an Attempt never changes the Roles of its Stages", err)
			}
		})
	}
	for name, roles := range map[string]map[string]role.ID{
		"AStageRoleWithoutAStage": {"": "DEVELOPER"},
		"AStageRoleWithoutARole":  {"development": ""},
	} {
		t.Run("SaveRejects"+name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
			item.Attempts[0].StageRoles = roles
			if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
		})
	}
}
