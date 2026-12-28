package coordinator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

const mirroredSecret = "deployment-secret"

var (
	// errOutage is a temporary failure, errGone one that no retry cures.
	errOutage = errors.New("GitHub is unavailable")
	errGone   = fmt.Errorf("%w: the Issue is locked", integration.ErrPermanent)

	ann = repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann", ExternalID: "ann@corp.example"}
)

// mirroringProvider stands in for the Code Host: it records what is posted and
// written, or fails with the error that fail returns for it.
type mirroringProvider struct {
	integration.Provider
	fail    func(what string) error
	posted  []integration.MirroredEntry
	posts   int
	writes  []integration.IssueWrite
	created []integration.IssueCreation
	// nestings are the numbers of the Issues under which the Linked Issue was
	// nested, one for each try.
	nestings []int64
	// issue is the Linked Issue, closed tells its state, and now is the time of
	// its writes.
	issue  linkedIssue
	closed bool
	now    func() time.Time
	// stated, if set, runs once a write closed or reopened the Issue.
	stated func()
	// between runs once a write read the Issue and before it changes it, and
	// answered after that and before its response.
	between, answered func()
	// reading runs once the state of the Issue is read.
	reading  func()
	existing integration.ExistingIssue
	// ignores tells that the Code Host accepts a write without applying it, and
	// applied counts the texts that it applied.
	ignores bool
	applied int
}

// linkedIssue is what the Linked Issue shows, and when it last changed.
type linkedIssue struct {
	title, description string
	updated            time.Time
}

func (provider *mirroringProvider) failure(what string) error {
	if provider.fail == nil {
		return nil
	}
	return provider.fail(what)
}

func (provider *mirroringProvider) PostEntry(_ context.Context, entry integration.MirroredEntry) error {
	if err := provider.failure(entry.Text); err != nil {
		return err
	}
	provider.posts++
	if !slices.ContainsFunc(provider.posted, func(posted integration.MirroredEntry) bool { return posted.Key == entry.Key }) {
		provider.posted = append(provider.posted, entry)
	}
	return nil
}

func (*mirroringProvider) ShowsTitle(title string) bool { return title != ownMark }

// ownMark is a title of which nothing is left on the Issue.
const ownMark = "<!-- omnigrex -->"

// rendered is text as the Linked Issue shows it: one that an agent wrote with
// its mentions broken.
func rendered(text integration.IssueText) string {
	if text.Agent {
		return strings.ReplaceAll(text.Public, "@", "(at)")
	}
	return text.Public
}

func (*mirroringProvider) IsTitle(text integration.IssueText, shown string) bool {
	return text.Is(shown, strings.TrimSpace)
}

func (*mirroringProvider) IsDescription(text integration.IssueText, shown string) bool {
	return text.Is(shown, strings.TrimSpace) || strings.TrimSpace(shown) == strings.TrimSpace(rendered(text))
}

func (*mirroringProvider) ExplainCause(cause repository.HandoffCause) string { return string(cause) }

func (*mirroringProvider) Quotable(text string) string { return strings.ReplaceAll(text, "@", "(at)") }

func (*mirroringProvider) ShowsOutput(output string) bool { return strings.TrimSpace(output) != "" }

// shownOf is which of texts live is, by is, since updated.
func shownOf(texts []integration.IssueText, live string, updated time.Time, is func(integration.IssueText, string) bool) integration.ShownText {
	for index, text := range slices.Backward(texts) {
		if is(text, live) {
			return integration.ShownText{Known: index + 1, Updated: updated}
		}
	}
	return integration.ShownText{Text: live, Updated: updated}
}

func (provider *mirroringProvider) shows(titles, descriptions []integration.IssueText) integration.WrittenIssue {
	return integration.WrittenIssue{
		Issue: repository.LinkedIssue{ID: 70, Number: 7}, Title: shownOf(titles, provider.issue.title, provider.issue.updated, provider.IsTitle),
		Description: shownOf(descriptions, provider.issue.description, provider.issue.updated, provider.IsDescription), Closed: provider.closed,
	}
}

func (provider *mirroringProvider) WriteIssue(_ context.Context, write integration.IssueWrite) (integration.WrittenIssue, error) {
	provider.writes = append(provider.writes, write)
	if err := provider.failure("write"); err != nil {
		return integration.WrittenIssue{}, err
	}
	found := provider.shows(write.Titles, write.Descriptions)
	provider.run(&provider.between)
	lacks := func(shown integration.ShownText, texts []integration.IssueText) bool {
		return write.Takeover || shown.Known != 0 && shown.Known != len(texts)
	}
	for _, text := range []struct {
		shown integration.ShownText
		texts []integration.IssueText
		live  *string
	}{{found.Title, write.Titles, &provider.issue.title}, {found.Description, write.Descriptions, &provider.issue.description}} {
		if lacks(text.shown, text.texts) && !provider.ignores {
			*text.live, provider.issue.updated = rendered(text.texts[len(text.texts)-1]), provider.now().Truncate(time.Second)
			provider.applied++
		}
	}
	if write.Closed != nil && *write.Closed != provider.closed && !provider.ignores {
		if provider.closed = *write.Closed; provider.stated != nil {
			provider.stated()
		}
	}
	written := provider.shows(write.Titles, write.Descriptions)
	for _, text := range []struct{ before, after *integration.ShownText }{{&found.Title, &written.Title}, {&found.Description, &written.Description}} {
		if text.before.Known == text.after.Known && text.before.Text == text.after.Text {
			*text.after = *text.before
		}
	}
	provider.run(&provider.answered)
	return written, provider.failure("written")
}

// run runs a hook once.
func (provider *mirroringProvider) run(hook *func()) {
	if run := *hook; run != nil {
		*hook = nil
		run()
	}
}

func (provider *mirroringProvider) CreateIssue(_ context.Context, creation integration.IssueCreation) (integration.WrittenIssue, error) {
	provider.created = append(provider.created, creation)
	if err := provider.failure("create"); err != nil {
		return integration.WrittenIssue{}, err
	}
	if provider.issue.updated.IsZero() {
		provider.issue = linkedIssue{rendered(creation.Titles[len(creation.Titles)-1]), rendered(creation.Descriptions[len(creation.Descriptions)-1]), provider.now().Truncate(time.Second)}
	}
	return provider.shows(creation.Titles, creation.Descriptions), nil
}

func (provider *mirroringProvider) ReadIssue(context.Context, repository.CodeRepository, int64) (integration.ExistingIssue, error) {
	return provider.existing, provider.failure("read")
}

func (provider *mirroringProvider) NestIssue(_ context.Context, _ integration.WorkItemReference, parent repository.LinkedIssue) error {
	provider.nestings = append(provider.nestings, parent.Number)
	return provider.failure("nest")
}

func (*mirroringProvider) NameSubject(issue repository.LinkedIssue) string {
	return fmt.Sprintf("Issue #%d", issue.Number)
}

func (*mirroringProvider) SubjectKind() string { return "Issue" }

func (*mirroringProvider) SubjectURL(repository.CodeRepository, repository.LinkedIssue) string {
	return "https://example.com/7"
}

func (*mirroringProvider) MirroringAdvice(lane repository.MirrorLane, linked bool) string {
	return fmt.Sprintf("%s linked %t", lane, linked)
}

// mirroringRun is a Coordinator with one Work Item that nobody started, whose
// clock the test moves.
type mirroringRun struct {
	*Coordinator
	t        *testing.T
	provider *mirroringProvider
	now      time.Time
	log      bytes.Buffer
	// altered, if set, runs after alter.
	altered   func()
	reference integration.WorkItemReference
	submitted int
}

// mirroringOf mirrors W-1, which is linked to the Issue #7 or, for linked
// false, has no Issue.
func mirroringOf(t *testing.T, linked bool) *mirroringRun {
	t.Helper()
	run := &mirroringRun{t: t, provider: &mirroringProvider{}, now: conversationStart.Add(time.Hour)}
	run.provider.now = func() time.Time { return run.now }
	run.reference = integration.WorkItemReference{ID: "work-item-1", Repository: repository.CodeRepository{ID: 3, Owner: "fake", Name: "home"}}
	texts := repository.TextRevision{Title: "Greet", Description: "Hello", Author: ann, At: conversationStart}
	item := repository.WorkItem{ID: run.reference.ID, Repository: run.reference.Repository, Texts: []repository.TextRevision{texts}, Workflow: "x"}
	if linked {
		run.reference.Issue = repository.LinkedIssue{ID: 70, Number: 7}
		texts.Author, texts.Updated = conversationAuthor, conversationStart
		item = newWorkItem(run.reference, texts)
		item.ID, item.Workflow = run.reference.ID, "x"
		run.provider.issue = linkedIssue{texts.Title, texts.Description, conversationStart}
	}
	repositories := repositorymemory.New()
	run.Coordinator = &Coordinator{activity: newActivity(repositories), config: Config{
		Repositories: repositories, Provider: run.provider, Roles: role.BuiltinCatalog(), Now: func() time.Time { return run.now },
		Turns:  &queuedTurns{},
		Logger: slog.New(slog.NewTextHandler(&run.log, nil)),
		Redact: func(text string) string { return strings.ReplaceAll(text, mirroredSecret, "[REDACTED]") },
	}}
	if _, err := repositories.WorkItems.Create(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	return run
}

// alter stores a change of the Work Item that no operation makes.
func (run *mirroringRun) alter(change func(item *repository.WorkItem)) {
	run.t.Helper()
	_, err := run.change(run.t.Context(), run.reference.ID, func(item *repository.WorkItem) error {
		change(item)
		return nil
	})
	run.must(err)
	if run.altered != nil {
		run.altered()
	}
}

// start starts an Attempt of the Work Item.
func (run *mirroringRun) start() {
	run.t.Helper()
	canonical := []byte(`{"name":"x"}`)
	snapshot := sha256.Sum256(canonical)
	hash := hex.EncodeToString(snapshot[:])
	run.must(run.config.Repositories.Snapshots.Put(run.t.Context(), repository.DefinitionSnapshot{Hash: hash, Canonical: canonical}))
	run.alter(func(item *repository.WorkItem) {
		started := activeItem(item.ID, "x", "build")
		item.Attempts, item.Participants = started.Attempts, started.Participants
		item.Attempts[0].Definition = hash
	})
}

func (run *mirroringRun) must(err error) {
	run.t.Helper()
	if err != nil {
		run.t.Fatal(err)
	}
}

// say posts text as a message of Ann's.
func (run *mirroringRun) say(text string) {
	run.t.Helper()
	result, err := run.Comment(run.t.Context(), run.reference.ID, Submission{By: ann, Key: text, Text: text})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("a message was refused: %s", result.Reason)
	}
}

// byAnn is a submission of Ann's under key.
func byAnn(key string) Submission { return Submission{By: ann, Key: key} }

// anew is a submission of Ann's under a key that no other one has.
func (run *mirroringRun) anew() Submission {
	run.submitted++
	return byAnn(fmt.Sprintf("submission-%d", run.submitted))
}

// did checks that what somebody did in Omnigrex was accepted.
func (run *mirroringRun) did(result ActionResult, err error) {
	run.t.Helper()
	if run.must(err); !result.Accepted {
		run.t.Fatalf("an operation was refused: %s", result.Reason)
	}
}

