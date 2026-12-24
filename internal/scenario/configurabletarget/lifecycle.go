package configurabletarget

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ActionStart starts the Workflow HumanAction.Name on the Work Item (M8 slice
// S6; UI-Q10, Q28; M8 plan section 2.6). HumanActions.Available returns one
// such action per Workflow, whose AvailableAction.Name is the Workflow.
const ActionStart ActionKind = "start"

// startWorkflow starts workflow on the Work Item id as the human action of the
// submission's person, by the rules by which a binding label on the Linked
// Issue starts one: only when the started_by of the Workflow admits a person,
// no Attempt is active, and no Change Proposal of the Work Item was merged. A
// refusal says why and changes nothing.
//
// Until slice S6 implements it, nothing starts, and the result is neither
// accepted nor a refusal with a reason.
func (actions HumanActions) startWorkflow(_ context.Context, _, _ string, _ coordinator.Submission) (coordinator.ActionResult, error) {
	return coordinator.ActionResult{}, nil
}

// noWorkflow stands for "no Workflow" in the Work Items that CreateWorkItem
// stores, for as long as the repositories require a Workflow. No repository of
// a scenario has a Workflow of this name.
const noWorkflow = "none"

// CreateWorkItem stores a Work Item of person's in code, written at at, with its
// title and description, that has no Linked Issue and on which no Workflow was started
// (UI-Q29), and returns its reference, such as W-1. No operation of the core
// creates one for a person yet, so it goes through the repository. Slice S6
// makes it store no Workflow at all, instead of noWorkflow.
func (operations Operations) CreateWorkItem(ctx context.Context, person Person, code repository.CodeRepository, title, description string, at time.Time) (string, error) {
	created, err := operations.adapter.workItems.Create(ctx, repository.WorkItem{
		ID: uuid.NewString(), Workflow: noWorkflow, Repository: code,
		Texts: []repository.TextRevision{{Title: title, Description: description, Author: person.stored(), At: at}},
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("W-%d", created.Number), nil
}
