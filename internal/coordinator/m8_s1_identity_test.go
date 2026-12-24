package coordinator_test

// M8 slice S1, review round 1: what a Work Item's identity of its own must
// keep true, and what no acceptance scenario shows.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// lostAcceptances is a platform that accepts every request, records each
// submission, and loses its first acceptance, as a stop between the
// submission and the record of its effect does.
type lostAcceptances struct {
	turnexecution.TurnRequests
	submissions []turnexecution.TurnRequest
}

func (turns *lostAcceptances) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	turns.submissions = append(turns.submissions, request)
	acceptance, err := turns.TurnRequests.Submit(ctx, request)
	if err == nil && len(turns.submissions) == 1 {
		return turnexecution.TurnAcceptance{}, errors.New("the acceptance was lost")
	}
	return acceptance, err
}

// renamedRepository is GitHub after acme/widgets was renamed to acme/gadgets:
// it serves the repository under both names, and answers a request under the
// new one with it. asked records what it was asked for.
type renamedRepository struct{ asked []string }

func (renamed *renamedRepository) Do(request *http.Request) (*http.Response, error) {
	renamed.asked = append(renamed.asked, request.Method+" "+request.URL.Path)
	if !strings.HasPrefix(request.URL.Path, "/repos/acme/gadgets") {
		return http.DefaultClient.Do(request)
	}
	request = request.Clone(request.Context())
	request.URL.Path, request.URL.RawPath = strings.Replace(request.URL.Path, "acme/gadgets", "acme/widgets", 1), ""
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		return nil, err
	}
	body = bytes.ReplaceAll(body, []byte("acme/widgets"), []byte("acme/gadgets"))
	response.Body, response.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return response, nil
}

// A repository renamed between an accepted submission and its retry leaves
// the request the same, although another binding stored the new name since:
// the platform refuses a retry whose intent changed, which would hand the
// Attempt off. The Turn launches in the repository under its current name.
func TestARetriedSubmissionIsTheSameRequestAfterARepositoryRename(t *testing.T) {
	h := newHarness(t)
	renamed := &renamedRepository{}
	client, err := githubapi.NewAPIClient(renamed, h.github.URL())
	if err != nil {
		t.Fatal(err)
	}
	h.permissions.APIClient = client
	credential := h.config.Provider.Credential
	h.config.Provider.Credential = func(ctx context.Context, owner, repository string, id int64) (string, error) {
		renamed.asked = append(renamed.asked, "credential "+owner+"/"+repository)
		return credential(ctx, owner, repository, id)
	}
	turns := &lostAcceptances{TurnRequests: h.turns}
	now := time.Now()
	h.config.Core.Turns = turns
	h.config.Core.Now = func() time.Time { return now }
	if err := h.recompose(h.config); err != nil {
		t.Fatal(err)
	}
	bind := func(repositoryName string) {
		t.Helper()
		delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:x")
		event := h.normalized(delivery)
		event.Repository.Name = repositoryName
		if err := h.complete(h.claim(delivery), event, 1); err != nil {
			t.Fatalf("Complete() error = %v", err)
		}
	}
	bind("widgets")
	first := turns.submissions[0]
	bind("gadgets")
	now = now.Add(time.Hour)
	for range 10 {
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}

	retried := slices.DeleteFunc(slices.Clone(turns.submissions), func(request turnexecution.TurnRequest) bool { return request.ID != first.ID })
	if len(retried) != 2 {
		t.Fatalf("submissions of %s = %d, want the lost one and its retry", first.ID, len(retried))
	}
	if string(retried[1].Intent) != string(first.Intent) {
		t.Errorf("retried intent = %s\nwant the accepted %s", retried[1].Intent, first.Intent)
	}

	renamed.asked = nil
	hooks, err := h.launch(h.claimed(first))
	if err != nil {
		t.Fatalf("launch after the rename: %v", err)
	}
	if _, err := hooks.RepositoryCredential(context.Background()); err != nil {
		t.Fatalf("RepositoryCredential() after the rename: %v", err)
	}
	if len(renamed.asked) == 0 {
		t.Fatal("the launch asked GitHub for nothing")
	}
	for _, request := range renamed.asked {
		if strings.Contains(request, "acme/widgets") {
			t.Errorf("the launch asked for %q, want the repository's current name acme/gadgets", request)
		}
	}
}