// drain mirrors until nothing is due, and returns how many tries it took.
func (run *mirroringRun) drain() int {
	run.t.Helper()
	for tries := range 100 {
		handled, err := run.Mirror(run.t.Context())
		run.must(err)
		if !handled {
			return tries
		}
	}
	run.t.Fatal("the mirroring never came to rest")
	return 0
}

func (run *mirroringRun) item() repository.WorkItem {
	run.t.Helper()
	item, err := run.config.Repositories.WorkItems.Get(run.t.Context(), run.reference.ID)
	run.must(err)
	return item
}

// onIssue is an edit of the Issue by alice at the second of the run: its title,
// its description, or both, and "" for one that she leaves alone. It returns
// what the edit's webhook tells, for deliver.
func (run *mirroringRun) onIssue(title, description string, second int) integration.IssueTexts {
	issue := &run.provider.issue
	issue.updated = conversationStart.Add(time.Duration(second) * time.Second)
	event := integration.IssueTexts{Author: conversationAuthor, Updated: issue.updated}
	if title != "" {
		issue.title, event.Title = title, &title
	}
	if description != "" {
		issue.description, event.Description = description, &description
	}
	return event
}

func (run *mirroringRun) deliver(event integration.IssueTexts) {
	run.t.Helper()
	run.must(run.EditTexts(run.t.Context(), run.reference, event))
}

// replace replaces the texts in Omnigrex as Ann at the second of the run.
func (run *mirroringRun) replace(title, description string, second int) {
	run.t.Helper()
	run.now = conversationStart.Add(time.Duration(second) * time.Second)
	run.did(run.ReplaceTexts(run.t.Context(), run.reference.ID, new(title), new(description), run.anew()))
}

// describe replaces the description as the action of a Workflow under key does
// at the second of the run.
func (run *mirroringRun) describe(description, key string, second int) {
	run.t.Helper()
	run.now = conversationStart.Add(time.Duration(second) * time.Second)
	run.must(run.Coordinator.describe(run.t.Context(), run.reference.ID, description, key))
}

// wantAlike checks that the Issue shows what the Work Item says, and that
// nothing waits.
func (run *mirroringRun) wantAlike() {
	run.t.Helper()
	item := run.item()
	latest, issue := item.Texts[len(item.Texts)-1], run.provider.issue
	if issue.title != latest.Title || issue.description != latest.Description || titleText.waits(item) || descriptionText.waits(item) {
		run.t.Errorf("the Issue shows %q/%q and the Work Item says %q/%q with %+v, want the same", issue.title, issue.description, latest.Title, latest.Description, item.Mirror)
	}
}

func (run *mirroringRun) failures() []repository.MirrorJob {
	run.t.Helper()
	failures, err := run.MirroringFailures(run.t.Context(), run.reference.ID)
	run.must(err)
	return failures
}

func (run *mirroringRun) wantPosted(want ...string) {
	run.t.Helper()
	var got []string
	for _, entry := range run.provider.posted {
		got = append(got, entry.Text)
	}
	if !slices.Equal(got, want) {
		run.t.Errorf("posted entries = %q, want %q", got, want)
	}
}

// revisions are the title and description of each revision of the Work Item.
func (run *mirroringRun) wantRevisions(want ...string) {
	run.t.Helper()
	var got []string
	for _, texts := range run.item().Texts {
		got = append(got, texts.Author.Name+": "+texts.Title+"/"+texts.Description)
	}
	if !slices.Equal(got, want) {
		run.t.Errorf("revisions = %q, want %q", got, want)
	}
}

// A temporary failure is retried with growing pauses and holds back what comes
// after it, so entries appear in the order of the conversation. After its last
// try the entry is given up: the failure shows with its cause and time and is
// logged, the next entry is posted, and the failure goes away (UI-Q41, Q42).
func TestAnEntryIsRetriedGivenUpAndPassed(t *testing.T) {
	run := mirroringOf(t, true)
	run.say("First.")
	run.say("Second.")
	run.provider.fail = func(what string) error {
		if what == "First." {
			return errOutage
		}
		return nil
	}
	var pauses []time.Duration
	for range maxEffectTries - 1 {
		if tries := run.drain(); tries != 1 {
			t.Fatalf("tries = %d, want one before each pause", tries)
		}
		before := run.now
		for run.now = run.now.Add(time.Second); ; run.now = run.now.Add(time.Second) {
			due, err := run.config.Repositories.Mirroring.Due(t.Context(), run.now, 1)
			run.must(err)
			if len(due) != 0 {
				break
			}
		}
		pauses = append(pauses, run.now.Sub(before))
		if failures := run.failures(); len(failures) != 0 {
			t.Fatalf("failures while it is still tried = %+v, want none", failures)
		}
	}
	for index := 1; index < len(pauses); index++ {
		if pauses[index] <= pauses[index-1] {
			t.Errorf("pauses = %v, want them to grow", pauses)
		}
	}
	run.wantPosted()

	// The last try gives up, and the outage lasts, so the failure stays.
	run.provider.fail = func(string) error { return errOutage }
	if tries := run.drain(); tries != 2 {
		t.Fatalf("tries = %d, want the last one of the first entry and the first one of the second", tries)
	}
	failures := run.failures()
	if len(failures) != 1 || failures[0].Failure != errOutage.Error() || !failures[0].FailedAt.Equal(run.now) || failures[0].Lane != repository.MirrorConversation {
		t.Errorf("failures = %+v, want the outage at %s", failures, run.now)
	}
	if log := run.log.String(); !strings.Contains(log, "gave something up") || !strings.Contains(log, errOutage.Error()) {
		t.Errorf("log = %q, want the failure", log)
	}

	run.provider.fail = nil
	run.now = run.now.Add(time.Hour)
	run.drain()
	run.wantPosted("Second.")
	if failures := run.failures(); len(failures) != 0 {
		t.Errorf("failures once mirroring works again = %+v, want none", failures)
	}
}

// A database that was restored from a backup gives the positions, and the number
// of the first Attempt that ends in a Human Handoff, to other entries. The Issue
// still has the comments of the earlier ones, and the new ones are posted beside
// them.
func TestAnEntryAfterARestoreIsPosted(t *testing.T) {
	for name, record := range map[string]func(run *mirroringRun, text string){
		"a message": func(run *mirroringRun, text string) { run.say(text) },
		"a Human Handoff": func(run *mirroringRun, text string) {
			run.start()
			run.alter(func(item *repository.WorkItem) {
				attempt := &item.Attempts[0]
				attempt.State, attempt.Activations[0].State = repository.AttemptHumanHandoff, repository.ActivationEnded
				attempt.Handoff = &repository.Handoff{Cause: repository.HandoffNoOutcome, Activation: attempt.Activations[0].ID, Detail: text, At: run.now}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			lost, restored := mirroringOf(t, true), mirroringOf(t, true)
			record(lost, "Before the restore.")
			lost.drain()
			restored.provider.posted, restored.now = lost.provider.posted, lost.now.Add(time.Hour)
			record(restored, "After the restore.")
			restored.drain()
			if posted := restored.provider.posted; len(posted) != 2 {
				t.Errorf("posted entries = %+v, want the one before and the one after the restore", posted)
			}
		})
	}
}

// What the Code Host refuses for good is given up at its first try, so it does
// not hold back what comes after it.
func TestADefiniteRefusalGivesUpAtOnce(t *testing.T) {
	run := mirroringOf(t, true)
	run.say("Refused.")
	run.provider.fail = func(string) error { return errGone }
	if tries := run.drain(); tries != 1 {
		t.Fatalf("tries = %d, want one", tries)
	}
	if failures := run.failures(); len(failures) != 1 || !strings.Contains(failures[0].Failure, "the Issue is locked") {
		t.Fatalf("failures = %+v, want the refusal", failures)
	}
	// An entry that is not mirrored proves nothing about the Code Host.
	run.must(run.Record(t.Context(), run.reference.ID, writtenComment(1, "From the Issue.")))
	run.drain()
	if failures := run.failures(); len(failures) != 1 {
		t.Errorf("failures after an entry that is not mirrored = %+v, want the refusal still", failures)
	}
	run.provider.fail = nil
	run.say("Accepted.")
	run.drain()
	run.wantPosted("Accepted.")
	if failures := run.failures(); len(failures) != 0 {
		t.Errorf("failures = %+v, want none", failures)
	}
}

// A lane that a worker claimed is left to it until its claim ends, and what a
// crashed worker had claimed is then tried again, counting its try.
func TestAClaimedLaneIsLeftToItsWorker(t *testing.T) {
	run := mirroringOf(t, true)
	run.say("Once.")
	run.say("Once.") // The same request again, as after a lost response.
	concurrent := 0
	run.provider.fail = func(string) error {
		run.provider.fail = nil
		concurrent = run.drain()
		return nil
	}
	run.drain()
	run.wantPosted("Once.")
	if concurrent != 0 {
		t.Errorf("tries of a second worker during the first one's = %d, want none", concurrent)
	}

	run.say("Crashed.")
	due, err := run.config.Repositories.Mirroring.Due(t.Context(), run.now, 1)
	if err != nil || len(due) != 1 {
		t.Fatalf("Due() = %+v, %v, want the conversation", due, err)
	}
	claimed := due[0]
	claimed.Tries, claimed.ClaimedUntil = 1, run.now.Add(effectLease)
	run.must(run.config.Repositories.Mirroring.Save(t.Context(), due[0], claimed))
	if tries := run.drain(); tries != 0 {
		t.Errorf("tries under the crashed worker's claim = %d, want none", tries)
	}
	run.now = run.now.Add(effectLease)
	run.drain()
	run.wantPosted("Once.", "Crashed.")
}

// staleDue returns the lanes that are due, and lets another worker handle them
// before it does.
type staleDue struct {
	repository.Mirroring
	meanwhile func()
}

func (stale *staleDue) Due(ctx context.Context, now time.Time, limit int) ([]repository.MirrorJob, error) {
	due, err := stale.Mirroring.Due(ctx, now, limit)
	if meanwhile := stale.meanwhile; meanwhile != nil {
		stale.meanwhile = nil
		meanwhile()
	}
	return due, err
}

// Two workers read the same lane as due, and one of them posts the entry.
func TestTwoWorkersThatFindTheSameLanePostOnce(t *testing.T) {
	run := mirroringOf(t, true)
	run.say("Once.")
	run.config.Repositories.Mirroring = &staleDue{Mirroring: run.config.Repositories.Mirroring, meanwhile: func() { run.drain() }}
	run.drain()
	if run.wantPosted("Once."); run.provider.posts != 1 {
		t.Errorf("posts = %d, want one", run.provider.posts)
	}
}

// failingReads fails to read the conversation or the Work Item, and failingSave
// (conversation_internal_test.go) to store it.
type failingReads struct {
	repository.Conversation
	repository.WorkItems
}

func (failingReads) List(context.Context, string) ([]repository.Entry, error) { return nil, errStore }

// A failure to read or to store is an error of the worker and no try of the Code
// Host: the lane stays where it was, with all its tries, and is due again once
// the claim ends, but not before.
func TestAFailureOfTheRepositoryUsesUpNoTry(t *testing.T) {
	for name, test := range map[string]struct {
		lane repository.MirrorLane
		fail func(repositories *repository.Repositories)
	}{
		"reading the conversation": {repository.MirrorConversation, func(repositories *repository.Repositories) {
			repositories.Conversation = failingReads{Conversation: repositories.Conversation}
		}},
		"storing what was written": {repository.MirrorIssue, func(repositories *repository.Repositories) {
			repositories.WorkItems = failingSave{repositories.WorkItems}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, true)
			laneOf := func() repository.MirrorJob {
				lanes, err := run.config.Repositories.Mirroring.Lanes(t.Context(), run.reference.ID)
				run.must(err)
				return lanes[slices.IndexFunc(lanes, func(lane repository.MirrorJob) bool { return lane.Lane == test.lane })]
			}
			run.say("First.")
			run.replace("Greet", "Hello all", 3600)
			run.drain()
			before, working := laneOf(), run.config.Repositories
			if test.lane == repository.MirrorConversation {
				run.say("Second.")
			} else {
				run.replace("Greet", "Hello everybody", 3700)
			}
			test.fail(&run.config.Repositories)
			for range maxEffectTries + 1 {
				if handled, err := run.Mirror(t.Context()); !handled || !errors.Is(err, errStore) {
					t.Fatalf("Mirror() = %t, %v, want the store's error", handled, err)
				}
				if after := laneOf(); after.Handled != before.Handled || after.Tries != 0 || after.Failure != "" {
					t.Fatalf("lane = %+v, want it at %d without a try", after, before.Handled)
				}
				if handled, err := run.Mirror(t.Context()); handled || err != nil {
					t.Fatalf("Mirror() during the claim = %t, %v, want nothing due", handled, err)
				}
				run.now = run.now.Add(effectLease)
			}
			run.config.Repositories = working
			run.drain()
			if after := laneOf(); after.Handled <= before.Handled {
				t.Errorf("lane = %+v, want it to go on after %d", after, before.Handled)
			}
			run.wantAlike()
		})
	}
}

