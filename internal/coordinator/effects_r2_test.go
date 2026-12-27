package coordinator_test

// Phase-two V2 review fix round 2, the guards J5, J6, and J7 (green by
// design): they pin behaviour of the effect jobs (plan section 3.8, Q14) and
// the App logins (Q5, Q14) that no test pinned yet. The coordinator's clock
// is the test's, so the claim of an effect and the schedule of its tries are
// measured on it.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

const (
	// effectLease and effectLeaseMargin are the coordinator's: a claim of
	// an effect holds for a minute, and its try is abandoned ten seconds
	// before the claim ends, which leaves the time to record its result.
	effectLease       = time.Minute
	effectLeaseMargin = 10 * time.Second
	// startedLabel is the label the on_start hook of onStartLabel adds.
	startedLabel = "work:started"
)

// onStartLabel is the walking skeleton whose development Stage adds
// startedLabel when it starts.
var onStartLabel = strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: "+startedLabel+"\n", 1)

// skewedWorkItems moves the clock by skew right after the first claim of the
// on_start label effect is saved, as a worker that is slow between claiming
// an effect and trying it. It reports whether that claim's try is running:
// from the claim until the next save, which records the try's result.
type skewedWorkItems struct {
	repository.WorkItems
	clock *testClock
	skew  time.Duration

	mutex   sync.Mutex
	skewed  bool
	running bool
}

func (items *skewedWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	saved, err := items.WorkItems.Save(ctx, item)
	if err != nil {
		return saved, err
	}
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.running = false
	claimed := slices.ContainsFunc(saved.Effects, func(effect repository.Effect) bool {
		return effect.Kind == "github_label_add" && effect.Value == startedLabel && effect.State == repository.EffectPending && !effect.ClaimedUntil.IsZero()
	})
	if claimed && !items.skewed {
		items.skewed, items.running = true, true
		items.clock.advance(items.skew)
	}
	return saved, err
}

func (items *skewedWorkItems) inSkewedTry() bool {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.running
}

// skewedHarness is a harness whose coordinator runs on the test's clock over
// skewed Work Items, observing every label addition and every credential
// acquisition during the skewed try.
type skewedHarness struct {
	*harness
	clock   *testClock
	items   *skewedWorkItems
	created *createdWorkItems
	github  *deadlineGitHub

	mutex       sync.Mutex
	credentials int
}

func newSkewedHarness(t *testing.T, skew time.Duration) *skewedHarness {
	t.Helper()
	h := &skewedHarness{harness: newHarness(t), clock: &testClock{at: time.Now()}}
	if _, err := h.harness.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": onStartLabel}); err != nil {
		t.Fatal(err)
	}
	h.items = &skewedWorkItems{WorkItems: h.config.Core.Repositories.WorkItems, clock: h.clock, skew: skew}
	h.created = &createdWorkItems{WorkItems: h.items}
	h.github = &deadlineGitHub{GitHub: h.config.Provider.GitHub, items: h.created, now: h.clock.now}
	config := h.config
	credential := config.Provider.Credential
	config.Provider.Credential = func(ctx context.Context, owner, repository string, id int64) (string, error) {
		if h.items.inSkewedTry() {
			h.mutex.Lock()
			h.credentials++
			h.mutex.Unlock()
		}
		return credential(ctx, owner, repository, id)
	}
	config.Core.Repositories.WorkItems, config.Provider.GitHub, config.Core.Now = h.created, h.github, h.clock.now
	var err error
	if err = h.recompose(config); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *skewedHarness) credentialsInSkewedTry() int {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.credentials
}

// startedEffect returns the on_start label effect of the one Work Item.
func (h *skewedHarness) startedEffect() repository.Effect {
	h.t.Helper()
	item, err := h.created.Get(context.Background(), h.created.only())
	if err != nil {
		h.t.Fatal(err)
	}
	index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool {
		return effect.Kind == "github_label_add" && effect.Value == startedLabel
	})
	if index < 0 {
		h.t.Fatalf("effects = %+v, want the on_start label effect", item.Effects)
	}
	return item.Effects[index]
}

