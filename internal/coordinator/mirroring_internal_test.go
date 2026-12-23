package coordinator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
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
	writes  []integration.IssueWrite
	created []integration.IssueCreation
	// before runs once a write reached the Code Host and before its response.
	before func()
	// written is the answer to a write or a creation.
	written  integration.WrittenIssue
	existing integration.ExistingIssue
	// open tells whether the Issue is open.
	open bool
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
	provider.posted = append(provider.posted, entry)
	return nil
}

func (provider *mirroringProvider) answer() integration.WrittenIssue {
	if before := provider.before; before != nil {
		provider.before = nil
		before()
	}
	return provider.written
}

func (provider *mirroringProvider) WriteIssue(_ context.Context, write integration.IssueWrite) (integration.WrittenIssue, error) {
	provider.writes = append(provider.writes, write)
	if err := provider.failure("write"); err != nil {
		return integration.WrittenIssue{}, err
	}
	written := provider.answer()
	if write.Closed != nil {
		written.Closed = *write.Closed
	}
	return written, nil
}

func (provider *mirroringProvider) CreateIssue(_ context.Context, creation integration.IssueCreation) (integration.WrittenIssue, error) {
	provider.created = append(provider.created, creation)
	if err := provider.failure("create"); err != nil {
		return integration.WrittenIssue{}, err
	}
	return provider.answer(), nil
}

func (provider *mirroringProvider) ReadIssue(context.Context, repository.CodeRepository, int64) (integration.ExistingIssue, error) {
	return provider.existing, provider.failure("read")
}

func (*mirroringProvider) NameSubject(issue repository.LinkedIssue) string {
	return fmt.Sprintf("Issue #%d", issue.Number)
}

// mirroringRun is a Coordinator with one Work Item that nobody started, whose
// clock the test moves.
type mirroringRun struct {
	*Coordinator
	t         *testing.T
	provider  *mirroringProvider
	now       time.Time
	log       bytes.Buffer
	reference integration.WorkItemReference
}