// The kind and the origin of an entry alone decide whether it is mirrored, and
// where (UI-Q17, Q26, Q33).
func TestWhatIsMirrored(t *testing.T) {
	agent := repository.Person{Kind: repository.PersonAgent, Name: "developer"}
	bot := repository.Person{Kind: repository.PersonBot, Name: "ci[bot]"}
	for name, test := range map[string]struct {
		entry repository.Entry
		want  repository.MirrorLane
	}{
		"a person's message in Omnigrex":            {repository.Entry{Kind: repository.EntryMessage, Author: ann}, repository.MirrorConversation},
		"a person's action in Omnigrex":             {repository.Entry{Kind: repository.EntryHumanAction, Author: ann}, repository.MirrorConversation},
		"an agent's message":                        {repository.Entry{Kind: repository.EntryMessage, Author: agent}, repository.MirrorConversation},
		"a question round":                          {repository.Entry{Kind: repository.EntryQuestions, Author: agent}, repository.MirrorConversation},
		"a Human Handoff":                           {repository.Entry{Kind: repository.EntryHandoff, Author: repository.OmnigrexPerson}, repository.MirrorConversation},
		"an agent's comment on the Change Proposal": {repository.Entry{Kind: repository.EntryMessage, Author: agent, ChangeProposal: 8}, ""},
		"a comment":                                 {repository.Entry{Kind: repository.EntryMessage, Author: conversationAuthor, CommentID: 1}, ""},
		"a bot's comment":                           {repository.Entry{Kind: repository.EntryMessage, Author: bot, CommentID: 1}, ""},
		"an action on the Issue":                    {repository.Entry{Kind: repository.EntryHumanAction, Author: conversationAuthor}, ""},
		"a person's Review in Omnigrex":             {repository.Entry{Kind: repository.EntryReview, Author: ann, ChangeProposal: 8}, repository.MirrorReviews},
		"one without a Change Proposal":             {repository.Entry{Kind: repository.EntryReview, Author: ann}, repository.MirrorConversation},
		"the Reviewer's Review":                     {repository.Entry{Kind: repository.EntryReview, Author: agent, ChangeProposal: 8}, ""},
		"a review on the Code Host":                 {repository.Entry{Kind: repository.EntryReview, Author: conversationAuthor, ChangeProposal: 8}, ""},
		"what Omnigrex posted":                      {repository.Entry{Kind: repository.EntryMessage, Author: repository.OmnigrexPerson}, ""},
		"a refusal that was posted":                 {repository.Entry{Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson}, ""},
		"an outcome summary":                        {repository.Entry{Kind: repository.EntryOutcome, Author: agent}, ""},
		"a Stage output":                            {repository.Entry{Kind: repository.EntryStageOutput, Author: agent}, ""},
	} {
		if got := laneOf(test.entry); got != test.want {
			t.Errorf("%s: laneOf = %q, want %q", name, got, test.want)
		}
	}
}

// A Review is mirrored with all that it judged, to the Change Proposal of its
// number, and without a secret, which stays in the conversation as it was
// written (UI-Q26, Q43).
func TestAReviewIsMirroredWithItsComments(t *testing.T) {
	run := mirroringOf(t, true)
	review := func(secret string) repository.Review {
		return repository.Review{Verdict: definition.ReviewChangesRequested, Commit: "c1", Comments: []repository.InlineComment{
			{Path: "a.go", StartSide: repository.ReviewSideLeft, StartLine: 9, Line: 3, Side: repository.ReviewSideRight, Text: "Not " + secret + "."},
			{Path: secret + ".go", Side: repository.ReviewSideRight, Text: "Why?"},
		}}
	}
	written := review(mirroredSecret)
	conversation := run.config.Repositories.Conversation
	entry, err := conversation.Record(t.Context(), run.reference.ID, repository.Entry{
		Kind: repository.EntryReview, Author: ann, At: run.now, Text: "Drop " + mirroredSecret + ".", Operation: "review:k1", ChangeProposal: 8, Review: &written,
	})
	run.must(err)
	run.drain()
	want := []integration.MirroredEntry{{
		Key: entryKey(entry), WorkItem: run.provider.posted[0].WorkItem, Kind: repository.EntryReview, Author: ann, Text: "Drop [REDACTED].", ChangeProposal: 8, Review: review("[REDACTED]"),
	}}
	if !reflect.DeepEqual(run.provider.posted, want) {
		t.Errorf("posted = %+v, want %+v", run.provider.posted, want)
	}
	if entries, err := conversation.List(t.Context(), run.reference.ID); err != nil || len(entries) != 1 || !reflect.DeepEqual(*entries[0].Review, review(mirroredSecret)) {
		t.Errorf("conversation = %+v, %v, want the Review as it was written", entries, err)
	}
}

// Nothing that is mirrored holds a secret of the deployment (UI-Q43).
func TestNoSecretIsMirrored(t *testing.T) {
	run := mirroringOf(t, true)
	run.say("Use " + mirroredSecret + ".")
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet "+mirroredSecret), new("Hello "+mirroredSecret), run.anew()))
	run.drain()
	run.wantPosted("Use [REDACTED].")
	if len(run.provider.writes) != 1 {
		t.Fatalf("writes = %+v, want one", run.provider.writes)
	}
	if issue := run.provider.issue; issue.title != "Greet [REDACTED]" || issue.description != "Hello [REDACTED]" {
		t.Errorf("Issue = %+v, want its texts redacted", issue)
	}
	coordinator := &Coordinator{config: Config{Redact: run.config.Redact, Repositories: repository.Repositories{Collaboration: oneRound{}}}}
	for _, entry := range []repository.Entry{{Kind: repository.EntryQuestions, Round: "R1"}, {Kind: repository.EntryAnswer, Input: "A1"}} {
		round, answers, err := coordinator.redactedRound(t.Context(), "work-item-1", entry)
		if err != nil || round.Introduction != "About [REDACTED]" || round.Questions[0].Body != "Keep [REDACTED]?" || round.Questions[0].Options[0].Label != "Keep [REDACTED]" {
			t.Errorf("round of the entry %s = %+v, %v, want it redacted", entry.Kind, round, err)
		}
		if entry.Kind == repository.EntryAnswer && (len(answers) != 1 || answers[0].Text != "Not [REDACTED].") {
			t.Errorf("answers = %+v, want them redacted", answers)
		}
	}
}

// oneRound holds a question round and an answer with a secret.
type oneRound struct{ repository.Collaboration }

func (oneRound) Get(context.Context, string) (collaboration.State, error) {
	return collaboration.State{
		Rounds: []collaboration.Round{{ID: "R1", Introduction: "About " + mirroredSecret, Questions: []collaboration.Question{
			{ID: "Q1", Body: "Keep " + mirroredSecret + "?", Options: []collaboration.Option{{ID: "keep", Label: "Keep " + mirroredSecret}}},
		}}},
		Inputs: []collaboration.Input{{ID: "A1", RoundID: "R1", Answers: []collaboration.QuestionAnswer{{QuestionID: "Q1", Text: "Not " + mirroredSecret + "."}}}},
	}, nil
}

// plainTexts are texts without a secret.
func plainTexts(texts ...string) []integration.IssueText {
	var plain []integration.IssueText
	for _, text := range texts {
		plain = append(plain, integration.IssueText{Text: text, Public: text})
	}
	return plain
}

// The title and description are written as they are now, not change by change,
// and a write tells what the Issue may hold (UI-Q5).
func TestTheIssueIsWrittenAsTheWorkItemIsNow(t *testing.T) {
	run := mirroringOf(t, true)
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet"), new("Hello all"), run.anew()))
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet them"), new("Hello all"), run.anew()))
	run.did(run.Close(t.Context(), run.reference.ID, byAnn("close-1")))
	run.drain()
	if len(run.provider.writes) != 1 {
		t.Fatalf("writes = %+v, want one", run.provider.writes)
	}
	write := run.provider.writes[0]
	if !slices.Equal(write.Titles, plainTexts("Greet", "Greet", "Greet them")) || !slices.Equal(write.Descriptions, plainTexts("Hello", "Hello all", "Hello all")) || write.Closed == nil || !*write.Closed || write.Takeover {
		t.Errorf("write = %+v, want the held texts first, the current ones last, and the closing", write)
	}
	held := repository.MirroredText{Revision: 3, At: run.now}
	if mirror := run.item().Mirror; mirror.Title != held || mirror.Description != held || mirror.StateWaits || !run.provider.closed {
		t.Errorf("Mirror = %+v, want the third revision, closed", mirror)
	}
	run.wantAlike()
	run.did(run.Reopen(t.Context(), run.reference.ID, byAnn("reopen-1")))
	run.drain()
	if last := run.provider.writes[len(run.provider.writes)-1]; len(run.provider.writes) != 2 || len(last.Titles) != 1 || len(last.Descriptions) != 1 || last.Closed == nil || *last.Closed {
		t.Errorf("writes = %+v, want a second one that only reopens", run.provider.writes)
	}
	run.wantPosted("Closed the Work Item.", "Reopened the Work Item.")
}

