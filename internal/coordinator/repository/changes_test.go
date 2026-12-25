package repository_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// written is a binding whose every write ends with err, and that notes each.
type written struct {
	err   error
	calls int
}

func (binding *written) write() error {
	binding.calls++
	return binding.err
}

type writtenItems struct {
	repository.WorkItems
	*written
}

func (items writtenItems) Create(_ context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	return item, items.write()
}

func (items writtenItems) CreateFrom(_ context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	err := items.write()
	return creation.Item, err == nil, err
}

func (items writtenItems) Save(_ context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	return item, items.write()
}

func (items writtenItems) SaveFenced(_ context.Context, item repository.WorkItem, _ execution.AuthorityFence) (repository.WorkItem, error) {
	return item, items.write()
}

type writtenConversation struct {
	repository.Conversation
	*written
}

func (conversation writtenConversation) Record(_ context.Context, _ string, entry repository.Entry) (repository.Entry, error) {
	return entry, conversation.write()
}

type writtenMirroring struct {
	repository.Mirroring
	*written
}

func (mirroring writtenMirroring) Save(context.Context, repository.MirrorJob, repository.MirrorJob) error {
	return mirroring.write()
}

type writtenModelCalls struct {
	repository.ModelCalls
	*written
}

func (calls writtenModelCalls) Record(context.Context, repository.ModelCall) error {
	return calls.write()
}

type writtenInstalled struct {
	repository.InstalledRepositories
	*written
}

func (installed writtenInstalled) Replace(context.Context, []repository.CodeRepository) ([]string, error) {
	return []string{"changed"}, installed.write()
}

type writtenCollaboration struct {
	repository.Collaboration
	*written
}

func (collaborations writtenCollaboration) Open(context.Context, string, repository.CollaborationChannel) error {
	return collaborations.write()
}

func (collaborations writtenCollaboration) AdmitHumanInput(context.Context, collaboration.HumanInput) (collaboration.Receipt, error) {
	return collaboration.Receipt{}, collaborations.write()
}

func (collaborations writtenCollaboration) ReserveCollaborationReceipt(context.Context, string, string, collaboration.RenderedPublication) (collaboration.RenderedPublication, uint64, error) {
	return collaboration.RenderedPublication{}, 0, collaborations.write()
}

func (collaborations writtenCollaboration) RejectCollaborationReceipt(context.Context, string, string, uint64) error {
	return collaborations.write()
}

func (collaborations writtenCollaboration) Retire(context.Context, string) error {
	return collaborations.write()
}

func (collaborations writtenCollaboration) Prepare(context.Context, string, string, string, ...string) (map[string]json.RawMessage, error) {
	return nil, collaborations.write()
}

func (collaborations writtenCollaboration) Request(context.Context, execution.AuthorityFence, string, string, string, []collaboration.Question, func(collaboration.Round) error) (collaboration.Round, error) {
	return collaboration.Round{}, collaborations.write()
}

func (collaborations writtenCollaboration) ConfirmPublication(context.Context, string, string, collaboration.Source) error {
	return collaborations.write()
}

func (collaborations writtenCollaboration) Resolve(context.Context, execution.AuthorityFence, string, string, string, []collaboration.Resolution) error {
	return collaborations.write()
}

func (collaborations writtenCollaboration) Assess(context.Context, execution.AuthorityFence, string, string, []collaboration.Assessment) error {
	return collaborations.write()
}

func (collaborations writtenCollaboration) ReconcileClarificationNonPublication(context.Context, string, string, string) (bool, error) {
	return true, collaborations.write()
}