// An occurrence names a Work Item only in the Work Item's own repository
// (UI-Q3): a binding of an Issue that a Work Item of another repository is
// linked to rebinds, creates, consumes, and reports nothing.
func TestABindingOfAnIssueOfAnotherRepositoryActsOnNothing(t *testing.T) {
	h := newHarness(t)
	issue := h.openIssue()
	request := h.bind(issue)
	turn, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	items := h.config.Core.Repositories.WorkItems
	before, err := items.Get(context.Background(), turn.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.github.RemoveLabel(h.maintainer, issue, "omnigrex:workflow:x"); err != nil {
		t.Fatal(err)
	}
	for _, workflow := range []string{"x", "y"} {
		delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:"+workflow)
		mutations := len(h.omnigrexMutations())
		event := h.normalized(delivery)
		event.Repository.ID++
		if err := h.complete(h.claim(delivery), event, 1); err != nil {
			t.Fatalf("Complete() of the binding to %s error = %v", workflow, err)
		}
		if got := h.omnigrexMutations()[mutations:]; len(got) != 0 {
			t.Errorf("the binding to %s caused %+v, want nothing", workflow, got)
		}
	}
	after, err := items.Get(context.Background(), turn.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != before.Revision || after.Repository != before.Repository {
		t.Errorf("Work Item = revision %d in %+v, want it unchanged at revision %d in %+v", after.Revision, after.Repository, before.Revision, before.Repository)
	}
	if id, err := items.Numbered(context.Background(), before.Number+1); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("Numbered(%d) = (%s, %v), want no second Work Item", before.Number+1, id, err)
	}
	if submitted := h.turns.submitted(); len(submitted) != 1 {
		t.Errorf("submitted Turn requests = %d, want only the first binding's", len(submitted))
	}
}

// startsOnItsChangeProposal comments on the Change Proposal when the Work Item
// starts, which has none then.
var startsOnItsChangeProposal = strings.Replace(walkingSkeleton, "    outcomes:\n", `    on_start:
      - github_comment: Work started.
        on: change_proposal
    outcomes:
`, 1)

// A Work Item has no branch before it has its number, so its creation looks
// for no Change Proposal of one, and skips the action on it.
func TestAnUnnumberedWorkItemLooksForNoBranch(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(startsOnItsChangeProposal)
	var heads []string
	counted := h.counting()
	counted.observe = func(request *http.Request) {
		if query, err := url.ParseQuery(request.URL.RawQuery); err == nil && query.Get("head") != "" {
			heads = append(heads, query.Get("head"))
		}
	}
	h.bind(h.openIssue())
	if len(heads) == 0 {
		t.Fatal("no read of the Work Item's branch, want its Turn's")
	}
	for _, head := range heads {
		if head != "acme:omnigrex/w-1" {
			t.Errorf("read the Pull Requests of %q, want only those of acme:omnigrex/w-1", head)
		}
	}
}

// A push concerns the Work Item whose branch it updated, only in that Work
// Item's repository and by the branch's exact name: one to omnigrex/w-1 of
// another repository, or to omnigrex/w-01, reaches nothing and costs no
// GitHub request.
func TestAPushConcernsOnlyTheWorkItemOfItsOwnBranch(t *testing.T) {
	for name, tc := range map[string]struct {
		branch     string
		elsewhere  bool
		concerning bool
	}{
		"the Work Item's branch":                   {branch: "omnigrex/w-1", concerning: true},
		"its name in another repository":           {branch: "omnigrex/w-1", elsewhere: true},
		"its number written with a leading zero":   {branch: "omnigrex/w-01"},
		"the branch of no Work Item":               {branch: "omnigrex/w-2"},
		"the former name of an Issue's own branch": {branch: "omnigrex/issue-1"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.commitWorkflow(baseReadsPush)
			h.bind(h.openIssue())
			counted := h.counting()
			if _, err := h.github.PushBranch(h.maintainer, tc.branch, map[string]string{"greeting.txt": "Hello!\n"}); err != nil {
				t.Fatal(err)
			}
			delivery := h.lastDelivery("push", "")
			event := h.normalized(delivery)
			if tc.elsewhere {
				event.Repository.ID++
			}
			counted.reset()
			if err := h.complete(h.claim(delivery), event, 1); err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			if requests := counted.all(); (len(requests) != 0) != tc.concerning {
				t.Errorf("GitHub requests of the push = %q, want some: %t", requests, tc.concerning)
			}
		})
	}
}

// overtakenCreations is a store of Work Items in which overtake happens just
// before the first creation, after its binding found no Work Item.
type overtakenCreations struct {
	repository.WorkItems
	overtake func()
	refused  []error
}

func (items *overtakenCreations) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if overtake := items.overtake; overtake != nil {
		items.overtake = nil
		overtake()
	}
	created, err := items.WorkItems.Create(ctx, item)
	if err != nil {
		items.refused = append(items.refused, err)
	}
	return created, err
}