// Edits of both sides cross: each of the title and the description is on its
// own, one that was edited on one side alone stands whatever the times say, the
// last write wins over the other side's, and the text that lost is a revision
// (UI-Q5). At the end both sides say the same. The Issue holds alice's
// "Greet" and "Hello" from the second 0, and seconds from 3600 on are those of
// the test's clock.
func TestEditsOfBothSidesMeet(t *testing.T) {
	const first = "alice: Greet/Hello"
	for name, test := range map[string]struct {
		act  func(run *mirroringRun)
		want []string
	}{
		"the title there, then the description here": {func(run *mirroringRun) {
			event := run.onIssue("Welcome", "", 3590)
			run.replace("Greet", "Hello all", 3600)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Welcome/Hello all"}},
		"the description there, then the title here": {func(run *mirroringRun) {
			event := run.onIssue("", "Hello in Polish", 3590)
			run.replace("Welcome", "Hello", 3600)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Welcome/Hello", "alice: Welcome/Hello in Polish"}},
		"the title here, then the description there": {func(run *mirroringRun) {
			run.replace("Welcome", "Hello", 3600)
			run.deliver(run.onIssue("", "Hello in Polish", 3610))
			run.drain()
		}, []string{first, "Ann: Welcome/Hello", "alice: Welcome/Hello in Polish"}},
		"the description there, which the write of the title finds": {func(run *mirroringRun) {
			event := run.onIssue("", "Hello in Polish", 3598)
			run.replace("Welcome", "Hello", 3600)
			run.drain()
			run.deliver(event)
		}, []string{first, "Ann: Welcome/Hello", "unknown: Welcome/Hello in Polish", "alice: Welcome/Hello in Polish"}},
		"the title there, which the write of the description finds": {func(run *mirroringRun) {
			event := run.onIssue("Welcome", "", 3598)
			run.replace("Greet", "Hello all", 3600)
			run.drain()
			run.deliver(event)
		}, []string{first, "Ann: Greet/Hello all", "unknown: Welcome/Hello all", "alice: Welcome/Hello all"}},
		"the description there while the title is written, in the same second": {func(run *mirroringRun) {
			run.replace("Welcome", "Hello", 3600)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3600) }
			run.drain()
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Welcome/Hello", "unknown: Welcome/Hello in Polish", "alice: Welcome/Hello in Polish"}},
		"an earlier edit of the same text": {func(run *mirroringRun) {
			event := run.onIssue("", "Hello in Polish", 3590)
			run.replace("Greet", "Hello all", 3600)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish", "Ann: Greet/Hello all"}},
		"an earlier edit of the same text, which the write finds": {func(run *mirroringRun) {
			event := run.onIssue("", "Hello in Polish", 3590)
			run.replace("Greet", "Hello all", 3600)
			run.drain()
			run.deliver(event)
		}, []string{first, "Ann: Greet/Hello all", "unknown: Greet/Hello in Polish", "Ann: Greet/Hello all"}},
		"a later edit of the same text": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.deliver(run.onIssue("", "Hello in Polish", 3610))
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}},
		"later edits of both texts": {func(run *mirroringRun) {
			run.replace("Greet all", "Hello all", 3600)
			run.deliver(run.onIssue("Welcome", "Hello in Polish", 3610))
			run.drain()
		}, []string{first, "Ann: Greet all/Hello all", "alice: Welcome/Hello in Polish"}},
		"earlier edits of both texts": {func(run *mirroringRun) {
			event := run.onIssue("Welcome", "Hello in Polish", 3590)
			run.replace("Greet all", "Hello all", 3600)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet all/Hello all", "alice: Welcome/Hello all", "Ann: Greet all/Hello all", "alice: Greet all/Hello in Polish", "Ann: Greet all/Hello all"}},
		"the same text on both sides": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.deliver(run.onIssue("", "Hello all", 3610))
			run.drain()
		}, []string{first, "Ann: Greet/Hello all"}},
		// The time of the last change of the Issue is all that tells when an edit
		// was made that no webhook told yet. A label moves it, so the older edit
		// wins, which is accepted (UI-Q42). Both texts are revisions.
		"an earlier edit of the same text and then a label": {func(run *mirroringRun) {
			event := run.onIssue("", "Hello in Polish", 3590)
			run.replace("Greet", "Hello all", 3600)
			run.onIssue("", "", 3605)
			run.drain()
			run.deliver(event)
		}, []string{first, "Ann: Greet/Hello all", "unknown: Greet/Hello in Polish", "alice: Greet/Hello in Polish"}},
		// Omnigrex's write came last on the Issue, and what it replaced there is
		// known from the webhook alone.
		"an edit that a write replaced unseen": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.now = run.now.Add(5 * time.Second)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3604) }
			run.drain()
			run.deliver(event)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish", "Ann: Greet/Hello all"}},
		// The same, but Ann's text is that of alice's revision too, which she wrote
		// for the title alone.
		"an edit that a write replaced unseen after a rename": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.deliver(run.onIssue("Welcome", "", 3601))
			run.now = run.now.Add(5 * time.Second)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3604) }
			run.drain()
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Welcome/Hello all", "alice: Welcome/Hello in Polish", "Ann: Welcome/Hello all"}},
		"an edit that a Workflow's description replaced unseen": {func(run *mirroringRun) {
			run.describe("Hello from a Workflow", "planned", 3600)
			run.now = run.now.Add(5 * time.Second)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3604) }
			run.drain()
			run.deliver(event)
			run.drain()
		}, []string{first, "Omnigrex: Greet/Hello from a Workflow", "alice: Greet/Hello in Polish", "Omnigrex: Greet/Hello from a Workflow"}},
		// The write of the title moves the time of the Issue, and not that of the
		// description, which it left alone.
		"an earlier edit, which the write of the other text finds": {func(run *mirroringRun) {
			event := run.onIssue("", "Hello in Polish", 3500)
			run.replace("Welcome", "Hello all", 3600)
			run.now = run.now.Add(2 * time.Second)
			run.drain()
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Welcome/Hello all", "unknown: Welcome/Hello in Polish", "Ann: Welcome/Hello all"}},
		// Accepted (UI-Q42): the response to Omnigrex's write is lost, alice puts
		// the earlier text back, and her webhook comes after the retry.
		"an undone write whose response was lost": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.provider.fail = func(what string) error {
				if what == "written" {
					return errOutage
				}
				return nil
			}
			run.drain()
			event := run.onIssue("", "Hello", 3605)
			run.provider.fail = nil
			run.now = run.now.Add(time.Hour)
			run.drain()
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all"}},
		// Omnigrex's clock is ahead, so Ann's text seems to be younger than
		// alice's, but it was on the Issue already when she edited it.
		"a later edit by the clock that is behind": {func(run *mirroringRun) {
			run.provider.now = func() time.Time { return conversationStart.Add(3600 * time.Second) }
			run.replace("Greet", "Hello all", 3605)
			run.drain()
			run.deliver(run.onIssue("", "Hello in Polish", 3602))
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}},
		"an edit between those of the two texts here": {func(run *mirroringRun) {
			run.replace("Greet all", "Hello", 3600)
			event := run.onIssue("Welcome", "", 3610)
			run.replace("Greet all", "Hello all", 3620)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet all/Hello", "Ann: Greet all/Hello all", "alice: Welcome/Hello all"}},
		// Ann's text replaced one of alice's that Omnigrex learned of only then. She
		// puts that back while Ann's next one waits, which is an edit, since
		// Omnigrex never wrote it there.
		"an edit that a write replaced unseen, put back while the next one waits": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.now = run.now.Add(5 * time.Second)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3604) }
			run.drain()
			run.deliver(event)
			run.replace("Greet", "Hello again", 3610)
			run.deliver(run.onIssue("", "Hello in Polish", 3620))
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish", "Ann: Greet/Hello all", "Ann: Greet/Hello again", "alice: Greet/Hello in Polish"}},
		"a late edit, put back while a text from here waits": {func(run *mirroringRun) {
			run.deliver(run.onIssue("", "X", 3))
			late := run.onIssue("", "Y", 4)
			run.deliver(run.onIssue("", "Z", 6))
			run.deliver(late)
			run.replace("Greet", "Hello all", 10)
			run.deliver(run.onIssue("", "Y", 20))
			run.drain()
		}, []string{first, "alice: Greet/X", "alice: Greet/Z", "alice: Greet/Y", "alice: Greet/Z", "Ann: Greet/Hello all", "alice: Greet/Y"}},
		"an edit there in the second of one here": {func(run *mirroringRun) {
			run.now = conversationStart.Add(3600*time.Second + 700*time.Millisecond)
			run.did(run.ReplaceTexts(run.t.Context(), run.reference.ID, new("Greet"), new("Hello all"), run.anew()))
			run.deliver(run.onIssue("", "Hello in Polish", 3600))
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}},
		"an edit that a write replaced unseen, told while the next one waits": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.now = run.now.Add(5 * time.Second)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3604) }
			run.drain()
			run.replace("Greet", "Hello again", 3610)
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "Ann: Greet/Hello again", "alice: Greet/Hello in Polish", "Ann: Greet/Hello again"}},
		// What crosses a write is no failed try, so nothing waits for a retry.
		"an undone write whose webhook overtakes the response": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.provider.answered = func() { run.deliver(run.onIssue("", "Hello", 3601)) }
			run.drain()
		}, []string{first, "Ann: Greet/Hello all"}},
		"an edit here during a look at the Issue that lacks nothing": {func(run *mirroringRun) {
			run.alter(func(item *repository.WorkItem) { item.Mirror.Changes++ })
			run.provider.answered = func() { run.replace("Greet", "Hello all", 3600) }
			run.drain()
		}, []string{first, "Ann: Greet/Hello all"}},
		"an edit whose webhook overtakes the response of a write": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.provider.answered = func() { run.deliver(run.onIssue("", "Hello in Polish", 3601)) }
			if tries := run.drain(); tries != 2 || run.provider.applied != 1 {
				run.t.Errorf("tries = %d, of which %d changed the Issue, want one that did and one that looked again", tries, run.provider.applied)
			}
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}},
		"an edit in the second of the write, before it": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			var event integration.IssueTexts
			run.provider.between = func() { event = run.onIssue("", "Hello in Polish", 3600) }
			run.drain()
			run.deliver(event)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}},
		"an edit in the second of the write, after it": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.drain()
			run.deliver(run.onIssue("", "Hello in Polish", 3600))
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}},
		"two edits there whose webhooks change places": {func(run *mirroringRun) {
			before, after := run.onIssue("Welcome", "", 3590), run.onIssue("", "Hello in Polish", 3595)
			run.deliver(after)
			run.deliver(before)
			run.drain()
		}, []string{first, "alice: Greet/Hello in Polish", "alice: Welcome/Hello in Polish"}},
		"an undone edit whose webhooks change places while another text waits": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			before, after := run.onIssue("", "Hello in Polish", 3610), run.onIssue("", "Hello", 3611)
			run.deliver(after)
			run.deliver(before)
			run.now = run.now.Add(time.Minute)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "alice: Greet/Hello in Polish", "Ann: Greet/Hello all"}},
		"a text that was changed back before it was written": {func(run *mirroringRun) {
			run.replace("Greet", "Hello all", 3600)
			run.provider.fail = func(what string) error {
				if what == "written" {
					return errOutage
				}
				return nil
			}
			run.drain()
			run.provider.fail = nil
			run.replace("Greet", "Hello", 7200)
			run.drain()
		}, []string{first, "Ann: Greet/Hello all", "Ann: Greet/Hello"}},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, true)
			test.act(run)
			run.wantRevisions(test.want...)
			run.wantAlike()
		})
	}
}

