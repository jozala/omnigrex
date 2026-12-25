package coordinator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// overtaken runs meanwhile once, before the next comment or human input is stored.
// The stores below keep a time in microseconds, as PostgreSQL does.
type overtaken struct{ meanwhile func() }

func (overtaken *overtaken) run() {
	if meanwhile := overtaken.meanwhile; meanwhile != nil {
		overtaken.meanwhile = nil
		meanwhile()
	}
}

type overtakenComments struct {
	repository.Conversation
	*overtaken
}

func (comments overtakenComments) Record(ctx context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	comments.run()
	entry.At = entry.At.Truncate(time.Microsecond)
	return comments.Conversation.Record(ctx, workItem, entry)
}

type overtakenInputs struct {
	repository.Collaboration
	*overtaken
}

func (inputs overtakenInputs) AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error) {
	inputs.run()
	input.At = input.At.Truncate(time.Microsecond)
	return inputs.Collaboration.AdmitHumanInput(ctx, input)
}

// channelProvider is a provider that names a channel for each Work Item.
type channelProvider struct{ integration.Provider }

func (channelProvider) CollaborationChannel(_ context.Context, workItem integration.WorkItemReference) (repository.CollaborationChannel, error) {
	return repository.CollaborationChannel{Provider: "fake", ID: workItem.ID}, nil
}

// A comment and a human input tell whose submission took the key, so that nobody
// takes a text that was not stored for one that was: a later submission, and one that
// another submission with the same key overtook before it was stored.
func TestATextTellsWhoseSubmissionTookItsKey(t *testing.T) {
	// The namesake of Ann is somebody else.
	namesake := ann
	namesake.ExternalID = "ann.other"
	for name, submit := range map[string]func(run *mirroringRun, submission Submission) (ActionResult, error){
		"a comment": func(run *mirroringRun, submission Submission) (ActionResult, error) {
			return run.Comment(t.Context(), run.reference.ID, submission)
		},
		"a steering": func(run *mirroringRun, submission Submission) (ActionResult, error) {
			return run.GiveInput(t.Context(), run.reference.ID, ActionSteer, "", submission)
		},
	} {
		for _, test := range []struct {
			by   repository.Person
			want Repeated
			// after is the time between two submissions. The time does not tell two
			// people apart, whose submissions can come at once.
			after time.Duration
		}{{ann, RepeatedByYou, time.Microsecond}, {namesake, RepeatedBySomebodyElse, time.Microsecond}, {namesake, RepeatedBySomebodyElse, 0}} {
			run := mirroringOf(t, true)
			run.now = run.now.Add(789 * time.Nanosecond)
			snapshot, err := parsed(t, "x", `version: 1
stages:
  build:
    profile: developer
    instructions: Build it.
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      built:
        kind: done
      asked:
        kind: needs_human_input
`).Snapshot(strings.Repeat("c", 40))
			run.must(err)
			run.must(run.config.Repositories.Snapshots.Put(t.Context(), repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}))
			run.alter(func(item *repository.WorkItem) {
				started := activeItem(item.ID, "x", "build")
				item.Attempts, item.Participants = started.Attempts, started.Participants
				item.Attempts[0].Definition = snapshot.Hash
			})
			run.config.Provider = channelProvider{run.provider}
			overtaken := &overtaken{}
			run.config.Repositories.Conversation = overtakenComments{run.config.Repositories.Conversation, overtaken}
			run.config.Repositories.Collaboration = overtakenInputs{run.config.Repositories.Collaboration, overtaken}
			give := func(by repository.Person, key, text string) ActionResult {
				t.Helper()
				run.now = run.now.Add(test.after)
				result, err := submit(run, Submission{By: by, Key: key, Text: text})
				run.must(err)
				return result
			}
			first, repeated := ActionResult{Accepted: true, By: ann}, ActionResult{Accepted: true, By: ann, Repeated: test.want}

			if stored, later := give(ann, "key-1", "Hello."), give(test.by, "key-1", "Hello there."); stored != first || later != repeated {
				t.Errorf("%s = %+v, and a later one by %s with its key = %+v, want %+v and %+v", name, stored, test.by.ExternalID, later, first, repeated)
			}
			var stored ActionResult
			overtaken.meanwhile = func() { stored = give(ann, "key-2", "Hello.") }
			if late := give(test.by, "key-2", "Hello there."); stored != first || late != repeated {
				t.Errorf("%s = %+v, and one by %s with its key that it overtook = %+v, want %+v and %+v", name, stored, test.by.ExternalID, late, first, repeated)
			}
		}
	}
}