// mirroringOf mirrors W-1, which is linked to the Issue #7 or, for linked
// false, has no Issue.
func mirroringOf(t *testing.T, linked bool) *mirroringRun {
	t.Helper()
	run := &mirroringRun{t: t, provider: &mirroringProvider{written: integration.WrittenIssue{Issue: repository.LinkedIssue{ID: 70, Number: 7}, Updated: conversationStart.Add(time.Hour)}}, now: conversationStart.Add(time.Hour)}
	run.reference = integration.WorkItemReference{ID: "work-item-1", Repository: repository.CodeRepository{ID: 3, Owner: "fake", Name: "home"}}
	texts := repository.TextRevision{Title: "Greet", Description: "Hello", Author: ann, At: conversationStart}
	item := repository.WorkItem{ID: run.reference.ID, Repository: run.reference.Repository, Texts: []repository.TextRevision{texts}, Workflow: "x"}
	if linked {
		run.reference.Issue = repository.LinkedIssue{ID: 70, Number: 7}
		texts.Author, texts.Updated = conversationAuthor, conversationStart
		item = newWorkItem(run.reference, texts, "x")
	}
	repositories := repositorymemory.New()
	run.Coordinator = &Coordinator{config: Config{
		Repositories: repositories, Provider: run.provider, Roles: role.BuiltinCatalog(), Now: func() time.Time { return run.now },
		Logger: slog.New(slog.NewTextHandler(&run.log, nil)),
		Redact: func(text string) string { return strings.ReplaceAll(text, mirroredSecret, "[REDACTED]") },
	}}
	if _, err := repositories.WorkItems.Create(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	return run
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
	run.must(run.PostMessage(run.t.Context(), run.reference.ID, ann, "say:"+text, text))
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

// edit is an edit of the Issue by alice at the second updated of the run.
func (run *mirroringRun) edit(title, description string, updated int) {
	run.t.Helper()
	at := conversationStart.Add(time.Duration(updated) * time.Second)
	run.must(run.EditTexts(run.t.Context(), run.reference, repository.TextRevision{Title: title, Description: description, Author: conversationAuthor, At: at, Updated: at}))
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

// The kind and the origin of an entry alone decide whether it is mirrored
// (UI-Q17, Q33).
func TestWhatIsMirrored(t *testing.T) {
	agent := repository.Person{Kind: repository.PersonAgent, Name: "developer"}
	bot := repository.Person{Kind: repository.PersonBot, Name: "ci[bot]"}
	for name, test := range map[string]struct {
		entry repository.Entry
		want  bool
	}{
		"a person's message in Omnigrex":            {repository.Entry{Kind: repository.EntryMessage, Author: ann}, true},
		"a person's action in Omnigrex":             {repository.Entry{Kind: repository.EntryHumanAction, Author: ann}, true},
		"an agent's message":                        {repository.Entry{Kind: repository.EntryMessage, Author: agent}, true},
		"a question round":                          {repository.Entry{Kind: repository.EntryQuestions, Author: agent}, true},
		"a Human Handoff":                           {repository.Entry{Kind: repository.EntryHandoff, Author: repository.OmnigrexPerson}, true},
		"an agent's comment on the Change Proposal": {repository.Entry{Kind: repository.EntryMessage, Author: agent, ChangeProposal: 8}, false},
		"a comment":                                 {repository.Entry{Kind: repository.EntryMessage, Author: conversationAuthor, CommentID: 1}, false},
		"a bot's comment":                           {repository.Entry{Kind: repository.EntryMessage, Author: bot, CommentID: 1}, false},
		"an action on the Issue":                    {repository.Entry{Kind: repository.EntryHumanAction, Author: conversationAuthor}, false},
		"what Omnigrex posted":                      {repository.Entry{Kind: repository.EntryMessage, Author: repository.OmnigrexPerson}, false},
		"a refusal that was posted":                 {repository.Entry{Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson}, false},
		"an outcome summary":                        {repository.Entry{Kind: repository.EntryOutcome, Author: agent}, false},
		"a Stage output":                            {repository.Entry{Kind: repository.EntryStageOutput, Author: agent}, false},
	} {
		if got := mirrored(test.entry); got != test.want {
			t.Errorf("%s: mirrored = %t, want %t", name, got, test.want)
		}
	}
}

// Nothing that is mirrored holds a secret of the deployment (UI-Q43).
func TestNoSecretIsMirrored(t *testing.T) {
	run := mirroringOf(t, true)
	run.say("Use " + mirroredSecret + ".")
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet "+mirroredSecret, "Hello "+mirroredSecret))
	run.drain()
	run.wantPosted("Use [REDACTED].")
	if len(run.provider.writes) != 1 {
		t.Fatalf("writes = %+v, want one", run.provider.writes)
	}
	if texts := run.provider.writes[0].Texts; texts[1].Title != "Greet [REDACTED]" || texts[1].Description != "Hello [REDACTED]" {
		t.Errorf("written texts = %+v, want them redacted", texts)
	}
	round, err := (&Coordinator{config: Config{Redact: run.config.Redact, Repositories: repository.Repositories{Collaboration: oneRound{}}}}).redactedRound(t.Context(), "work-item-1", "R1")
	if err != nil || round.Introduction != "About [REDACTED]" || round.Questions[0].Body != "Keep [REDACTED]?" {
		t.Errorf("round = %+v, %v, want it redacted", round, err)
	}
}

// oneRound holds a question round with a secret.
type oneRound struct{ repository.Collaboration }

func (oneRound) Get(context.Context, string) (collaboration.State, error) {
	return collaboration.State{Rounds: []collaboration.Round{{ID: "R1", Introduction: "About " + mirroredSecret, Questions: []collaboration.Question{{Body: "Keep " + mirroredSecret + "?"}}}}}, nil
}

// The title and description are written as they are now, not change by change,
// and a write tells what the Issue may hold (UI-Q5).
func TestTheIssueIsWrittenAsTheWorkItemIsNow(t *testing.T) {
	run := mirroringOf(t, true)
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet", "Hello all"))
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet them", "Hello all"))
	run.must(run.Close(t.Context(), run.reference.ID, ann, "close-1"))
	run.provider.written.Updated = run.now
	run.drain()
	if len(run.provider.writes) != 1 {
		t.Fatalf("writes = %+v, want one", run.provider.writes)
	}
	write := run.provider.writes[0]
	if len(write.Texts) != 3 || write.Texts[0].Description != "Hello" || write.Texts[2].Title != "Greet them" || write.Closed == nil || !*write.Closed || write.Takeover {
		t.Errorf("write = %+v, want the held revision first, the latest last, and the closing", write)
	}
	if mirror := run.item().Mirror; mirror.Texts != 3 || !mirror.Closed || !mirror.Updated.Equal(run.now) {
		t.Errorf("Mirror = %+v, want the third revision, closed", mirror)
	}
	run.must(run.Reopen(t.Context(), run.reference.ID, ann, "reopen-1"))
	run.drain()
	if last := run.provider.writes[len(run.provider.writes)-1]; len(run.provider.writes) != 2 || len(last.Texts) != 0 || last.Closed == nil || *last.Closed {
		t.Errorf("writes = %+v, want a second one that only reopens", run.provider.writes)
	}
	run.wantPosted("Closed the Work Item.", "Reopened the Work Item.")
}

// An edit of the Issue and a pending one in Omnigrex: the last write wins, for
// the title and the description each (UI-Q5).
func TestEditsOfBothSidesMeet(t *testing.T) {
	for name, test := range map[string]struct {
		title, description string
		updated            int
		revisions          []string
		// pending tells that the Issue lacks something afterwards.
		pending bool
	}{
		"an older edit":                   {"Greet", "Hello in Polish", 1, []string{"alice: Greet/Hello", "Ann: Greet/Hello all"}, true},
		"a later edit":                    {"Greet", "Hello in Polish", 7200, []string{"alice: Greet/Hello", "Ann: Greet/Hello all", "alice: Greet/Hello in Polish"}, false},
		"a later edit of the title":       {"Welcome", "Hello", 7200, []string{"alice: Greet/Hello", "Ann: Greet/Hello all", "alice: Welcome/Hello all"}, true},
		"a later edit of both":            {"Welcome", "Hello in Polish", 7200, []string{"alice: Greet/Hello", "Ann: Greet/Hello all", "alice: Welcome/Hello in Polish"}, false},
		"a later webhook without edit":    {"Greet", "Hello", 7200, []string{"alice: Greet/Hello", "Ann: Greet/Hello all"}, true},
		"a later edit that says the same": {"Greet", "Hello all", 7200, []string{"alice: Greet/Hello", "Ann: Greet/Hello all"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, true)
			run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet", "Hello all"))
			run.edit(test.title, test.description, test.updated)
			run.wantRevisions(test.revisions...)
			if item := run.item(); (item.Mirror.Texts < len(item.Texts)) != test.pending {
				t.Errorf("Mirror = %+v of %d revisions, want a write pending: %t", item.Mirror, len(item.Texts), test.pending)
			}
		})
	}
}

// A title that waits to be written survives an edit of the description on the
// Issue, whose webhook tells the old title too (UI-Q5).
func TestAPendingTitleSurvivesAnEditOfTheDescription(t *testing.T) {
	run := mirroringOf(t, true)
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Welcome", "Hello"))
	run.edit("Greet", "Hello in Polish", 7200)
	run.wantRevisions("alice: Greet/Hello", "Ann: Welcome/Hello", "alice: Welcome/Hello in Polish")
	run.provider.written.Updated = conversationStart.Add(7201 * time.Second)
	run.drain()
	if writes := run.provider.writes; len(writes) != 1 || writes[0].Texts[len(writes[0].Texts)-1].Title != "Welcome" {
		t.Errorf("writes = %+v, want one of the pending title", writes)
	}
}

// An edit that was undone on the Issue while a revision waits to be written
// there does not come back when the two webhooks arrive in the other order.
func TestAnUndoneEditDoesNotReturn(t *testing.T) {
	run := mirroringOf(t, true)
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet", "Hello all"))
	run.edit("Greet", "Hello", 7201)
	run.edit("Greet", "Hello in Polish", 7200)
	run.provider.written.Updated = conversationStart.Add(7202 * time.Second)
	run.drain()
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet/Hello all")
	if len(run.provider.writes) == 0 {
		t.Error("the pending revision was not written")
	}
}

// A write finds an edit on the Issue whose webhook is still to come: the edit
// is applied, and its webhook then names who made it (UI-Q5).
func TestAnEditFoundByAWriteIsApplied(t *testing.T) {
	run := mirroringOf(t, true)
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet", "Hello all"))
	edited := conversationStart.Add(2 * time.Hour)
	run.provider.written = integration.WrittenIssue{Updated: edited, Edited: &repository.TextRevision{Title: "Greet", Description: "Hello in Polish", Updated: edited}}
	run.drain()
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet/Hello all", unknownPerson.Name+": Greet/Hello in Polish")
	run.edit("Greet", "Hello in Polish", 7200)
	if author := run.item().Texts[len(run.item().Texts)-1].Author; author.Name != "alice" {
		t.Errorf("the author of the edit = %+v, want alice, whom its webhook names", author)
	}
	if len(run.provider.writes) != 1 {
		t.Errorf("writes = %+v, want no second one: the Issue holds the edit", run.provider.writes)
	}
}

// An edit whose webhook overtakes the response of a write is newer than what
// was written, so the write does not count as what the Issue holds.
func TestAnEditBetweenAWriteAndItsResponseIsKept(t *testing.T) {
	run := mirroringOf(t, true)
	run.must(run.ReplaceTexts(t.Context(), run.reference.ID, ann, "Greet", "Hello all"))
	run.provider.written.Updated = conversationStart.Add(2 * time.Hour)
	run.provider.before = func() { run.edit("Greet", "Hello in Polish", 7201) }
	run.drain()
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet/Hello all", "alice: Greet/Hello in Polish")
	if mirror := run.item().Mirror; mirror.Texts != 3 || !mirror.Updated.Equal(conversationStart.Add(7201*time.Second)) {
		t.Errorf("Mirror = %+v, want the edit", mirror)
	}
}

// People's operations are refused with a reason where the Work Item does not
// admit them, and then change nothing (M8 plan section 2.3).
func TestRefusedOperationsChangeNothing(t *testing.T) {
	long := strings.Repeat("ż", MaxTitle)
	for name, test := range map[string]struct {
		linked bool
		act    func(run *mirroringRun) error
		reason string
	}{
		"an empty message":     {true, func(run *mirroringRun) error { return run.PostMessage(t.Context(), "work-item-1", ann, "1", " \n") }, "needs a text"},
		"a message with a NUL": {true, func(run *mirroringRun) error { return run.PostMessage(t.Context(), "work-item-1", ann, "1", "a\x00") }, "needs a text"},
		"an empty title":       {true, func(run *mirroringRun) error { return run.ReplaceTexts(t.Context(), "work-item-1", ann, " ", "") }, "a title has 1 to 256"},
		"a title of two lines": {true, func(run *mirroringRun) error { return run.ReplaceTexts(t.Context(), "work-item-1", ann, "a\nb", "") }, "on one line"},
		"a title that is long": {true, func(run *mirroringRun) error { return run.ReplaceTexts(t.Context(), "work-item-1", ann, long+"ż", "") }, "a title has 1 to 256"},
		"a description too long": {true, func(run *mirroringRun) error {
			return run.ReplaceTexts(t.Context(), "work-item-1", ann, long, strings.Repeat("ż", MaxDescription/2+1))
		}, "at most 60000 bytes"},
		"reopening an open one":   {true, func(run *mirroringRun) error { return run.Reopen(t.Context(), "work-item-1", ann, "1") }, "W-1 is not closed"},
		"an Issue beside another": {true, func(run *mirroringRun) error { return run.CreateIssue(t.Context(), "work-item-1", ann, "1") }, "W-1 is linked to Issue #7 already"},
		"a link beside another":   {true, func(run *mirroringRun) error { return run.LinkIssue(t.Context(), "work-item-1", ann, "1", 9) }, "W-1 is linked to Issue #7 already"},
		"a link that is not read": {false, func(run *mirroringRun) error {
			run.provider.fail = func(string) error { return errOutage }
			return run.LinkIssue(t.Context(), "work-item-1", ann, "1", 9)
		}, errOutage.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, test.linked)
			before := run.item()
			if err := test.act(run); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), test.reason) {
				t.Errorf("error = %v, want a refusal because %q", err, test.reason)
			}
			entries, err := run.config.Repositories.Conversation.List(t.Context(), "work-item-1")
			if after := run.item(); err != nil || len(entries) != 0 || after.Revision != before.Revision {
				t.Errorf("Work Item = %+v with the entries %+v, %v, want it unchanged", after, entries, err)
			}
		})
	}
	run := mirroringOf(t, true)
	run.must(run.ReplaceTexts(t.Context(), "work-item-1", ann, long, strings.Repeat("x", MaxDescription)))
	revision := run.item().Revision
	run.must(run.ReplaceTexts(t.Context(), "work-item-1", ann, long, strings.Repeat("x", MaxDescription)))
	if again := run.item(); again.Revision != revision {
		t.Errorf("the same texts again made the revision %d of %d, want no change", again.Revision, revision)
	}
}