// Reading the Issue again, once something else than its texts changed it, adds
// no revision, and an edit from before that time that comes late stays as a
// revision and does not replace what was read (UI-Q5).
func TestReadingTheSameTextsAgainAddsNoRevision(t *testing.T) {
	run := mirroringOf(t, true)
	late := run.onIssue("", "Hello in Polish", 1)
	run.onIssue("Greet", "Hello", 2)
	run.onIssue("", "", 3)
	issue := run.provider.issue
	run.deliver(integration.IssueTexts{Title: &issue.title, Description: &issue.description, Author: unknownPerson, Updated: issue.updated})
	run.wantRevisions("alice: Greet/Hello")
	for range 2 {
		run.deliver(late)
		run.wantRevisions("alice: Greet/Hello", "alice: Greet/Hello in Polish", "alice: Greet/Hello")
	}
}

// GitHub returns a description without the newline at its end, which is no edit.
func TestANewlineAtTheEndIsNoEdit(t *testing.T) {
	run := mirroringOf(t, true)
	run.replace("Greet", "Hello all\n", 10)
	run.drain()
	run.deliver(run.onIssue("", "Hello all", 20))
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet/Hello all\n")
}

// A secret that a person wrote on the Issue is recognized there, so an edit in
// Omnigrex replaces it with a text without secrets, and then nothing is left to
// do (UI-Q43).
func TestASecretOnTheIssueIsReplaced(t *testing.T) {
	run := mirroringOf(t, true)
	run.deliver(run.onIssue("", "Use "+mirroredSecret, 10))
	run.drain()
	run.replace("Greet", "Use "+mirroredSecret+" now", 3600)
	if tries := run.drain(); tries != 1 || run.provider.issue.description != "Use [REDACTED] now" || len(run.failures()) != 0 {
		t.Errorf("after %d tries the Issue is %+v with %+v, want it written at once", tries, run.provider.issue, run.failures())
	}
}

// A write that the Code Host accepts and does not apply is a failed try: it is
// retried with growing pauses, given up, and shows, and the next change is
// written again (UI-Q41, Q42).
func TestAWriteThatBringsNothingForwardIsGivenUp(t *testing.T) {
	for name, change := range map[string]func(run *mirroringRun){
		"a text":  func(run *mirroringRun) { run.replace("Greet", "Hello all", 3600) },
		"a state": func(run *mirroringRun) { run.did(run.Close(t.Context(), run.reference.ID, byAnn("close-1"))) },
	} {
		run := mirroringOf(t, true)
		run.provider.ignores = true
		change(run)
		run.wantPosted()
		run.drain()
		for tries := 1; tries < maxEffectTries; tries++ {
			if writes := len(run.provider.writes); writes != tries || len(run.failures()) != 0 {
				t.Fatalf("%s: writes = %d with %+v, want %d and a pause", name, writes, run.failures(), tries)
			}
			run.now = run.now.Add(firstEffectRetry << (tries - 1))
			run.drain()
		}
		run.now = run.now.Add(24 * time.Hour)
		run.drain()
		if failures := run.failures(); len(run.provider.writes) != maxEffectTries || len(failures) != 1 || failures[0].Failure != errNothingWritten.Error() {
			t.Errorf("%s: %d writes and the failures %+v, want %d and the last one given up", name, len(run.provider.writes), failures, maxEffectTries)
		}
		run.provider.ignores = false
		run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet"), new("Hello again"), run.anew()))
		run.drain()
		run.wantAlike()
		if item := run.item(); len(run.failures()) != 0 || item.Mirror.StateWaits || run.provider.closed != item.Closed {
			t.Errorf("%s: failures = %+v and closed on the Issue %t, want the next change written", name, run.failures(), run.provider.closed)
		}
	}
}

// People's operations are refused with a reason where the Work Item does not
// admit them, and then change nothing (M8 plan section 2.3).
func TestRefusedOperationsChangeNothing(t *testing.T) {
	long := strings.Repeat("ż", MaxTitle)
	for name, test := range map[string]struct {
		linked bool
		act    func(run *mirroringRun) (ActionResult, error)
		reason string
	}{
		"an empty title": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.ReplaceTexts(t.Context(), "work-item-1", new(" "), new(""), byAnn("1"))
		}, "a title has 1 to 256"},
		"a title of two lines": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.ReplaceTexts(t.Context(), "work-item-1", new("a\nb"), new(""), byAnn("1"))
		}, "on one line"},
		"a title that is long": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.ReplaceTexts(t.Context(), "work-item-1", new(long+"ż"), new(""), byAnn("1"))
		}, "a title has 1 to 256"},
		"a title of own marks": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.ReplaceTexts(t.Context(), "work-item-1", new(ownMark), new(""), byAnn("1"))
		}, "nothing of the title is left"},
		"a link of a closed one": {false, func(run *mirroringRun) (ActionResult, error) {
			run.alter(func(item *repository.WorkItem) { item.Closed = true })
			return run.LinkIssue(t.Context(), "work-item-1", 9, byAnn("1"))
		}, "W-1 is closed; reopen it first"},
		"a description too long": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.ReplaceTexts(t.Context(), "work-item-1", new(long), new(strings.Repeat("ż", MaxDescription/2+1)), byAnn("1"))
		}, "at most 60000 bytes"},
		"reopening an open one": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.Reopen(t.Context(), "work-item-1", byAnn("1"))
		}, "W-1 is not closed"},
		"an Issue beside another": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.CreateIssue(t.Context(), "work-item-1", byAnn("1"))
		}, "W-1 is linked to Issue #7 already"},
		"a link beside another": {true, func(run *mirroringRun) (ActionResult, error) {
			return run.LinkIssue(t.Context(), "work-item-1", 9, byAnn("1"))
		}, "W-1 is linked to Issue #7 already"},
		"a link that cannot be": {false, func(run *mirroringRun) (ActionResult, error) {
			run.provider.fail = func(string) error { return fmt.Errorf("read it: %w", integration.Unlinkable("Issue #9 is closed")) }
			return run.LinkIssue(t.Context(), "work-item-1", 9, byAnn("1"))
		}, "Issue #9 is closed."},
		"a link where Omnigrex is not installed": {false, func(run *mirroringRun) (ActionResult, error) {
			run.listing().found.Repositories = []repository.CodeRepository{other}
			run.must(run.FindRepositories(t.Context()))
			run.provider.fail = func(string) error { return errOutage }
			return run.LinkIssue(t.Context(), "work-item-1", 9, byAnn("1"))
		}, "Omnigrex is not installed on fake/home."},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, test.linked)
			before := run.item()
			run.altered = func() { before = run.item() }
			if result, err := test.act(run); err != nil || result.Accepted || !strings.Contains(result.Reason, test.reason) {
				t.Errorf("result = %+v, %v, want a refusal because %q", result, err, test.reason)
			}
			entries, err := run.config.Repositories.Conversation.List(t.Context(), "work-item-1")
			if after := run.item(); err != nil || len(entries) != 0 || after.Revision != before.Revision {
				t.Errorf("Work Item = %+v with the entries %+v, %v, want it unchanged", after, entries, err)
			}
		})
	}
	run := mirroringOf(t, true)
	run.did(run.ReplaceTexts(t.Context(), "work-item-1", new(long), new(strings.Repeat("x", MaxDescription)), run.anew()))
	revision := run.item().Revision
	run.did(run.ReplaceTexts(t.Context(), "work-item-1", new(long), new(strings.Repeat("x", MaxDescription)), run.anew()))
	if again := run.item(); again.Revision != revision {
		t.Errorf("the same texts again made the revision %d of %d, want no change", again.Revision, revision)
	}
	tooLong := strings.Repeat("x", MaxDescription+1)
	run.deliver(run.onIssue("", tooLong, 7200))
	run.did(run.ReplaceTexts(t.Context(), "work-item-1", new("Welcome"), new(tooLong), run.anew()))
	if texts := run.item().Texts; texts[len(texts)-1].Title != "Welcome" {
		t.Errorf("a new title beside a long description from the Issue = %.40q, want it taken", texts[len(texts)-1].Title)
	}
}

// An edit without a title or without a description keeps the one that the Work Item
// has now, and one without both is no edit (UI-Q5).
func TestAnEditKeepsWhatItLeavesOut(t *testing.T) {
	run := mirroringOf(t, false)
	latest := func(when, title, description string) {
		t.Helper()
		texts := run.item().Texts
		if got := texts[len(texts)-1]; got.Title != title || got.Description != description {
			t.Errorf("%s the texts are %q and %q, want %q and %q", when, got.Title, got.Description, title, description)
		}
	}
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, nil, new("Hello all"), run.anew()))
	latest("after an edit of the description", "Greet", "Hello all")
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Welcome"), nil, run.anew()))
	latest("after an edit of the title", "Welcome", "Hello all")
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, nil, new(""), run.anew()))
	latest("after an edit that clears the description", "Welcome", "")
	if _, err := run.ReplaceTexts(t.Context(), run.reference.ID, nil, nil, run.anew()); !errors.Is(err, repository.ErrInvalid) {
		t.Errorf("an edit of nothing = %v, want ErrInvalid", err)
	}
}

// A repeated submission of an operation changes nothing and returns who acted
// first, also late, when somebody undid what it did or wrote something newer
// (UI-Q12). It tells the same person from another one of the same name.
func TestARepeatedOperationActsOnce(t *testing.T) {
	namesake := repository.Person{Kind: repository.PersonOmnigrexUser, Name: ann.Name, ExternalID: "ann.other@corp.example"}
	for name, test := range map[string]struct {
		linked bool
		act    func(run *mirroringRun, submission Submission) (ActionResult, error)
		// since is what happens before the repetition, if anything.
		since func(run *mirroringRun)
	}{
		"a closing": {true, func(run *mirroringRun, submission Submission) (ActionResult, error) {
			return run.Close(t.Context(), run.reference.ID, submission)
		}, func(run *mirroringRun) { run.did(run.Reopen(t.Context(), run.reference.ID, run.anew())) }},
		"a reopening": {true, func(run *mirroringRun, submission Submission) (ActionResult, error) {
			if !run.item().Closed {
				run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
			}
			return run.Reopen(t.Context(), run.reference.ID, submission)
		}, func(run *mirroringRun) { run.did(run.Close(t.Context(), run.reference.ID, run.anew())) }},
		"an edit": {true, func(run *mirroringRun, submission Submission) (ActionResult, error) {
			return run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet"), new("Hello from "+submission.By.ExternalID), submission)
		}, func(run *mirroringRun) {
			run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet"), new("Hello all"), run.anew()))
			run.deliver(run.onIssue("Welcome", "", 7200))
		}},
		"a new Issue": {false, func(run *mirroringRun, submission Submission) (ActionResult, error) {
			return run.CreateIssue(t.Context(), run.reference.ID, submission)
		}, nil},
		"a link": {false, func(run *mirroringRun, submission Submission) (ActionResult, error) {
			run.provider.existing.Issue = repository.LinkedIssue{ID: 70, Number: 7}
			return run.LinkIssue(t.Context(), run.reference.ID, 7, submission)
		}, nil},
	} {
		run := mirroringOf(t, test.linked)
		run.did(test.act(run, Submission{By: ann, Key: "key-1"}))
		if test.since != nil {
			test.since(run)
		}
		before := run.item()
		for repeated, by := range map[Repeated]repository.Person{RepeatedByYou: ann, RepeatedBySomebodyElse: namesake} {
			result, err := test.act(run, Submission{By: by, Key: "key-1"})
			if err != nil || result != (ActionResult{Accepted: true, By: ann, Repeated: repeated}) {
				t.Errorf("%s repeated by %s = %+v, %v, want what Ann did, repeated %s", name, by.ExternalID, result, err, repeated)
			}
		}
		if after := run.item(); after.Revision != before.Revision {
			t.Errorf("%s repeated changed %+v to %+v, want no change", name, before, after)
		}
	}
	run := mirroringOf(t, true)
	if _, err := run.Close(t.Context(), run.reference.ID, Submission{By: ann}); !errors.Is(err, repository.ErrInvalid) {
		t.Errorf("a closing without a key = %v, want ErrInvalid", err)
	}
}

