package coordinator_test

// Phase-two V2 review fix round 1, test T-C5 (plan section 3.8, Q14),
// written before the fix: a claimed effect is held by a lease, so that a
// concurrent drain never runs it at the same time. A try that outlives its
// lease would overlap the next claim of the same effect, so every try runs
// under a context whose deadline ends before its claim does: the try is
// abandoned before another drain may take the effect over. The test checks
// that deadline on the GitHub call of an effect's try, the first from the
// binding's drain and the retry from the effect worker, against the claim
// the Work Item records for that try. The coordinator's clock is the
// test's, so the claim's remaining lease is measured on it and the
// deadline's on the wall clock.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// createdWorkItems records the IDs of the Work Items it creates.
type createdWorkItems struct {
	repository.WorkItems

	mutex sync.Mutex
	ids   []string
}

func (items *createdWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	created, err := items.WorkItems.Create(ctx, item)
	if err == nil {
		items.mutex.Lock()
		items.ids = append(items.ids, created.ID)
		items.mutex.Unlock()
	}
	return created, err
}

func (items *createdWorkItems) only() string {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	if len(items.ids) != 1 {
		return ""
	}
	return items.ids[0]
}

// tryDeadline is what one label addition of an effect's try observed: its
// context's deadline, the time left until it, and the time left of the
// claim that the Work Item records for the try.
type tryDeadline struct {
	deadline  bool
	remaining time.Duration
	lease     time.Duration
	claimed   bool
}

// deadlineGitHub observes every Issue label addition.
type deadlineGitHub struct {
	githubprovider.GitHub
	items *createdWorkItems
	now   func() time.Time

	mutex sync.Mutex
	tries []tryDeadline
}

func (github *deadlineGitHub) AddIssueLabels(ctx context.Context, credential, owner, repository string, issue int, labels []string) ([]githubapi.Label, error) {
	observed := tryDeadline{}
	if deadline, ok := ctx.Deadline(); ok {
		observed.deadline, observed.remaining = true, time.Until(deadline)
	}
	if item, err := github.items.Get(context.Background(), github.items.only()); err == nil {
		for _, effect := range item.Effects {
			if effect.State == "PENDING" && !effect.ClaimedUntil.IsZero() {
				observed.claimed, observed.lease = true, effect.ClaimedUntil.Sub(github.now())
				break
			}
		}
	}
	github.mutex.Lock()
	github.tries = append(github.tries, observed)
	github.mutex.Unlock()
	return github.GitHub.AddIssueLabels(ctx, credential, owner, repository, issue, labels)
}

func (github *deadlineGitHub) observed() []tryDeadline {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return slices.Clone(github.tries)
}

// testClock is a clock the test moves.
type testClock struct {
	mutex sync.Mutex
	at    time.Time
}

func (clock *testClock) now() time.Time {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	return clock.at
}

func (clock *testClock) advance(by time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.at = clock.at.Add(by)
}

// T-C5 (red): every try of an effect ends, by its context's deadline,
// before its claim's lease does.
func TestAnEffectTryEndsBeforeItsLease(t *testing.T) {
	h := newHarness(t)
	onStart := strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: work:started\n", 1)
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": onStart}); err != nil {
		t.Fatal(err)
	}
	clock := &testClock{at: time.Now()}
	items := &createdWorkItems{WorkItems: h.config.Core.Repositories.WorkItems}
	github := &deadlineGitHub{GitHub: h.config.Provider.GitHub, items: items, now: clock.now}
	config := h.config
	config.Core.Repositories.WorkItems, config.Provider.GitHub, config.Core.Now = items, github, clock.now
	var err error
	if err = h.recompose(config); err != nil {
		t.Fatal(err)
	}
	// The first try fails, so the effect worker retries it.
	hits := h.github.InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:started", Status: http.StatusBadGateway, Times: 1})

	delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	clock.advance(2 * time.Minute)
	for range 10 {
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}

	tries := github.observed()
	if len(tries) != 2 || hits() != 1 || len(h.turns.submitted()) != 1 {
		t.Fatalf("label additions = %+v, fault hits %d, Turn requests %d; want the failed first try, its retry, and the Turn", tries, hits(), len(h.turns.submitted()))
	}
	for index, try := range tries {
		if !try.claimed {
			t.Fatalf("try %d ran without a recorded claim", index+1)
		}
		if !try.deadline || try.remaining <= 0 || try.remaining > try.lease {
			t.Errorf("try %d: context deadline %t with %s left, want one that ends within the claim's %s left", index+1, try.deadline, try.remaining, try.lease)
		}
	}
}