// A Work Item gets one Issue: asking again is refused while the creation is
// tried, asks again once it was given up, and what an earlier try created is
// written up to date afterwards (UI-Q15, Q16).
func TestAnIssueIsCreatedOnce(t *testing.T) {
	run := mirroringOf(t, false)
	run.say("Before the Issue.")
	create := func(operation string) error { return run.CreateIssue(t.Context(), "work-item-1", ann, operation) }
	run.must(create("create-1"))
	asked := run.now
	for name, act := range map[string]func() error{
		"creating": func() error { return create("create-2") },
		"linking":  func() error { return run.LinkIssue(t.Context(), "work-item-1", ann, "link-1", 9) },
	} {
		if err := act(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "is being created already") {
			t.Errorf("%s while the Issue is created = %v, want a refusal", name, err)
		}
	}
	run.provider.fail = func(string) error { return errGone }
	run.drain()
	if failures := run.failures(); len(failures) != 1 || failures[0].Lane != repository.MirrorIssue {
		t.Fatalf("failures = %+v, want the creation", failures)
	}

	run.provider.fail = nil
	run.now = run.now.Add(time.Hour)
	run.must(create("create-3"))
	run.must(run.ReplaceTexts(t.Context(), "work-item-1", ann, "Greet", "Hello all"))
	run.provider.written = integration.WrittenIssue{Issue: repository.LinkedIssue{ID: 70, Number: 7}, Updated: run.now, Earlier: true}
	run.drain()
	if created := run.provider.created; len(created) != 2 || !created[1].Asked.Equal(asked) {
		t.Errorf("creations = %+v, want two, which both look since %s", created, asked)
	}
	if writes := run.provider.writes; len(writes) != 1 || len(writes[0].Texts) != 2 || writes[0].Takeover {
		t.Errorf("writes = %+v, want one that knows both revisions", writes)
	}
	item := run.item()
	if item.Issue.Number != 7 || item.Mirror.Texts != 2 || len(run.failures()) != 0 {
		t.Errorf("Work Item = %+v, want it linked and up to date without a failure", item)
	}
	run.wantPosted("Asked for a Linked Issue.")
}