// A Work Item gets one Issue: asking again is refused while the creation is
// tried, asks again once it was given up, and what an earlier try created is
// written up to date afterwards (UI-Q15, Q16).
func TestAnIssueIsCreatedOnce(t *testing.T) {
	run := mirroringOf(t, false)
	run.say("Before the Issue.")
	create := func(key string) (ActionResult, error) { return run.CreateIssue(t.Context(), "work-item-1", byAnn(key)) }
	run.did(create("create-1"))
	asked := run.now
	for name, act := range map[string]func() (ActionResult, error){
		"creating": func() (ActionResult, error) { return create("create-2") },
		"linking":  func() (ActionResult, error) { return run.LinkIssue(t.Context(), "work-item-1", 9, byAnn("link-1")) },
	} {
		if result, err := act(); err != nil || result.Accepted || !strings.Contains(result.Reason, "is being created already") {
			t.Errorf("%s while the Issue is created = %+v, %v, want a refusal", name, result, err)
		}
	}
	run.provider.fail = func(string) error { return errGone }
	run.drain()
	if failures := run.failures(); len(failures) != 1 || failures[0].Lane != repository.MirrorIssue {
		t.Fatalf("failures = %+v, want the creation", failures)
	}

	run.provider.fail = nil
	run.now = run.now.Add(time.Hour)
	run.did(create("create-3"))
	run.did(run.ReplaceTexts(t.Context(), "work-item-1", new("Greet"), new("Hello all"), run.anew()))
	run.provider.issue = linkedIssue{"Greet", "Hello", asked}
	run.drain()
	if created := run.provider.created; len(created) != 2 || !created[1].Asked.Equal(asked) {
		t.Errorf("creations = %+v, want two, which both look since %s", created, asked)
	}
	if writes := run.provider.writes; len(writes) != 1 || writes[0].Takeover {
		t.Errorf("writes = %+v, want one of the current description", writes)
	}
	run.wantAlike()
	item := run.item()
	if item.Issue.Number != 7 || len(run.failures()) != 0 {
		t.Errorf("Work Item = %+v, want it linked and up to date without a failure", item)
	}
	run.wantPosted("Asked for a Linked Issue.")
}

// An Issue that another Work Item was linked to while it was created is given up
// at once.
func TestAnIssueThatBelongsToAnotherWorkItemIsGivenUp(t *testing.T) {
	run := mirroringOf(t, false)
	taken := newWorkItem(integration.WorkItemReference{ID: "work-item-2", Repository: run.reference.Repository, Issue: repository.LinkedIssue{ID: 70, Number: 7}},
		repository.TextRevision{Title: "Taken", Author: conversationAuthor, At: conversationStart, Updated: conversationStart})
	if _, err := run.config.Repositories.WorkItems.Create(t.Context(), taken); err != nil {
		t.Fatal(err)
	}
	run.did(run.CreateIssue(t.Context(), run.reference.ID, byAnn("create-1")))
	if tries := run.drain(); tries != 1 {
		t.Errorf("tries = %d, want one", tries)
	}
	if failures := run.failures(); len(failures) != 1 || !strings.Contains(failures[0].Failure, "the created Issue #7 belongs to another Work Item") {
		t.Errorf("failures = %+v, want the Issue that belongs to another Work Item", failures)
	}
}

// The Issue of a Work Item that somebody started shows its state (Q19), so
// linking one, or creating it, requests the projection.
func TestANewLinkedIssueGetsTheProjection(t *testing.T) {
	for name, link := range map[string]func(run *mirroringRun) (ActionResult, error){
		"linked": func(run *mirroringRun) (ActionResult, error) {
			run.provider.existing = integration.ExistingIssue{Issue: repository.LinkedIssue{ID: 70, Number: 7}}
			return run.LinkIssue(t.Context(), run.reference.ID, 7, byAnn("link-1"))
		},
		"created": func(run *mirroringRun) (ActionResult, error) {
			return run.CreateIssue(t.Context(), run.reference.ID, byAnn("create-1"))
		},
	} {
		for started, want := range map[bool]int{true: 1, false: 0} {
			run := mirroringOf(t, false)
			if started {
				run.start()
			}
			before := run.item().Projection.Requested
			run.did(link(run))
			run.drain()
			if got := int(run.item().Projection.Requested - before); got != want {
				t.Errorf("%s, started %t: requested projections = %d, want %d", name, started, got, want)
			}
		}
	}
}

// The response to a creation is lost, and alice edits the new Issue before the
// next try finds it. Her text is a revision, and Omnigrex's own, which the Issue
// held first, does not replace it (UI-Q5).
func TestAnEditOfANewIssueStands(t *testing.T) {
	run := mirroringOf(t, false)
	run.did(run.CreateIssue(t.Context(), run.reference.ID, byAnn("create-1")))
	run.provider.issue = linkedIssue{"Greet", "Hello", run.now}
	run.onIssue("", "Hello in Polish", 3605)
	run.drain()
	run.wantRevisions("Ann: Greet/Hello", "unknown: Greet/Hello in Polish")
	run.wantAlike()
	if slices.ContainsFunc(run.provider.writes, func(write integration.IssueWrite) bool { return write.Takeover }) || run.provider.applied != 0 {
		t.Errorf("writes = %+v, want none that replaces a text", run.provider.writes)
	}
}

// A write tells the state of the Issue only when it was about it: alice closes
// the Issue, and Ann's title is written before her webhook comes. Omnigrex does
// not reopen the Issue, and the webhook closes the Work Item (UI-Q41).
func TestAWriteOfATextTellsNoState(t *testing.T) {
	run := mirroringOf(t, true)
	run.provider.closed = true
	run.replace("Welcome", "Hello", 3600)
	run.drain()
	if item := run.item(); !run.provider.closed || item.Closed {
		t.Errorf("the Issue is closed: %t, and the Work Item: %t, want the Issue alone", run.provider.closed, item.Closed)
	}
	if _, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: "closed", Actor: conversationAuthor, Delivery: "delivery-1"}); err != nil {
		t.Fatal(err)
	}
	run.drain()
	if item := run.item(); !run.provider.closed || !item.Closed || item.Mirror.StateWaits {
		t.Errorf("the Issue is closed: %t, and the Work Item: %t, want both", run.provider.closed, item.Closed)
	}
}

// Ann reopens the Work Item before the response to the closing of the Issue.
func TestAReopeningDuringAClosingIsWritten(t *testing.T) {
	run := mirroringOf(t, true)
	run.did(run.Close(t.Context(), run.reference.ID, byAnn("close-1")))
	run.provider.answered = func() { run.did(run.Reopen(t.Context(), run.reference.ID, byAnn("reopen-1"))) }
	run.drain()
	if item := run.item(); run.provider.closed || item.Closed || item.Mirror.StateWaits {
		t.Errorf("the Issue is closed: %t, and the Work Item: %t, want both open", run.provider.closed, item.Closed)
	}
}

// Linking an existing Issue takes its comments over, except those that
// Omnigrex mirrored for the same Work Item, and hands it the title and
// description, whatever the Issue held (UI-Q16).
func TestAnExistingIssueIsTakenOver(t *testing.T) {
	run := mirroringOf(t, false)
	run.say("Before the link.")
	own := integration.Comment{Entry: writtenComment(2, "Mirrored."), Origin: "work-item-1"}
	run.provider.existing = integration.ExistingIssue{
		Issue: repository.LinkedIssue{ID: 90, Number: 9}, Comments: []integration.Comment{{Entry: writtenComment(1, "An old comment.")}, own},
	}
	run.provider.issue = linkedIssue{"An old title", "An old text", conversationStart}
	run.did(run.LinkIssue(t.Context(), "work-item-1", 9, byAnn("link-1")))
	// Until Omnigrex wrote its texts there, an edit concerns the old ones.
	run.reference.Issue = run.provider.existing.Issue
	run.deliver(run.onIssue("Old title", "Old text", 7200))
	run.wantRevisions("Ann: Greet/Hello")
	run.drain()
	if writes := run.provider.writes; len(writes) != 1 || !writes[0].Takeover {
		t.Errorf("writes = %+v, want one that takes the Issue over", writes)
	}
	entries, err := run.config.Repositories.Conversation.List(t.Context(), "work-item-1")
	run.must(err)
	var texts []string
	for _, entry := range entries {
		texts = append(texts, entry.Text)
	}
	if want := []string{"Before the link.", "An old comment.", "Linked Issue #9."}; !slices.Equal(texts, want) || !entries[1].Backfilled {
		t.Errorf("entries = %+v, want %q", entries, want)
	}
	run.wantAlike()
}

// requestedRounds stands in for the collaboration: it validates a round.
type requestedRounds struct{ repository.Collaboration }

func (requestedRounds) Request(_ context.Context, _ execution.AuthorityFence, _, _, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	round := collaboration.Round{Introduction: introduction, Questions: questions}
	return round, preflight(round)
}

// A question round is mirrored after its Turn may have ended, so a round that
// shows a credential of the Turn is refused, and the text of a message is
// recorded without them (UI-Q43).
func TestACredentialOfTheTurnIsNeverMirrored(t *testing.T) {
	run := mirroringOf(t, true)
	secrets := &turnSecrets{}
	secrets.keep("turn-token")
	ports := turnPorts{coordinator: run.Coordinator, turn: Turn{WorkItem: run.reference.ID, Profile: "developer"}, secrets: secrets}
	run.must(ports.RecordMessage(t.Context(), "message-1", "Use turn-token.", 0))
	run.drain()
	run.wantPosted("Use [REDACTED].")

	recovery := recoveryPorts{coordinator: run.Coordinator, turn: ports.turn}
	run.must(recovery.RecordMessage(t.Context(), "message-2", "Not "+mirroredSecret+".", 0))
	entries, err := ports.Conversation(t.Context())
	run.must(err)
	if len(entries) != 2 || entries[1].Text != "Not [REDACTED]." {
		t.Errorf("the conversation = %+v, want the recovered message without the deployment's credential", entries)
	}

	run.config.Repositories.Collaboration = requestedRounds{}
	accept := func(collaboration.Round) error { return nil }
	for name, test := range map[string]struct {
		introduction string
		question     collaboration.Question
		refused      bool
		index        int
	}{
		"the introduction":    {"About turn-token.", collaboration.Question{ID: "Q2", Body: "Keep it?"}, true, 0},
		"a question":          {"About it.", collaboration.Question{ID: "Q2", Body: "Keep turn-token?"}, true, 2},
		"a question's ID":     {"About it.", collaboration.Question{ID: "turn-token", Body: "Keep it?"}, true, 2},
		"a replaced ID":       {"About it.", collaboration.Question{ID: "Q2", Body: "Keep it?", Replaces: "turn-token"}, true, 2},
		"an option's label":   {"About it.", collaboration.Question{ID: "Q2", Body: "Keep it?", Options: []collaboration.Option{{ID: "a", Label: "A"}, {ID: "keep", Label: "Keep turn-token"}}}, true, 2},
		"an option's ID":      {"About it.", collaboration.Question{ID: "Q2", Body: "Keep it?", Options: []collaboration.Option{{ID: "a", Label: "A"}, {ID: "turn-token", Label: "Keep it"}}}, true, 2},
		"nothing of the kind": {"About it.", collaboration.Question{ID: "Q2", Body: "Keep it?", Options: []collaboration.Option{{ID: "a", Label: "A"}, {ID: "keep", Label: "Keep it"}}}, false, 0},
	} {
		_, err := ports.RequestClarification(t.Context(), "round-1", test.introduction, []collaboration.Question{{ID: "Q1", Body: "Which one?"}, test.question}, accept)
		var rejection *collaboration.RequestValidationError
		if errors.As(err, &rejection) != test.refused || test.refused && *rejection != (collaboration.RequestValidationError{Code: collaboration.QuestionShowsCredential, QuestionIndex: test.index}) {
			t.Errorf("a round with a credential in %s = %v, want it refused: %t, at %d", name, err, test.refused, test.index)
		}
	}
}