// A binding that read no Work Item of its Issue, which another writer then
// gave one, applies to that one (UI-Q27): the Issue has one Work Item, whose
// Developer Turn is submitted once.
func TestAnOvertakenBindingAppliesToTheWinningWorkItem(t *testing.T) {
	h := newHarness(t)
	number := h.openIssue()
	winner := h.labelAsUser(h.maintainer, number, "omnigrex:workflow:x")
	loser := h.labelAsUser(h.maintainer, number, "omnigrex:workflow:x")
	event := h.normalized(loser)
	items := &overtakenCreations{WorkItems: h.config.Core.Repositories.WorkItems}
	var won string
	items.overtake = func() {
		if err := h.complete(h.claim(winner), h.normalized(winner), 1); err != nil {
			t.Fatalf("Complete() of the winning binding error = %v", err)
		}
		won = h.linkedWorkItem(number)
	}
	h.config.Core.Repositories.WorkItems = items
	if err := h.recompose(h.config); err != nil {
		t.Fatal(err)
	}

	if err := h.complete(h.claim(loser), event, 1); err != nil {
		t.Fatalf("Complete() of the overtaken binding error = %v", err)
	}

	if len(items.refused) != 1 || !errors.Is(items.refused[0], repository.ErrExists) {
		t.Fatalf("refused creations = %v, want one with %v", items.refused, repository.ErrExists)
	}
	if got := h.linkedWorkItem(number); got != won {
		t.Errorf("Work Item of the Issue = %s, want the winner's %s", got, won)
	}
	item, err := items.Get(t.Context(), won)
	if err != nil {
		t.Fatal(err)
	}
	if item.Number != 1 || len(item.Attempts) != 1 {
		t.Errorf("Work Item = number %d with %d Attempts, want number 1 with one", item.Number, len(item.Attempts))
	}
	if id, err := items.Numbered(t.Context(), 2); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("Numbered(2) = (%s, %v), want no second Work Item", id, err)
	}
	if submitted := h.turns.submitted(); len(submitted) != 1 {
		t.Errorf("submitted Turn requests = %d, want one", len(submitted))
	}
}

// refusingTurns is a platform that refuses another request under an accepted
// identity, as the real one does.
type refusingTurns struct{ turnexecution.TurnRequests }

func (turns refusingTurns) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	for _, accepted := range turns.TurnRequests.(*fakeTurns).submitted() {
		if accepted.ID == request.ID && string(accepted.Intent) != string(request.Intent) {
			return turnexecution.TurnAcceptance{}, turnexecution.ErrTurnRequestConflict
		}
	}
	return turns.TurnRequests.Submit(ctx, request)
}