// Linking an existing Issue takes its comments over, except those that
// Omnigrex mirrored for the same Work Item, and hands it the title and
// description, whatever the Issue held (UI-Q16).
func TestAnExistingIssueIsTakenOver(t *testing.T) {
	run := mirroringOf(t, false)
	run.say("Before the link.")
	own := integration.Comment{Entry: writtenComment(2, "Mirrored."), Origin: "work-item-1"}
	run.provider.existing = integration.ExistingIssue{
		Issue: repository.LinkedIssue{ID: 90, Number: 9}, Comments: []integration.Comment{{Entry: writtenComment(1, "An old comment.")}, own}, Updated: conversationStart,
	}
	run.provider.written.Issue = run.provider.existing.Issue
	run.must(run.LinkIssue(t.Context(), "work-item-1", ann, "link-1", 9))
	// Until Omnigrex wrote its texts there, an edit concerns the old ones.
	run.reference.Issue = run.provider.existing.Issue
	run.edit("Old title", "Old text", 7200)
	run.wantRevisions("Ann: Greet/Hello")
	run.drain()
	if writes := run.provider.writes; len(writes) != 1 || !writes[0].Takeover || len(writes[0].Texts) != 1 {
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
	if item := run.item(); item.Mirror.Texts != 1 {
		t.Errorf("Mirror = %+v, want the texts written", item.Mirror)
	}
}

// requestedRounds stands in for the collaboration: it validates a round.
type requestedRounds struct{ repository.Collaboration }

func (requestedRounds) Request(_ context.Context, _ execution.AuthorityFence, _, _ string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	round := collaboration.Round{Introduction: "About it.", Questions: questions}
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

	run.config.Repositories.Collaboration = requestedRounds{}
	accept := func(collaboration.Round) error { return nil }
	for text, refused := range map[string]bool{"Keep turn-token?": true, "Keep it?": false} {
		if _, err := ports.RequestClarification(t.Context(), "round-1", []collaboration.Question{{ID: "Q1", Body: text}}, accept); errors.Is(err, collaboration.ErrInvalid) != refused {
			t.Errorf("a round that asks %q = %v, want it refused: %t", text, err, refused)
		}
	}
}

// stateReads are the reads of an Issue that is open or closed.
type stateReads struct {
	integration.Reads
	open bool
}

func (reads stateReads) Open(context.Context) (bool, error) { return reads.open, nil }

func (provider *mirroringProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return stateReads{open: provider.open}, nil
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
				run.must(run.Close(t.Context(), run.reference.ID, ann, "close-1"))
			}
			if test.written {
				run.drain()
			}
			run.provider.open = test.open
			for index, action := range test.webhooks {
				if _, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: action, Actor: conversationAuthor, Delivery: fmt.Sprintf("delivery-%d", index)}); err != nil {
					t.Fatal(err)
				}
			}
			run.drain()
			if item := run.item(); item.Closed != test.wantClosed || item.Mirror.Closed != test.wantClosed {
				t.Errorf("closed = %t and on the Issue %t, want %t", item.Closed, item.Mirror.Closed, test.wantClosed)
			}
			// The ISSUE lane is due after every closing in Omnigrex, but writes
			// only what the Issue lacks.
			if writes := run.provider.writes; len(writes) != test.wantWrites {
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