// A submission that an equal one overtakes is a repeat of it, also when it would
// be refused by now: Ann linked the Issue, and it was closed since (UI-Q12).
func TestAnOvertakenSubmissionIsARepeat(t *testing.T) {
	run := mirroringOf(t, false)
	run.provider.existing.Issue = repository.LinkedIssue{ID: 70, Number: 7}
	first := run.anew()
	run.provider.fail = func(string) error {
		run.provider.fail = nil
		run.did(run.LinkIssue(t.Context(), run.reference.ID, 7, first))
		return errors.New("the Issue #7 is closed")
	}
	second := first
	second.By = repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Carl", ExternalID: "carl"}
	if result, err := run.LinkIssue(t.Context(), run.reference.ID, 7, second); err != nil || result != (ActionResult{Accepted: true, By: ann, Repeated: RepeatedBySomebodyElse}) {
		t.Errorf("the overtaken submission = %+v, %v, want it accepted as Ann's", result, err)
	}
}

// stateReads are the reads of an Issue that is open or closed.
type stateReads struct {
	integration.Reads
	open bool
}

func (reads stateReads) Open(context.Context) (bool, error) { return reads.open, nil }

func (stateReads) DefaultBranchCommit(context.Context) (string, error) { return "c0", nil }

func (provider *mirroringProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	read := stateReads{open: !provider.closed}
	provider.run(&provider.reading)
	return read, nil
}

// A late webhook of a reopening is handled while Ann closes the Work Item, and
// the Issue takes that over before the state that was read is compared. The older
// state undoes nothing, since the Work Item is read before its Issue.
func TestAStateReadBeforeAClosingDoesNotUndoIt(t *testing.T) {
	run := mirroringOf(t, true)
	run.provider.reading = func() {
		run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
		run.drain()
	}
	_, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: "reopened", Actor: conversationAuthor, Delivery: "late"})
	run.must(err)
	run.drain()
	if item := run.item(); !item.Closed || !run.provider.closed || run.provider.reading != nil {
		t.Errorf("the Work Item is closed: %t, and the Issue: %t, want Ann's closing on both", item.Closed, run.provider.closed)
	}
}

// A reopening on the Issue, or a closing, that Omnigrex hears of before the
// response to its own opposite write leaves both sides alike: the older response
// does not decide, and Omnigrex's own act stands (UI-Q41).
func TestAStateThatOvertakesAResponseLeavesBothSidesAlike(t *testing.T) {
	for _, closing := range []bool{true, false} {
		run := mirroringOf(t, true)
		run.did(run.Close(t.Context(), run.reference.ID, byAnn("close-1")))
		actions := []string{"closed", "reopened"}
		if !closing {
			run.drain()
			run.did(run.Reopen(t.Context(), run.reference.ID, byAnn("reopen-1")))
			slices.Reverse(actions)
		}
		run.provider.answered = func() {
			run.provider.closed = !closing
			for _, action := range actions {
				_, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: action, Actor: conversationAuthor, Delivery: action + "-webhook"})
				run.must(err)
			}
		}
		run.drain()
		if item := run.item(); item.Closed != closing || run.provider.closed != closing || item.Mirror.StateWaits {
			t.Errorf("the Work Item is closed: %t, and the Issue: %t, want Omnigrex's act on both: %t", item.Closed, run.provider.closed, closing)
		}
	}
}

// An act in Omnigrex stands only until Omnigrex sees it on the Issue (decision
// 0106). Ann reopens a closed Work Item, and Omnigrex hears of its own write
// before the response to it. The opposite act of alice on the Issue after that is
// one of its own, which stands, and so does it the other way round.
func TestAnActAfterTheSeenOneOfOmnigrexStands(t *testing.T) {
	for _, reopening := range []bool{true, false} {
		run := mirroringOf(t, true)
		last, seen, opposite := run.Close, "closed", "reopened"
		if reopening {
			run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
			run.drain()
			last, seen, opposite = run.Reopen, opposite, seen
		}
		hear := func(action string, actor repository.Person) {
			_, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: action, Actor: actor, Delivery: action + "-webhook"})
			run.must(err)
		}
		run.did(last(t.Context(), run.reference.ID, run.anew()))
		run.provider.answered = func() { hear(seen, repository.OmnigrexPerson) }
		for range 10 {
			if run.provider.answered != nil {
				_, err := run.Mirror(t.Context())
				run.must(err)
			}
		}
		if run.provider.answered != nil || run.provider.closed == reopening {
			t.Fatalf("the Issue is closed: %t, want Omnigrex's act written and heard of", run.provider.closed)
		}
		run.provider.closed = reopening
		hear(opposite, conversationAuthor)
		run.drain()
		if item := run.item(); item.Closed != reopening || run.provider.closed != reopening || item.Mirror.StateWaits {
			t.Errorf("the Work Item is closed: %t, and the Issue: %t, want alice's later act on both: %t", item.Closed, run.provider.closed, reopening)
		}
	}
}

// A Work Item that nobody started runs no Workflow, so it subscribes nothing.
func TestAWorkItemThatNobodyStartedSubscribesNothing(t *testing.T) {
	run := mirroringOf(t, true)
	if subscribes, err := run.Subscribes(t.Context(), run.reference.ID, definition.TriggerAction, "polish"); err != nil || subscribes {
		t.Errorf("Subscribes() = %t, %v, want no subscription", subscribes, err)
	}
	if subscriptions, err := run.Subscriptions(t.Context(), run.reference.ID, definition.TriggerAction); err != nil || len(subscriptions) != 0 {
		t.Errorf("Subscriptions() = %+v, %v, want none", subscriptions, err)
	}
}

// Closing and reopening one side does it to the other. The webhook of
// Omnigrex's own write is no human action, and neither is one that tells a
// state which a waiting write is about to change (UI-Q41).
func TestTheStatesOfBothSidesMeet(t *testing.T) {
	const closed, reopened = "closed", "reopened"
	for name, test := range map[string]struct {
		// inOmnigrex closes the Work Item there first, and written tells that
		// the Issue took it over.
		inOmnigrex, written bool
		// webhooks are what alice did on the Issue, which is open now or not.
		webhooks []string
		open     bool
		// wantClosed and wantWrites tell where both sides end.
		wantClosed bool
		wantWrites int
		entries    []string
	}{
		"closed on the Issue":                 {webhooks: []string{closed}, wantClosed: true, entries: []string{"alice: Closed the Linked Issue."}},
		"closed on the Issue, told twice":     {webhooks: []string{closed, closed}, wantClosed: true, entries: []string{"alice: Closed the Linked Issue."}},
		"Omnigrex's own write":                {inOmnigrex: true, written: true, webhooks: []string{closed}, wantClosed: true, wantWrites: 1, entries: []string{"Ann: Closed the Work Item."}},
		"closed on both sides at once":        {inOmnigrex: true, webhooks: []string{closed}, wantClosed: true, entries: []string{"Ann: Closed the Work Item."}},
		"a late reopening under a write":      {inOmnigrex: true, webhooks: []string{reopened}, open: true, wantClosed: true, wantWrites: 1, entries: []string{"Ann: Closed the Work Item."}},
		"reopened on the Issue after a write": {inOmnigrex: true, written: true, webhooks: []string{reopened}, open: true, wantWrites: 1, entries: []string{"Ann: Closed the Work Item.", "alice: Reopened the Linked Issue."}},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, true)
			if test.inOmnigrex {
				run.did(run.Close(t.Context(), run.reference.ID, byAnn("close-1")))
			}
			if test.written {
				run.drain()
			}
			run.provider.closed = !test.open
			for index, action := range test.webhooks {
				if _, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: action, Actor: conversationAuthor, Delivery: fmt.Sprintf("delivery-%d", index)}); err != nil {
					t.Fatal(err)
				}
			}
			run.drain()
			if item := run.item(); item.Closed != test.wantClosed || run.provider.closed != test.wantClosed || item.Mirror.StateWaits {
				t.Errorf("closed = %t and on the Issue %t, want %t", item.Closed, run.provider.closed, test.wantClosed)
			}
			// The Issue is looked at after every closing in Omnigrex, but written
			// only when it is not closed already.
			writes := slices.DeleteFunc(run.provider.writes, func(write integration.IssueWrite) bool { return write.Closed == nil })
			if len(writes) != test.wantWrites {
				t.Errorf("writes = %+v, want %d", writes, test.wantWrites)
			}
			entries, err := run.config.Repositories.Conversation.List(t.Context(), run.reference.ID)
			run.must(err)
			var got []string
			for _, entry := range entries {
				got = append(got, entry.Author.Name+": "+entry.Text)
			}
			if !slices.Equal(got, test.entries) {
				t.Errorf("entries = %q, want %q", got, test.entries)
			}
		})
	}
}

