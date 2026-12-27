package repositorytest

// Phase-two slice F2e (plan sections 3.13 and 3.14, Q21, Q29, decision
// 0055): the coordinator's collaboration persistence is provider-neutral. A
// Work Item's collaboration is bound to a channel that a provider names with
// an opaque, provider-qualified identity, and the provider resolves human
// input on its channel to the Work Item through that identity; GitHub
// specifics, such as repository and Issue identities, stay in the provider.
// Human input is admitted as the neutral collaboration.HumanInput.
//
// Expected API, written before it exists:
//
//	// package repository
//
//	// CollaborationChannel is a provider's identity of the channel a Work
//	// Item's collaboration with its humans is bound to: Provider names the
//	// integration provider, and ID is the provider's own key of the
//	// channel, which the coordinator never interprets.
//	type CollaborationChannel struct {
//		Provider, ID string
//	}
//
//	type Collaboration interface {
//		// Open binds the Work Item's collaboration to channel. Opening it
//		// again for the same channel changes nothing, and for another
//		// channel moves it there (M8 slice S6). A channel already bound to
//		// another Work Item, or a channel without its Provider or ID, is
//		// ErrInvalid, and binds nothing.
//		Open(ctx context.Context, workItem string, channel CollaborationChannel) error
//		// FindCollaborationWorkItem returns the Work Item whose
//		// collaboration is bound to channel, or "" when none is.
//		FindCollaborationWorkItem(ctx context.Context, channel CollaborationChannel) (string, error)
//		// AdmitHumanInput admits one human input and returns its receipt.
//		AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error)
//		...
//	}
//
//	// package collaboration: HumanInput is one human command submitted on a
//	// Work Item through any channel (moved from internal/github/webhook).
//	type HumanInput struct {
//		SourceSequence uint64
//		WorkItemID     string
//		Command        Command
//		Actor          Actor
//		Source         Source
//		At             time.Time
//	}

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// conformanceProvider names the provider of the suite's channels: no real
// integration, so the bindings cannot depend on one.
const conformanceProvider = "conformance"

// channelOf is the channel of the number-th Work Item of the suite.
func channelOf(number int) repository.CollaborationChannel {
	return repository.CollaborationChannel{Provider: conformanceProvider, ID: fmt.Sprintf("projects/7/threads/%d", number)}
}

func runCollaborationChannels(t *testing.T, binding Binding) {
	open := func(t *testing.T, ids ...string) repository.Repositories {
		t.Helper()
		repositories := binding.Open(t)
		for number, id := range ids {
			if _, err := repositories.WorkItems.Create(t.Context(), workItemOf(id, "x", number+1)); err != nil {
				t.Fatalf("Create(%s) error = %v", id, err)
			}
		}
		return repositories
	}
	find := func(t *testing.T, repositories repository.Repositories, channel repository.CollaborationChannel, want string) {
		t.Helper()
		got, err := repositories.Collaboration.FindCollaborationWorkItem(t.Context(), channel)
		if err != nil || got != want {
			t.Errorf("FindCollaborationWorkItem(%+v) = (%q, %v), want (%q, nil)", channel, got, err, want)
		}
	}
	rejected := func(t *testing.T, what string, err error) {
		t.Helper()
		if !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("%s: Open() error = %v, want ErrInvalid", what, err)
		}
	}

	t.Run("AProviderQualifiedChannelResolvesToItsWorkItem", func(t *testing.T) {
		repositories := open(t, "work-item-channel-a")
		channel := channelOf(1)
		find(t, repositories, channel, "")
		if err := repositories.Collaboration.Open(t.Context(), "work-item-channel-a", channel); err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		find(t, repositories, channel, "work-item-channel-a")
		if err := repositories.Collaboration.Open(t.Context(), "work-item-channel-a", channel); err != nil {
			t.Errorf("Open() again for the same channel error = %v, want no change", err)
		}
		find(t, repositories, channel, "work-item-channel-a")
		// The identity is the pair: the same key of another provider, or
		// another key of the same provider, is another channel.
		find(t, repositories, repository.CollaborationChannel{Provider: "other", ID: channel.ID}, "")
		find(t, repositories, channelOf(2), "")
	})

	// A Work Item that ran without a Linked Issue gets one (UI-Q15): its
	// collaboration moves to the Issue's channel with what it holds.
	t.Run("AnotherChannelMovesTheCollaboration", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		c.admit(t, steer("Please make the greeting English."))
		before := c.state(t)
		if err := c.repositories.Collaboration.Open(t.Context(), collaborationWorkItem, channelOf(2)); err != nil {
			t.Fatalf("Open() for another channel error = %v, want it moved", err)
		}
		find(t, c.repositories, channelOf(1), "")
		find(t, c.repositories, channelOf(2), collaborationWorkItem)
		if after := c.state(t); len(after.Inputs) != 1 || !reflect.DeepEqual(after, before) {
			t.Errorf("the moved collaboration = %+v, want what it held: %+v", after, before)
		}
	})

	t.Run("AChannelBelongsToOneWorkItem", func(t *testing.T) {
		repositories := open(t, "work-item-channel-a", "work-item-channel-b")
		if err := repositories.Collaboration.Open(t.Context(), "work-item-channel-a", channelOf(1)); err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		rejected(t, "the channel of another Work Item", repositories.Collaboration.Open(t.Context(), "work-item-channel-b", channelOf(1)))
		find(t, repositories, channelOf(1), "work-item-channel-a")
		other := repository.CollaborationChannel{Provider: "other", ID: channelOf(1).ID}
		if err := repositories.Collaboration.Open(t.Context(), "work-item-channel-b", other); err != nil {
			t.Fatalf("Open() of the same key under another provider error = %v, want it bound", err)
		}
		find(t, repositories, other, "work-item-channel-b")
		find(t, repositories, channelOf(1), "work-item-channel-a")
	})

	t.Run("AChannelWithoutItsProviderOrIDIsRejected", func(t *testing.T) {
		repositories := open(t, "work-item-channel-a")
		for what, channel := range map[string]repository.CollaborationChannel{
			"no provider": {ID: "projects/7/threads/1"},
			"no ID":       {Provider: conformanceProvider},
			"empty":       {},
		} {
			rejected(t, what, repositories.Collaboration.Open(t.Context(), "work-item-channel-a", channel))
		}
		// Nothing was bound, so the Work Item can still open its channel.
		if err := repositories.Collaboration.Open(t.Context(), "work-item-channel-a", channelOf(1)); err != nil {
			t.Fatalf("Open() after rejected channels error = %v", err)
		}
		find(t, repositories, channelOf(1), "work-item-channel-a")
	})
}