// J5 (guard): a try's deadline is measured from the coordinator's clock when
// the try starts, not from the claim: a worker that is slow between claiming
// an effect and trying it has that much less time. The deadline leaves the
// margin of ten seconds before the claim ends, so the try's result is
// recorded while the claim still holds (Q14).
func TestAnEffectTryLeavesTheLeaseMarginOfItsClaimFromWhenItStarts(t *testing.T) {
	const skew = 30 * time.Second
	h := newSkewedHarness(t, skew)
	delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	tries := h.github.observed()
	if len(tries) != 1 || len(h.turns.submitted()) != 1 {
		t.Fatalf("label additions = %+v, Turn requests %d; want the on_start label and the Turn", tries, len(h.turns.submitted()))
	}
	try := tries[0]
	if !try.claimed || try.lease != effectLease-skew {
		t.Fatalf("the try ran with the claim's %s left, want %s: the scenario must move the clock between the claim and the try", try.lease, effectLease-skew)
	}
	if !try.deadline || try.remaining <= 0 {
		t.Fatalf("the try ran with the context deadline %t and %s left, want a deadline ahead", try.deadline, try.remaining)
	}
	// The wall clock moves while the try runs, so its time left is at most
	// the claim's less the margin, and not much less.
	if left := try.lease - try.remaining; left < effectLeaseMargin || left > effectLeaseMargin+5*time.Second {
		t.Errorf("the try's deadline ends %s before its claim, want the margin %s", left, effectLeaseMargin)
	}
}

// J5 (guard): a claim whose lease, less the margin, already ended when its
// try would start is not tried at all: the try acquires no credential and
// makes no GitHub call, and its failure is recorded for a retry, which runs.
func TestAnEffectClaimThatEndedBeforeItsTryIsNotTried(t *testing.T) {
	h := newSkewedHarness(t, effectLease-effectLeaseMargin+5*time.Second)
	delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if calls, tries := h.credentialsInSkewedTry(), h.github.observed(); calls != 0 || len(tries) != 0 {
		t.Errorf("the try of the ended claim acquired %d credentials and added the labels %+v, want nothing", calls, tries)
	}
	if effect := h.startedEffect(); effect.State != repository.EffectPending || effect.Tries != 1 || effect.LastError == "" || !effect.ClaimedUntil.IsZero() {
		t.Errorf("the on_start label effect = %+v, want its failed try recorded for a retry", effect)
	}
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Errorf("Turn requests = %+v, want none before the on_start label", requests)
	}

	h.clock.advance(2 * time.Minute)
	for range 10 {
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}
	if effect, tries := h.startedEffect(), h.github.observed(); effect.State != repository.EffectDone || len(tries) != 1 || len(h.turns.submitted()) != 1 {
		t.Errorf("after the retry the on_start label effect = %+v with %d label additions and %d Turn requests, want it DONE once and the Turn requested", effect, len(tries), len(h.turns.submitted()))
	}
}

// timedGitHub records the coordinator's clock at every addition of the
// on_start label startedLabel to the Issue. Since V3 the effect's failure
// hands the Work Item off, which projects the Human Handoff label: an
// addition of another label is no try of the effect.
type timedGitHub struct {
	githubprovider.GitHub
	now func() time.Time

	mutex sync.Mutex
	at    []time.Time
}

func (github *timedGitHub) AddIssueLabels(ctx context.Context, credential, owner, repository string, issue int, labels []string) ([]githubapi.Label, error) {
	if slices.Contains(labels, startedLabel) {
		github.mutex.Lock()
		github.at = append(github.at, github.now())
		github.mutex.Unlock()
	}
	return github.GitHub.AddIssueLabels(ctx, credential, owner, repository, issue, labels)
}