// An action of a Workflow writes the description as Omnigrex, once under its
// key: a try after it leaves what somebody wrote since, which stands as after any
// other revision. A text without anything to say changes nothing (UI-Q37, Q42).
func TestAWorkflowDescribesTheWorkItemOncePerAction(t *testing.T) {
	run := mirroringOf(t, true)
	run.describe("The plan.", "planned-1", 10)
	run.drain()
	run.wantAlike()
	if texts := run.provider.writes[0].Descriptions; !texts[len(texts)-1].Agent || texts[0].Agent {
		t.Errorf("written descriptions = %+v, want only the plan told as one that an agent wrote", texts)
	}
	run.deliver(run.onIssue("", "The plan, shorter.", 20))
	run.describe("The plan.", "planned-1", 30)
	run.describe(" \n", "planned-2", 40)
	run.describe("The plan, shorter.", "planned-3", 50)
	// The action that says the same as she does leaves the text hers.
	revisions := []string{"alice: Greet/Hello", "Omnigrex: Greet/The plan.", "alice: Greet/The plan, shorter.", "alice: Greet/The plan, shorter."}
	run.wantRevisions(revisions...)
	run.drain()
	run.wantAlike()
	if writes := run.provider.writes; len(writes) != 1 {
		t.Errorf("writes of the Issue = %+v, want none for a text that it shows already", writes[1:])
	}

	// Its acknowledgement was lost, so it runs again after somebody edited.
	run.replace("Greet", "Ann's plan.", 55)
	run.describe("The plan, shorter.", "planned-3", 56)
	revisions = append(revisions, "Ann: Greet/Ann's plan.")
	run.wantRevisions(revisions...)

	stored := run.config.Repositories.WorkItems
	run.config.Repositories.WorkItems = failingSave{stored}
	if err := run.Coordinator.describe(t.Context(), run.reference.ID, "The second plan.", "planned-4"); !errors.Is(err, errStore) {
		t.Errorf("describe() = %v, want the store's error, so that the action is tried again", err)
	}
	run.config.Repositories.WorkItems = stored
	run.describe("The second plan.", "planned-4", 60)
	run.drain()
	run.wantAlike()
	run.wantRevisions(append(revisions, "Omnigrex: Greet/The second plan.")...)
}

// An Issue shows what an agent wrote as the Code Host renders it. Whoever saves
// the Issue without changing that writes nothing, whichever of Omnigrex's texts
// it shows, so a newer one that waits is still written (UI-Q5; decision 0093).
func TestSavingAnAgentsTextIsNoEditOfIt(t *testing.T) {
	run := mirroringOf(t, true)
	run.describe("The plan of @alice.", "planned-1", 10)
	run.drain()
	run.deliver(run.onIssue("", "The plan of (at)alice.\n", 20))
	revisions := []string{"alice: Greet/Hello", "Omnigrex: Greet/The plan of @alice."}
	run.wantRevisions(revisions...)

	run.provider.fail = func(string) error { return errOutage }
	run.describe("The second plan of @alice.", "planned-2", 30)
	run.drain()
	run.deliver(run.onIssue("", "The plan of (at)alice.\n\n", 40))
	revisions = append(revisions, "Omnigrex: Greet/The second plan of @alice.")
	run.wantRevisions(revisions...)

	run.provider.fail = nil
	run.now = run.now.Add(time.Hour)
	run.drain()
	run.wantRevisions(revisions...)
	if shown := run.provider.issue.description; shown != "The second plan of (at)alice." || len(run.failures()) != 0 {
		t.Errorf("the Issue shows %q with the failures %+v, want the second plan", shown, run.failures())
	}
}

// Only the Turn request that runs an activation may still create a Work Item: a
// resume of the same activation runs a later one (V5 r2 E2).
func TestAnEarlierTurnRequestOfAnActivationIsNotAdmitted(t *testing.T) {
	item := repository.WorkItem{Attempts: []repository.Attempt{{Activations: []repository.Activation{{ID: "activation-1", State: repository.ActivationActive, TurnRequestID: "turn-2"}}}}}
	for request, admitted := range map[string]bool{"turn-1": false, "turn-2": true} {
		if err := (turnPorts{turn: Turn{Activation: "activation-1"}, requestID: request}).admits(item); (err == nil) != admitted {
			t.Errorf("admits() of the Turn request %s = %v, want it admitted: %t", request, err, admitted)
		}
	}
}

// The provider sizes an action with the members that it will run with (decision
// 0096).
func TestTheRequestsOfAnOutcomeHaveTheirOptions(t *testing.T) {
	requests := actionRequests(integration.WorkItemReference{}, []definition.Action{{Kind: "fake_deliver", Options: `{"channel":"production"}`}}, integration.ActionContext{})
	if len(requests) != 1 || requests[0].Options != `{"channel":"production"}` {
		t.Errorf("requests = %+v, want one with its options", requests)
	}
}

// A secret that quoting a summary changes would not be found in the description
// before it gets to the Issue, so the description leaves it out at once.
func TestAQuotedSecretStaysOutOfTheIssue(t *testing.T) {
	const secret = "s3@cret"
	run := mirroringOf(t, true)
	run.config.Redact = func(text string) string { return strings.ReplaceAll(text, secret, "[REDACTED]") }
	request := integration.ActionRequest{
		Key: "planned-1", Kind: definition.ActionWorkItemDescriptionUpdate, IncludeAgentOutput: true, Unredacted: true,
		Context: integration.ActionContext{AgentOutput: "The key is " + secret + "."},
	}
	run.must(run.runWorkItemAction(t.Context(), run.item(), request))
	request.Key, request.Context = "planned-2", integration.ActionContext{Output: "The key is " + secret + "."}
	run.must(run.runWorkItemAction(t.Context(), run.item(), request))
	run.wantRevisions("alice: Greet/Hello", "Omnigrex: Greet/The agent reported:\n\n> The key is [REDACTED].", "Omnigrex: Greet/The key is "+secret+".")
	run.drain()
	if shown := run.provider.issue.description; shown != "The key is [REDACTED]." {
		t.Errorf("the Issue shows %q, want no secret", shown)
	}
}

// Somebody who links an existing Issue to a created Work Item, whose own could
// not be created, decides where that Issue belongs: it is nested nowhere.
func TestALinkedIssueOfACreatedWorkItemIsNotNested(t *testing.T) {
	run := mirroringOf(t, false)
	source := run.item()
	source.Issue = repository.LinkedIssue{ID: 30, Number: 3}
	created, _, err := run.create(t.Context(), source, creation{key: "planned-1", title: "Plan: Greet", description: "The plan.", author: repository.OmnigrexPerson})
	run.must(err)
	run.reference = run.referenceOf(created)
	run.provider.fail = func(string) error { return errGone }
	run.drain()
	if failures := run.failures(); len(failures) != 1 {
		t.Fatalf("failures = %+v, want the creation of the Issue given up", failures)
	}

	run.provider.fail = nil
	run.provider.existing = integration.ExistingIssue{Issue: repository.LinkedIssue{ID: 70, Number: 7}}
	run.did(run.LinkIssue(t.Context(), run.reference.ID, 7, run.anew()))
	run.drain()
	if item := run.item(); item.Issue.Number != 7 || len(run.provider.nestings) != 0 {
		t.Errorf("the Issue is #%d, nested under %v, want #7, nested nowhere", item.Issue.Number, run.provider.nestings)
	}
}

// list_work_items leaves out a key in depends_on that names no Work Item, as the
// upgrade may leave one (UI-Q42).
func TestTheListLeavesOutADependencyWithoutAWorkItem(t *testing.T) {
	run := mirroringOf(t, false)
	source := run.item()
	for _, link := range []repository.StartedWorkItem{{Key: "S1"}, {Key: "S3", DependsOn: []string{"S2", "S1"}}} {
		item := repository.WorkItem{ID: "started-" + link.Key, Repository: source.Repository, Texts: source.Texts, Workflow: "slice"}
		link.Source, link.WorkItem, link.Workflow, link.Content = source.ID, item.ID, item.Workflow, strings.Repeat("a", 64)
		_, _, err := run.config.Repositories.WorkItems.CreateFrom(t.Context(), repository.Creation{
			Source: source.ID, Item: item, Link: &link, Limit: 5,
			Entry: func(int64) repository.Entry {
				return repository.Entry{Kind: repository.EntryMessage, Author: repository.OmnigrexPerson, At: conversationStart, Text: link.Key, Operation: link.Key}
			},
		})
		run.must(err)
	}
	listed, err := run.listStarted(t.Context(), source.ID)
	run.must(err)
	if len(listed) != 2 || !slices.Equal(listed[0].DependsOn, []string{listed[1].WorkItem}) {
		t.Errorf("listStarted() = %+v, want S3 to depend on S1 alone", listed)
	}
}

// The title of a created Work Item is that of its source after the prefix, cut
// to the length that every title has.
func TestTheTitleOfACreatedWorkItemIsCut(t *testing.T) {
	run := mirroringOf(t, false)
	source := run.item()
	source.Texts[0].Title = strings.Repeat("ż", MaxTitle)
	run.must(run.runWorkItemAction(t.Context(), source, integration.ActionRequest{
		Options: `{"title_prefix":"Plan: "}`,
		Key:     "planned-1", Kind: definition.ActionWorkItemCreate, Value: "The plan.",
	}))
	id, err := run.config.Repositories.WorkItems.Numbered(t.Context(), source.Number+1)
	run.must(err)
	created, err := run.config.Repositories.WorkItems.Get(t.Context(), id)
	run.must(err)
	if text, want := created.Texts[0], "Plan: "+strings.Repeat("ż", MaxTitle-len("Plan: ")); text.Title != want || text.Description != "The plan." {
		t.Errorf("created Work Item = %q with %q, want the title %q and the plan", text.Title, text.Description, want)
	}
}

// A created Work Item whose Issue the Code Host refuses to nest keeps that Issue
// with the labels, shows the failure, and is mirrored on. The next change of it
// tries the nesting again (UI-Q31, Q33, Q41).
func TestARefusedNestingHoldsBackNothing(t *testing.T) {
	run := mirroringOf(t, false)
	source, err := run.config.Repositories.WorkItems.Create(t.Context(), repository.WorkItem{
		ID: "work-item-2", Repository: run.reference.Repository, Issue: repository.LinkedIssue{ID: 30, Number: 3}, Texts: run.item().Texts,
	})
	run.must(err)
	created, first, err := run.create(t.Context(), source, creation{key: "planned-1", title: "Plan: Greet", description: "The plan.", author: repository.OmnigrexPerson, labels: []string{"plan"}})
	if err != nil || !first {
		t.Fatalf("create() = %t, %v, want a new Work Item", first, err)
	}
	again, first, err := run.create(t.Context(), source, creation{key: "planned-1", title: "Plan: Greet", description: "The plan.", author: repository.OmnigrexPerson})
	if err != nil || first || again.ID != created.ID {
		t.Fatalf("create() again = %s, %t, %v, want %s", again.ID, first, err, created.ID)
	}
	run.reference = run.referenceOf(created)
	run.provider.fail = func(what string) error {
		if what == "nest" {
			return errGone
		}
		return nil
	}
	run.drain()
	if len(run.provider.created) != 1 || !slices.Equal(run.provider.created[0].Labels, []string{"plan"}) || run.provider.created[0].Parent != source.Issue || run.provider.created[0].Started {
		t.Errorf("creations = %+v, want one with the label under the Issue of the source", run.provider.created)
	}
	if failures := run.failures(); run.item().Issue.ID == 0 || len(failures) != 1 || !strings.Contains(failures[0].Failure, "the Issue is locked") {
		t.Errorf("Work Item = %+v with the failures %+v, want its Issue linked and the refused nesting shown", run.item(), failures)
	}

	run.provider.fail = nil
	run.replace("Plan: Greet", "The plan, longer.", 3700)
	run.drain()
	run.wantAlike()
	if failures := run.failures(); len(failures) != 0 || !slices.Equal(run.provider.nestings, []int64{3, 3}) {
		t.Errorf("failures = %+v after nestings under %v, want none after a second one under #3", failures, run.provider.nestings)
	}
	run.replace("Plan: Greet", "The plan.", 3800)
	run.drain()
	if len(run.provider.nestings) != 2 {
		t.Errorf("nestings under %v, want none after the one that the Code Host accepted", run.provider.nestings)
	}
}