// Whatever writes to a Work Item is told, once it was stored, and nothing that was
// refused (decision 0111). A method that a port gets later has to join one of the two
// lists, so nobody forgets that open pages depend on it.
func TestEveryWriteIsAnnounced(t *testing.T) {
	ctx, item := t.Context(), repository.WorkItem{ID: "changed", Number: 7}
	writes := map[string]func(repository.Repositories) error{
		"WorkItems.Create": func(ports repository.Repositories) error { _, err := ports.WorkItems.Create(ctx, item); return err },
		"WorkItems.CreateFrom": func(ports repository.Repositories) error {
			_, _, err := ports.WorkItems.CreateFrom(ctx, repository.Creation{Item: item, Source: "source"})
			return err
		},
		"WorkItems.Save": func(ports repository.Repositories) error { _, err := ports.WorkItems.Save(ctx, item); return err },
		"WorkItems.SaveFenced": func(ports repository.Repositories) error {
			_, err := ports.WorkItems.SaveFenced(ctx, item, nil)
			return err
		},
		"Conversation.Record": func(ports repository.Repositories) error {
			_, err := ports.Conversation.Record(ctx, item.ID, repository.Entry{})
			return err
		},
		"Mirroring.Save": func(ports repository.Repositories) error {
			return ports.Mirroring.Save(ctx, repository.MirrorJob{WorkItem: item.ID}, repository.MirrorJob{WorkItem: item.ID})
		},
		"ModelCalls.Record": func(ports repository.Repositories) error {
			return ports.ModelCalls.Record(ctx, repository.ModelCall{WorkItem: item.ID})
		},
		"Installed.Replace": func(ports repository.Repositories) error {
			_, err := ports.Installed.Replace(ctx, nil)
			return err
		},
		"Collaboration.Open": func(ports repository.Repositories) error {
			return ports.Collaboration.Open(ctx, item.ID, repository.CollaborationChannel{})
		},
		"Collaboration.AdmitHumanInput": func(ports repository.Repositories) error {
			_, err := ports.Collaboration.AdmitHumanInput(ctx, collaboration.HumanInput{WorkItemID: item.ID})
			return err
		},
		"Collaboration.ReserveCollaborationReceipt": func(ports repository.Repositories) error {
			_, _, err := ports.Collaboration.ReserveCollaborationReceipt(ctx, item.ID, "", collaboration.RenderedPublication{})
			return err
		},
		"Collaboration.RejectCollaborationReceipt": func(ports repository.Repositories) error {
			return ports.Collaboration.RejectCollaborationReceipt(ctx, item.ID, "", 1)
		},
		"Collaboration.Retire": func(ports repository.Repositories) error { return ports.Collaboration.Retire(ctx, item.ID) },
		"Collaboration.Prepare": func(ports repository.Repositories) error {
			_, err := ports.Collaboration.Prepare(ctx, item.ID, "", "")
			return err
		},
		"Collaboration.Request": func(ports repository.Repositories) error {
			_, err := ports.Collaboration.Request(ctx, nil, item.ID, "", "", nil, nil)
			return err
		},
		"Collaboration.ConfirmPublication": func(ports repository.Repositories) error {
			return ports.Collaboration.ConfirmPublication(ctx, item.ID, "", collaboration.Source{})
		},
		"Collaboration.Resolve": func(ports repository.Repositories) error {
			return ports.Collaboration.Resolve(ctx, nil, item.ID, "", "", nil)
		},
		"Collaboration.Assess": func(ports repository.Repositories) error {
			return ports.Collaboration.Assess(ctx, nil, item.ID, "", nil)
		},
		"Collaboration.ReconcileClarificationNonPublication": func(ports repository.Repositories) error {
			_, err := ports.Collaboration.ReconcileClarificationNonPublication(ctx, item.ID, "", "")
			return err
		},
	}
	// silent change nothing that a person sees of a Work Item. Mirroring.Retire runs
	// again and again while GitHub collaboration is off, when a page shows nothing of the
	// lanes that it ends.
	silent := []string{
		"WorkItems.Get", "WorkItems.Linked", "WorkItems.Numbered", "WorkItems.WithChangeProposal", "WorkItems.List", "WorkItems.Needs", "WorkItems.DueEffects", "WorkItems.Answered",
		"Conversation.List", "Conversation.WithComment", "Conversation.ShowTexts",
		"Mirroring.Due", "Mirroring.Lanes", "Mirroring.Retire", "ModelCalls.Sum",
		"Collaboration.FindCollaborationWorkItem", "Collaboration.Get", "Collaboration.Record", "Collaboration.GetClarificationRound", "Collaboration.GetRequestRejection",
		"Collaboration.GetResolutionRejection", "Collaboration.HasHumanInputAssessmentEffect",
		"StartedWorkItems.Get", "StartedWorkItems.List", "StartedWorkItems.Source",
		"Snapshots.Put", "Snapshots.Get", "Users.See", "Installed.List",
	}
	var methods []string
	for port := range reflect.TypeFor[repository.Repositories]().Fields() {
		if port.Type.Kind() == reflect.Interface {
			for method := range port.Type.Methods() {
				methods = append(methods, port.Name+"."+method.Name)
			}
		}
	}
	slices.Sort(methods)
	if known := slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(writes)), silent...))); !slices.Equal(methods, known) {
		t.Errorf("the ports have the methods\n%q\nbut this test knows\n%q\nAnnounce a write to a Work Item (Announcing), and add it here", methods, known)
	}

	for name, write := range writes {
		for _, test := range []struct {
			err  error
			told bool
		}{
			{nil, true},
			{fmt.Errorf("commit: %w", repository.ErrOutcomeUnknown), true},
			{fmt.Errorf("save: %w", repository.ErrStale), false},
			{fmt.Errorf("save: %w", execution.ErrAuthorityLost), false},
		} {
			binding, changes := &written{err: test.err}, &repository.Changes{}
			ports := repository.Announcing(repository.Repositories{
				WorkItems: writtenItems{written: binding}, Conversation: writtenConversation{written: binding},
				Mirroring: writtenMirroring{written: binding}, ModelCalls: writtenModelCalls{written: binding}, Installed: writtenInstalled{written: binding}, Collaboration: writtenCollaboration{written: binding},
			}, changes)
			var told []string
			changes.Listen(func(workItem string, saved *repository.WorkItem) {
				if binding.calls != 1 {
					t.Errorf("%s is told before it was stored", name)
				}
				if saved != nil && (saved.ID != workItem || test.err != nil) {
					t.Errorf("%s with %v tells of %s the Work Item %s", name, test.err, workItem, saved.ID)
				}
				told = append(told, workItem)
			})
			if err := write(ports); !errors.Is(err, test.err) || binding.calls != 1 {
				t.Errorf("%s = %v after %d writes, want %v after one", name, err, binding.calls, test.err)
			}
			var want []string
			if test.told {
				want = []string{item.ID}
				if name == "WorkItems.CreateFrom" {
					want = append(want, "source")
				}
			}
			if !slices.Equal(told, want) {
				t.Errorf("%s with %v tells of %q, want %q", name, test.err, told, want)
			}
		}
	}
}