// J6 (guard): a failed effect is retried a minute after its first failure
// and twice as long after each further one, eight tries in all (Q14). The
// clock moves a minute at a time and every due effect runs at once, so the
// tries happen exactly on the schedule.
func TestAFailedEffectIsRetriedAfterAMinuteDoubledForEveryTry(t *testing.T) {
	h := newHarness(t)
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": onStartLabel}); err != nil {
		t.Fatal(err)
	}
	clock := &testClock{at: time.Now()}
	github := &timedGitHub{GitHub: h.config.Provider.GitHub, now: clock.now}
	config := h.config
	config.Provider.GitHub, config.Core.Now = github, clock.now
	var err error
	if err = h.recompose(config); err != nil {
		t.Fatal(err)
	}
	hits := h.github.InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: startedLabel, Status: http.StatusBadGateway, Times: -1})

	delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	// The schedule spans 1+2+...+64 = 127 minutes.
	for range 140 {
		clock.advance(time.Minute)
		for drained := 0; ; drained++ {
			if drained == 20 {
				t.Fatal("ProcessEffects never ran out of due effects")
			}
			processed, err := h.coordinator.ProcessEffects(context.Background())
			if err != nil {
				t.Fatalf("ProcessEffects() error = %v", err)
			}
			if !processed {
				break
			}
		}
	}

	github.mutex.Lock()
	at := slices.Clone(github.at)
	github.mutex.Unlock()
	var gaps []time.Duration
	for index := 1; index < len(at); index++ {
		gaps = append(gaps, at[index].Sub(at[index-1]))
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, 64 * time.Minute}
	if len(at) != 8 || hits() != 8 || !slices.Equal(gaps, want) {
		t.Errorf("%d tries (%d failed calls) with the gaps %v, want 8 tries with the gaps %v", len(at), hits(), gaps, want)
	}
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Errorf("Turn requests = %+v, want none after the on_start label failed", requests)
	}
}

// J7 (guard): the Developer App's login decides which comments are
// Omnigrex's own, so a login that does not resolve, or resolves blank,
// fails closed: the coordinator posts no comment, here the report of a
// rejected binding, and the delivery is retried. A login that a failed
// resolution returns is no login either. The resolved login is the control.
func TestAnUnresolvedDeveloperLoginPostsNoComment(t *testing.T) {
	unavailable := errors.New("GitHub is unavailable")
	for name, tc := range map[string]struct {
		login     func(context.Context) (string, error)
		commented bool
	}{
		"the resolved login":                {login: login(developerBot), commented: true},
		"a blank login":                     {login: login("")},
		"a whitespace login":                {login: login(" \t")},
		"a login with a resolution failure": {login: func(context.Context) (string, error) { return developerBot, unavailable }},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			config := h.config
			config.Provider.DeveloperLogin = tc.login
			var err error
			if err = h.recompose(config); err != nil {
				t.Fatal(err)
			}
			delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:missing")
			err = h.complete(h.claim(delivery), h.normalized(delivery), 1)
			comments := 0
			for _, mutation := range h.omnigrexMutations() {
				if mutation.Method == http.MethodPost && strings.HasSuffix(mutation.Path, "/comments") {
					comments++
				}
			}
			if tc.commented {
				if err != nil || comments != 1 {
					t.Fatalf("Complete() error = %v with %d Omnigrex comments, want the rejection reported once", err, comments)
				}
				return
			}
			if err == nil || errors.Is(err, webhook.ErrPermanent) {
				t.Errorf("Complete() error = %v, want a retryable failure", err)
			}
			if comments != 0 {
				t.Errorf("Omnigrex comments = %d, want none without the Developer App's login", comments)
			}
			if completed := h.deliveries.list(); len(completed) != 0 {
				t.Errorf("completed deliveries = %q, want none", completed)
			}
		})
	}
}