// A Work Item that gets its Linked Issue between an accepted submission, whose
// response was lost, and its retry keeps the accepted Turn: the retry does not
// hand the Attempt off as another request under the same identity.
func TestARetriedSubmissionIsTheSameRequestAfterAnIssueWasLinked(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	h.config.Core.Turns = &lostAcceptances{TurnRequests: refusingTurns{h.turns}}
	h.config.Core.Now = func() time.Time { return now }
	if err := h.recompose(h.config); err != nil {
		t.Fatal(err)
	}
	items, person := h.config.Core.Repositories.WorkItems, repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann Nowak", ExternalID: "ann"}
	stored, err := items.Create(t.Context(), repository.WorkItem{
		ID: "b0a7f8f2-3a87-4c13-8b1b-1d4b1f0d5c11", Repository: repository.CodeRepository{ID: 9123, Owner: owner, Name: name},
		Texts: []repository.TextRevision{{Title: "Add a greeting", Author: person, At: now}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if started, err := h.coordinator.StartWorkflow(t.Context(), stored.ID, "x", coordinator.Submission{By: person, Key: "start"}); err != nil || !started.Accepted {
		t.Fatalf("StartWorkflow() = %+v, %v", started, err)
	}
	if linked, err := h.coordinator.LinkIssue(t.Context(), stored.ID, int64(h.openIssue()), coordinator.Submission{By: person, Key: "link"}); err != nil || !linked.Accepted {
		t.Fatalf("LinkIssue() = %+v, %v", linked, err)
	}
	now = now.Add(time.Hour)
	for processed := true; processed; {
		if processed, err = h.coordinator.ProcessEffects(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	item, err := items.Get(t.Context(), stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	attempt := item.Attempts[0]
	if item.Issue.ID == 0 || attempt.State != repository.AttemptActive || len(h.turns.submitted()) != 1 {
		t.Errorf("the Issue is %+v, the Attempt %s with the Handoff %+v, and %d Turns were accepted, want a Linked Issue and one Turn of an ACTIVE Attempt",
			item.Issue, attempt.State, attempt.Handoff, len(h.turns.submitted()))
	}
	if index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool { return effect.State != repository.EffectDone }); index >= 0 {
		t.Errorf("effect %+v, want every one done", item.Effects[index])
	}
}

// The collaboration on GitHub is turned off or on between an accepted submission,
// whose response was lost, and its retry: the retry is the same request too,
// although the Work Item has its Linked Issue in only one of the two.
func TestARetriedSubmissionIsTheSameRequestAfterTheCollaborationWasSwitched(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("turned off first: %t", off), func(t *testing.T) {
			h := newHarness(t)
			now := time.Now()
			h.config.Core.Turns = &lostAcceptances{TurnRequests: refusingTurns{h.turns}}
			h.config.Core.Now = func() time.Time { return now }
			items, person := h.config.Core.Repositories.WorkItems, repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann Nowak", ExternalID: "ann"}
			stored, err := items.Create(t.Context(), repository.WorkItem{
				ID: "b0a7f8f2-3a87-4c13-8b1b-1d4b1f0d5c11", Repository: repository.CodeRepository{ID: 9123, Owner: owner, Name: name},
				Issue: repository.LinkedIssue{ID: 501, Number: int64(h.openIssue())}, Texts: []repository.TextRevision{{Title: "Add a greeting", Author: person, At: now}},
			})
			if err != nil {
				t.Fatal(err)
			}
			switched := func(off bool) {
				t.Helper()
				h.config.Core.CollaborationOff = off
				if err := h.recompose(h.config); err != nil {
					t.Fatal(err)
				}
			}
			switched(off)
			if started, err := h.coordinator.StartWorkflow(t.Context(), stored.ID, "x", coordinator.Submission{By: person, Key: "start"}); err != nil || !started.Accepted {
				t.Fatalf("StartWorkflow() = %+v, %v", started, err)
			}
			switched(!off)
			now = now.Add(time.Hour)
			for processed := true; processed; {
				if processed, err = h.coordinator.ProcessEffects(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			item, err := items.Get(t.Context(), stored.ID)
			if err != nil {
				t.Fatal(err)
			}
			submitted := h.turns.submitted()
			if attempt := item.Attempts[0]; attempt.State != repository.AttemptActive || len(submitted) != 1 {
				t.Fatalf("the Attempt is %s with the Handoff %+v, and %d Turns were accepted, want one Turn of an ACTIVE Attempt", attempt.State, attempt.Handoff, len(submitted))
			}
			turn, err := coordinator.DecodeTurn(submitted[0].Intent)
			if err != nil {
				t.Fatal(err)
			}
			if (turn.Issue.ID == 0) != off {
				t.Errorf("the Turn has the Issue %+v, want one only when it was requested with the collaboration on", turn.Issue)
			}
			if index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool {
				return effect.Kind == "submit_turn" && effect.State != repository.EffectDone
			}); index >= 0 {
				t.Errorf("effect %+v, want it done", item.Effects[index])
			}
		})
	}
}

// A binding that started an Attempt is applied again after a failure that
// followed the start, while the Issue was closed meanwhile: it did what it asked
// for, so it is not refused.
func TestABindingThatStartedAnAttemptIsNotRefusedWhenAppliedAgain(t *testing.T) {
	h := newHarness(t)
	issue := h.openIssue()
	apply := func(delivery fakegithub.Delivery) {
		t.Helper()
		if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
			t.Fatal(err)
		}
	}
	setState := func(change func(fakegithub.User, int) error, action string) {
		t.Helper()
		if err := change(h.maintainer, issue); err != nil {
			t.Fatal(err)
		}
		apply(h.lastDelivery("issues", action))
	}
	apply(h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x"))
	setState(h.github.CloseIssue, "closed")
	setState(h.github.ReopenIssue, "reopened")
	items := h.config.Core.Repositories.WorkItems
	item, err := items.Get(t.Context(), h.linkedWorkItem(issue))
	if err != nil {
		t.Fatal(err)
	}
	// The closing stopped the Turn of the first Attempt, which has finished.
	item.Attempts[0].Activations[0].Stopping = false
	if _, err := items.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	if err := h.github.RemoveLabel(h.maintainer, issue, "omnigrex:workflow:x"); err != nil {
		t.Fatal(err)
	}
	restart := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	apply(restart)
	setState(h.github.CloseIssue, "closed")
	if item, err = items.Get(t.Context(), item.ID); err != nil {
		t.Fatal(err)
	}
	if len(item.Attempts) != 2 {
		t.Fatalf("Attempts = %+v, want the second one, which the label started", item.Attempts)
	}

	before := h.developerComments(issue)
	apply(restart)
	if after := h.developerComments(issue); len(after) != len(before) {
		t.Errorf("Omnigrex answered the binding applied again with %q, want nothing", after[len(before):])
	}
}
