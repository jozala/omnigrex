package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// reviewedProvider is a provider with one Change Proposal, which belongs to
// the Work Item while claims is set.
type reviewedProvider struct {
	integration.Provider
	reviewed reviewedReads
	claims   bool
}

type reviewedReads struct {
	integration.Reads
	proposal integration.ChangeProposal
	// fail is the error of reading the Work Item's branch.
	fail error
}

func (reads reviewedReads) Branch(context.Context) (integration.Branch, error) {
	return integration.Branch{}, reads.fail
}

func (provider *reviewedProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return provider.reviewed, nil
}

func (reads reviewedReads) ChangeProposal(context.Context, json.RawMessage) (integration.ChangeProposal, error) {
	return reads.proposal, nil
}

func (provider *reviewedProvider) Claims(integration.WorkItemReference, json.RawMessage, json.RawMessage) bool {
	return provider.claims
}

var proposalReference = json.RawMessage(`{"number":8}`)

// submittedReview is a person's Review on the Change Proposal #8 as the
// provider ingests it.
func submittedReview(reference integration.WorkItemReference) integration.Comment {
	return integration.Comment{WorkItem: reference, ChangeProposal: proposalReference, Associated: proposalReference, Entry: repository.Entry{
		Kind: repository.EntryReview, Author: conversationAuthor, At: conversationStart, Operation: "native-1", URL: "https://fake/review", ChangeProposal: 8,
	}}
}

// A review is recorded by its submission alone and once: an edit that is
// delivered first and a repeated submission do nothing, and nobody reads the
// Code Host for them. An edit reaches the recorded Review also once the Change
// Proposal no longer belongs to the Work Item, whose further reviews are not
// recorded. A review that Omnigrex posted for the Work Item is no entry of its
// own (UI-Q6, Q25).
func TestIngestReviewRecordsASubmissionOnce(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	provider := &reviewedProvider{claims: true}
	coordinator.config.Provider = provider
	reads := 0
	ingest := func(review integration.Comment, text string) {
		t.Helper()
		if err := coordinator.IngestReview(t.Context(), review, func(_ context.Context, entry *repository.Entry) error {
			reads++
			entry.Text = text
			if entry.Review == nil {
				entry.Review = &repository.Review{Verdict: definition.ReviewApproved, Commit: "c1"}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(what string, wantReads int, texts ...string) {
		t.Helper()
		entries, err := conversation.List(t.Context(), reference.ID)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, entry := range entries {
			got = append(got, entry.Text)
			if entry.Review == nil || entry.Review.Verdict != definition.ReviewApproved || entry.Review.Commit != "c1" {
				t.Errorf("%s: entry = %+v, want its verdict and commit", what, entry)
			}
		}
		if !reflect.DeepEqual(got, texts) || reads != wantReads {
			t.Errorf("%s: texts = %q after %d reads, want %q after %d", what, got, reads, texts, wantReads)
		}
	}
	submission := submittedReview(reference)
	edit := submission
	edit.Entry.Edited = true
	own := submission
	own.Origin, own.Entry.Operation = reference.ID, "native-2"

	ingest(edit, "Edited.")
	want("an edit before the submission", 0)
	ingest(own, "Omnigrex's.")
	want("Omnigrex's own review", 0)
	ingest(submission, "First.")
	want("the submission", 1, "First.")
	ingest(submission, "Again.")
	want("the repeated submission", 1, "First.")
	provider.claims = false
	ingest(edit, "Edited.")
	want("an edit after the Change Proposal changed", 2, "Edited.")
	later := submission
	later.Entry.Operation = "native-3"
	ingest(later, "Later.")
	want("a review of a former Change Proposal", 2, "Edited.")
}

// A review whose texts the Code Host does not return now is not recorded, and
// the delivery fails, so that it is tried again.
func TestIngestReviewReportsAFailedRead(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	coordinator.config.Provider = &reviewedProvider{claims: true}
	err := coordinator.IngestReview(t.Context(), submittedReview(reference), func(context.Context, *repository.Entry) error { return errStore })
	if entries, listErr := conversation.List(t.Context(), reference.ID); !errors.Is(err, errStore) || listErr != nil || len(entries) != 0 {
		t.Errorf("IngestReview() = %v with the entries %+v (%v), want the read's error and none", err, entries, listErr)
	}
}

// The evidence of a review outcome is the Reviews that the declaring
// activation gave of the associated Change Proposal, whatever its state, and
// none when another one took its place (UI-Q25).
func TestReviewEvidenceIsTheActivationsOwn(t *testing.T) {
	const activation = "activation-1"
	review := func(operation, activation string, proposal int64, verdict, commit string) repository.Entry {
		return repository.Entry{
			Kind: repository.EntryReview, Author: repository.Person{Kind: repository.PersonAgent, Name: "reviewer"}, At: conversationStart, Text: "Reviewed.",
			Operation: operation, Activation: activation, ChangeProposal: proposal, Review: &repository.Review{Verdict: verdict, Commit: commit},
		}
	}
	byPerson := submittedReview(integration.WorkItemReference{}).Entry
	byPerson.Review = &repository.Review{Verdict: definition.ReviewApproved, Commit: "c2"}
	message := writtenComment(1, "Approved.")
	message.Activation = activation
	coordinator, _, reference := conversing(t,
		review("r1", activation, 8, definition.ReviewChangesRequested, "c1"), review("r2", "activation-0", 8, definition.ReviewApproved, "c2"),
		review("r3", activation, 7, definition.ReviewApproved, "c2"), byPerson, message, review("r4", activation, 8, definition.ReviewApproved, "c2"))
	provider := &reviewedProvider{}
	coordinator.config.Provider = provider
	ports := turnPorts{coordinator: coordinator, turn: Turn{WorkItem: reference.ID, Activation: activation}}
	observe := func() definition.ReviewEvidence {
		t.Helper()
		evidence, err := ports.ObserveReview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return evidence
	}

	if evidence := observe(); !reflect.DeepEqual(evidence, definition.ReviewEvidence{}) {
		t.Errorf("evidence without an association = %+v, want none", evidence)
	}
	items := coordinator.config.Repositories.WorkItems
	item, err := items.Get(t.Context(), reference.ID)
	if err != nil {
		t.Fatal(err)
	}
	item.ChangeProposal = proposalReference
	if _, err := items.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	own := []definition.Review{{Verdict: definition.ReviewChangesRequested, Commit: "c1"}, {Verdict: definition.ReviewApproved, Commit: "c2"}}
	for state, want := range map[integration.ChangeProposalState]definition.ReviewEvidence{
		integration.ChangeProposalOpen:     {Associated: true, Open: true, Head: "c2", Reviews: own},
		integration.ChangeProposalClosed:   {Associated: true, Head: "c2", Reviews: own},
		integration.ChangeProposalReplaced: {},
	} {
		provider.reviewed.proposal = integration.ChangeProposal{State: state, Number: 8, Head: "c2"}
		if evidence := observe(); !reflect.DeepEqual(evidence, want) {
			t.Errorf("evidence with a Change Proposal that is %s = %+v, want %+v", state, evidence, want)
		}
	}
}

// A Review that a person gives in Omnigrex judges no Change Proposal that
// another one replaced under the same number, as no evidence counts for it.
func TestACoreReviewJudgesNoReplacedChangeProposal(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	provider := &reviewedProvider{reviewed: reviewedReads{proposal: integration.ChangeProposal{State: integration.ChangeProposalReplaced, Number: 8, Head: "c2"}}}
	coordinator.config.Provider = provider
	items := coordinator.config.Repositories.WorkItems
	item, err := items.Get(t.Context(), reference.ID)
	if err != nil {
		t.Fatal(err)
	}
	item.ChangeProposal = proposalReference
	if _, err := items.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	by := repository.Person{Kind: repository.PersonOmnigrexUser, Name: "carol", ExternalID: "7"}
	result, err := coordinator.SubmitReview(t.Context(), reference.ID, Submission{By: by, Key: "k1"}, repository.Review{Verdict: definition.ReviewApproved})
	if entries, listErr := conversation.List(t.Context(), reference.ID); err != nil || !result.Accepted || listErr != nil || len(entries) != 1 || entries[0].ChangeProposal != 0 || entries[0].Review.Commit != "" {
		t.Errorf("SubmitReview() = %+v, %v with the entries %+v (%v), want one Review without a Change Proposal and a commit", result, err, entries, listErr)
	}
}

// racedReads tells the head of the Change Proposal after what happens meanwhile,
// which happens once and moves that head.
type racedReads struct {
	reviewedReads
	meanwhile *func()
}

func (reads racedReads) ChangeProposal(context.Context, json.RawMessage) (integration.ChangeProposal, error) {
	proposal := reads.proposal
	if meanwhile := *reads.meanwhile; meanwhile != nil {
		*reads.meanwhile = nil
		meanwhile()
		proposal.Head = "c2"
	}
	return proposal, nil
}

type racedProvider struct {
	*reviewedProvider
	reads racedReads
}

func (provider racedProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return provider.reads, nil
}

// Of a Review that is submitted twice at once, one is recorded, and the Change
// Proposal moves then. The other submission is that Review, and not a refused one
// of a commit from before.
func TestARepeatedReviewIsAcceptedThoughItsChangeProposalMovedMeanwhile(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	items := coordinator.config.Repositories.WorkItems
	item, err := items.Get(t.Context(), reference.ID)
	if err != nil {
		t.Fatal(err)
	}
	item.ChangeProposal = proposalReference
	if _, err := items.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	submit := func(name string) (ActionResult, error) {
		return coordinator.SubmitReview(t.Context(), reference.ID, Submission{By: repository.Person{Kind: repository.PersonOmnigrexUser, Name: name, ExternalID: name}, Key: "k1"},
			repository.Review{Verdict: definition.ReviewApproved, Commit: "c1"})
	}
	var first ActionResult
	var failure error
	meanwhile := func() { first, failure = submit("carol") }
	coordinator.config.Provider = racedProvider{&reviewedProvider{}, racedReads{
		reviewedReads{proposal: integration.ChangeProposal{State: integration.ChangeProposalOpen, Number: 8, Head: "c1"}}, &meanwhile,
	}}
	second, err := submit("dan")
	entries, listErr := conversation.List(t.Context(), reference.ID)
	repeated := first
	repeated.Repeated = RepeatedBySomebodyElse
	if failure != nil || err != nil || !first.Accepted || first.Repeated != "" || second != repeated || listErr != nil || len(entries) != 1 {
		t.Errorf("the submissions are %+v, %v and %+v, %v with %d entries (%v), want the first one accepted twice and recorded once", first, failure, second, err, len(entries), listErr)
	}
}

// unansweredSaves stores each Work Item and says that nobody knows whether it did.
type unansweredSaves struct{ repository.WorkItems }

func (items unansweredSaves) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if _, err := items.WorkItems.Save(ctx, item); err != nil {
		return repository.WorkItem{}, err
	}
	return repository.WorkItem{}, repository.ErrOutcomeUnknown
}

// A Review that finds itself after its save was not answered is no repetition.
func TestAReviewWhoseSaveWasNotAnsweredIsNoRepetition(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.Repositories.WorkItems = unansweredSaves{run.config.Repositories.WorkItems}
	run.config.Provider = &reviewedProvider{}
	give := func() ActionResult {
		result, err := run.SubmitReview(t.Context(), run.reference.ID, Submission{By: ann, Key: "k1"}, repository.Review{Verdict: definition.ReviewApproved})
		run.must(err)
		return result
	}
	if first, again := give(), give(); first != (ActionResult{Accepted: true, By: ann}) || again.Repeated != RepeatedByYou {
		t.Errorf("the Review = %+v, and once more %+v, want only the second one repeated", first, again)
	}
}

// A Work Item whose Change Proposal was closed without a merge says so to who acts
// in Omnigrex.
func TestARefusalOfAnAbandonedChangeProposalHasAReason(t *testing.T) {
	reason := refusalReason(integration.Refusal{Cause: integration.RefusedAbandoned, ChangeProposal: 8})
	if want := "the Change Proposal #8 of the Work Item was closed without being merged, so no Stage works on it. Reopen it to work on it again."; reason != want {
		t.Errorf("the reason is %q, want %q", reason, want)
	}
}

// While the Code Host cannot tell whether a Work Item without an association
// has a Change Proposal, a Review is an error and records nothing, instead of a
// Review that judged none (UI-Q41).
func TestACoreReviewNeedsToKnowItsChangeProposal(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	coordinator.config.Provider = &reviewedProvider{reviewed: reviewedReads{fail: errStore}}
	by := repository.Person{Kind: repository.PersonOmnigrexUser, Name: "carol", ExternalID: "7"}
	_, err := coordinator.SubmitReview(t.Context(), reference.ID, Submission{By: by, Key: "k1"}, repository.Review{Verdict: definition.ReviewApproved})
	if entries, listErr := conversation.List(t.Context(), reference.ID); !errors.Is(err, errStore) || listErr != nil || len(entries) != 0 {
		t.Errorf("SubmitReview() = %v with the entries %+v (%v), want the failure of the read and none", err, entries, listErr)
	}
}

// A Review with an inline comment on impossible lines is refused as invalid,
// and nothing of it is recorded.
func TestACoreReviewOfImpossibleLinesIsInvalid(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	coordinator.config.Provider = &reviewedProvider{reviewed: reviewedReads{proposal: integration.ChangeProposal{State: integration.ChangeProposalReplaced}}}
	items := coordinator.config.Repositories.WorkItems
	item, err := items.Get(t.Context(), reference.ID)
	if err != nil {
		t.Fatal(err)
	}
	item.ChangeProposal = proposalReference
	if _, err := items.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	by := repository.Person{Kind: repository.PersonOmnigrexUser, Name: "carol", ExternalID: "7"}
	_, err = coordinator.SubmitReview(t.Context(), reference.ID, Submission{By: by, Key: "k1"}, repository.Review{Verdict: definition.ReviewCommented, Comments: []repository.InlineComment{
		{Path: "a.go", StartLine: 5, Line: 3, Side: repository.ReviewSideRight, Text: "Here."},
	}})
	if entries, listErr := conversation.List(t.Context(), reference.ID); !errors.Is(err, repository.ErrInvalid) || listErr != nil || len(entries) != 0 {
		t.Errorf("SubmitReview() = %v with the entries %+v (%v), want ErrInvalid and none", err, entries, listErr)
	}
}

// The review input names who gave the Review, its verdict, and the commit it
// judged, and each inline comment with its file and its lines (Q17, UI-Q25).
func TestTheReviewInputNamesWhereItsCommentsAre(t *testing.T) {
	entry := repository.Entry{
		Kind: repository.EntryReview, Author: conversationAuthor, Text: "Two \"things\".", Operation: "native-1", ChangeProposal: 8,
		Review: &repository.Review{Verdict: definition.ReviewChangesRequested, Commit: "c1", Comments: []repository.InlineComment{
			{Path: "a.go", StartLine: 3, Line: 5, Side: repository.ReviewSideRight, Text: "Range."},
			{Path: "b\n.go", StartLine: 4, Line: 4, Side: repository.ReviewSideLeft, Text: "Line."},
			{Path: "c.go", Side: repository.ReviewSideRight, Text: "File."},
			{Path: "d.go", StartLine: 9, StartSide: repository.ReviewSideLeft, Line: 3, Side: repository.ReviewSideRight, Text: "Sides."},
		}},
	}
	trigger, err := json.Marshal(integration.TriggerInput{Review: entry.Operation})
	if err != nil {
		t.Fatal(err)
	}
	got, err := reviewInput(trigger, []said{{Entry: entry, text: entry.Text}})
	want := `- The Review by alice (human) of Change Proposal #8 with the verdict changes requested at commit c1, with the text "Two \"things\".".
  - Inline comment on "a.go" lines 3-5: "Range."
  - Inline comment on "b\n.go" line 4 before the change: "Line."
  - Inline comment on "c.go": "File."
  - Inline comment on "d.go" from line 9 before the change to line 3 after the change: "Sides."
`
	if err != nil || got != want {
		t.Errorf("reviewInput() = %s, %v\nwant %s", got, err, want)
	}

	entry.Text, entry.ChangeProposal, entry.Review = " \n", 0, &repository.Review{Verdict: definition.ReviewApproved}
	got, err = reviewInput(trigger, []said{{Entry: entry, text: entry.Text}})
	if want := "- The Review by alice (human) with the verdict approved, without a text.\n"; err != nil || got != want {
		t.Errorf("reviewInput() of a bare Review = %s, %v\nwant %s", got, err, want)
	}

	entry.Text = strings.Repeat("ż", MaxReview)
	entry.Review.Comments = []repository.InlineComment{{Path: "a.go", Side: repository.ReviewSideRight, Text: "Left out."}}
	got, err = reviewInput(trigger, []said{{Entry: entry, text: entry.Text}})
	if want := "- The Review by alice (human) with the verdict approved, with the text \"" + entry.Text + "\".\n" +
		"  The Review was truncated to 16000 characters of its text and inline comments; read it whole with list_reviews.\n"; err != nil || got != want {
		t.Errorf("reviewInput() of a long Review = %s, %v\nwant %s", got, err, want)
	}

	if got, err := reviewInput(nil, nil); err != nil || got != "" {
		t.Errorf("reviewInput() without a trigger = %q, %v, want none", got, err)
	}
	if _, err := reviewInput(trigger, nil); err == nil {
		t.Error("reviewInput() of an unrecorded Review succeeded")
	}
}

// The conversation of the work_item input quotes a Review with its inline
// comments, which count for the bound.
func TestTheConversationQuotesReviewsWithTheirComments(t *testing.T) {
	entry := said{did: "gave a Review with the verdict approved at commit c1", text: "Good.", Entry: repository.Entry{
		Kind: repository.EntryReview, Author: conversationAuthor, ChangeProposal: 8,
		Review: &repository.Review{Verdict: definition.ReviewApproved, Commit: "c1", Comments: []repository.InlineComment{{Path: "a.go", StartLine: 3, Line: 5, Side: repository.ReviewSideRight, Text: "Nice."}}},
	}}
	var text strings.Builder
	renderConversation(&text, []said{entry})
	if want := "  - alice (human) gave a Review with the verdict approved at commit c1 on Change Proposal #8: \"Good.\\na.go lines 3-5: Nice.\"\n"; text.String() != want {
		t.Errorf("the conversation = %q, want %q", text.String(), want)
	}
	entry.text, entry.Review.Comments[0].Text = "", strings.Repeat("ż", MaxConversationText)
	text.Reset()
	renderConversation(&text, []said{entry})
	if !strings.Contains(text.String(), "was truncated to its first 16000 characters; read it whole with list_conversation") {
		t.Errorf("the conversation of a long comment does not say that it was cut: %d characters", len(text.String()))
	}
}

// A Review that quotes nothing, such as a bare approval, does not count as the
// newest text, so a very long message before it is cut and not left out.
func TestABareApprovalLeavesTheLongTextBeforeItInThePrompt(t *testing.T) {
	message := said{did: "wrote", text: strings.Repeat("ż", MaxConversationText+1), Entry: repository.Entry{Kind: repository.EntryMessage, Author: conversationAuthor}}
	approval := said{did: "gave a Review with the verdict approved at commit c1", Entry: repository.Entry{
		Kind: repository.EntryReview, Author: conversationAuthor, ChangeProposal: 8, Review: &repository.Review{Verdict: definition.ReviewApproved, Commit: "c1"},
	}}
	var text strings.Builder
	renderConversation(&text, []said{message, approval})
	if want := "  - alice (human) wrote: \"" + strings.Repeat("ż", MaxConversationText) + "\"\n" +
		"  - alice (human) gave a Review with the verdict approved at commit c1 on Change Proposal #8: \"\"\n" +
		"  The text of the first entry here was truncated to its first 16000 characters; read it whole with list_conversation.\n"; text.String() != want {
		t.Errorf("the conversation ends %q, want the start of the message, and the approval", text.String()[max(0, text.Len()-400):])
	}
}

// The resume context has the Reviews that people gave since the Human Handoff,
// also a bare verdict, and none of an agent or from before.
func TestTheResumeContextHasTheReviewsOfPeople(t *testing.T) {
	review := func(author repository.Person, text string) said {
		return said{did: "gave a Review with the verdict approved at commit c1", text: text, Entry: repository.Entry{
			Kind: repository.EntryReview, Author: author, At: conversationStart, Text: text, ChangeProposal: 8, Review: &repository.Review{Verdict: definition.ReviewApproved, Commit: "c1"},
		}}
	}
	item := repository.WorkItem{Attempts: []repository.Attempt{{Number: 1, Handoff: &repository.Handoff{}}}}
	got, err := resumeContext(item, []said{
		review(conversationAuthor, "Too early."),
		{Entry: repository.Entry{Kind: repository.EntryHandoff, Author: repository.OmnigrexPerson, At: conversationStart, Attempt: 1}},
		review(repository.Person{Kind: repository.PersonAgent, Name: "reviewer"}, "An agent's."),
		review(conversationAuthor, "Go on."),
		review(conversationAuthor, ""),
	}, TurnHandoff{Attempt: 1})
	want := "Since the Human Handoff, humans wrote in the Work Item's conversation, oldest first:\n" +
		"  - alice (human) gave a Review with the verdict approved at commit c1 on Change Proposal #8: \"Go on.\"\n" +
		"  - alice (human) gave a Review with the verdict approved at commit c1 on Change Proposal #8: \"\"\n"
	if err != nil || got != want {
		t.Errorf("resumeContext() = %s, %v\nwant %s", got, err, want)
	}
}

// What an agent reads of an earlier Turn's Review holds no credential of that
// Turn or of the deployment, in no text and no path, however it reads it, and
// the verdict and the commit, which are the evidence, stay (UI-Q43).
func TestACredentialOfTheTurnIsInNoReview(t *testing.T) {
	run := mirroringOf(t, true)
	secrets := &turnSecrets{}
	secrets.keep("turn-token")
	turn := Turn{WorkItem: run.reference.ID, Profile: "reviewer"}
	written := repository.Review{Verdict: definition.ReviewChangesRequested, Commit: "c1", Comments: []repository.InlineComment{
		{Path: "turn-token.go", StartLine: 1, Line: 1, Side: repository.ReviewSideRight, Text: "Drop turn-token and " + mirroredSecret + "."},
	}}
	run.must(turnPorts{coordinator: run.Coordinator, turn: turn, secrets: secrets}.RecordReview(t.Context(), "review-1", "Not turn-token.", written, 8))
	if written.Comments[0].Path != "turn-token.go" {
		t.Error("RecordReview() changed the Review of its caller")
	}
	recovered := repository.Review{Verdict: definition.ReviewApproved, Commit: "c2"}
	run.must(recoveryPorts{coordinator: run.Coordinator, turn: turn}.RecordReview(t.Context(), "review-2", "Not "+mirroredSecret+".", recovered, 8))

	entries, err := turnPorts{coordinator: run.Coordinator, turn: turn, secrets: &turnSecrets{}}.Conversation(t.Context())
	run.must(err)
	want := repository.Review{Verdict: definition.ReviewChangesRequested, Commit: "c1", Comments: []repository.InlineComment{
		{Path: "[REDACTED].go", StartLine: 1, Line: 1, Side: repository.ReviewSideRight, Text: "Drop [REDACTED] and [REDACTED]."},
	}}
	if len(entries) != 2 || entries[0].Text != "Not [REDACTED]." || !reflect.DeepEqual(*entries[0].Review, want) || entries[1].Text != "Not [REDACTED]." || !reflect.DeepEqual(*entries[1].Review, recovered) {
		t.Errorf("list_conversation and list_reviews read %+v, want the Reviews without credentials", entries)
	}
	item, conversation, err := run.conversation(t.Context(), run.reference.ID)
	run.must(err)
	trigger, err := json.Marshal(integration.TriggerInput{Review: "review-1"})
	run.must(err)
	input, err := reviewInput(trigger, conversation)
	run.must(err)
	for name, prompt := range map[string]string{"work_item": workItemInput(item, conversation), "review": input} {
		if strings.Contains(prompt, "turn-token") || strings.Contains(prompt, mirroredSecret) || !strings.Contains(prompt, "[REDACTED].go") {
			t.Errorf("the %s input = %s, want the Review without credentials", name, prompt)
		}
	}
}

// liveAuthority is the authority of a Turn that is live.
type liveAuthority struct{ execution.AuthorityFence }

func (liveAuthority) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

// A review of the Reviewer is admitted exactly when it can be recorded, since
// one that is posted and not recorded holds up the Work Item, and a refusal
// tells the agent what to correct.
func TestAReviewIsAdmittedExactlyWhenItCanBeRecorded(t *testing.T) {
	const right = repository.ReviewSideRight
	impossible := "inline comment 2 is on lines or a side that a diff does not have"
	for name, test := range map[string]struct {
		text, verdict string
		comment       repository.InlineComment
		reason        string
	}{
		"a line":            {"Look.", definition.ReviewApproved, repository.InlineComment{Path: "a.go", StartLine: 3, Line: 3, Side: right, Text: "Here."}, ""},
		"a range":           {"", definition.ReviewChangesRequested, repository.InlineComment{Path: "a.go", StartLine: 3, Line: 5, Side: repository.ReviewSideLeft, Text: "Here."}, ""},
		"no text":           {"Look.", definition.ReviewApproved, repository.InlineComment{Path: "a.go", StartLine: 3, Line: 3, Side: right, Text: " \n"}, "inline comment 2 has no text"},
		"no file":           {"Look.", definition.ReviewApproved, repository.InlineComment{StartLine: 3, Line: 3, Side: right, Text: "Here."}, "inline comment 2 names no file"},
		"a NUL in a file":   {"Look.", definition.ReviewApproved, repository.InlineComment{Path: "a\x00.go", StartLine: 3, Line: 3, Side: right, Text: "Here."}, "inline comment 2 holds a NUL character"},
		"no side":           {"Look.", definition.ReviewApproved, repository.InlineComment{Path: "a.go", StartLine: 3, Line: 3, Text: "Here."}, impossible},
		"a backwards range": {"Look.", definition.ReviewApproved, repository.InlineComment{Path: "a.go", StartLine: 5, Line: 3, Side: right, Text: "Here."}, impossible},
		"a NUL in the text": {"Look\x00.", definition.ReviewApproved, repository.InlineComment{Path: "a.go", Side: right, Text: "Here."}, "the text of an entry of a conversation has no NUL character"},
		"an odd verdict":    {"Look.", "excellent", repository.InlineComment{Path: "a.go", Side: right, Text: "Here."}, "a Review has a known verdict, and a commit without a NUL character"},
	} {
		t.Run(name, func(t *testing.T) {
			coordinator, conversation, reference := conversing(t)
			ports := turnPorts{coordinator: coordinator, turn: Turn{WorkItem: reference.ID, Profile: "reviewer"}, fence: liveAuthority{}, secrets: &turnSecrets{}}
			review := repository.Review{Verdict: test.verdict, Commit: "c1", Comments: []repository.InlineComment{{Path: "a.go", Side: right, Text: "First."}, test.comment}}

			admitted := ports.AdmitReview(t.Context(), "operation-1", test.text, review, 8)
			recorded := ports.RecordReview(t.Context(), "operation-1", test.text, review, 8)
			entries, err := conversation.List(t.Context(), reference.ID)
			if err != nil {
				t.Fatal(err)
			}
			if test.reason == "" {
				if admitted != nil || recorded != nil || len(entries) != 1 {
					t.Errorf("AdmitReview() = %v and RecordReview() = %v with the entries %+v, want the Review admitted and recorded", admitted, recorded, entries)
				}
				return
			}
			var rejection *mcp.CallRejection
			want := "The review was not submitted, because Omnigrex could not record it: " + test.reason + ". Correct it and submit the review again."
			if !errors.As(admitted, &rejection) || rejection.Message != want {
				t.Errorf("AdmitReview() = %v, want the refusal %q", admitted, want)
			}
			if !errors.Is(recorded, repository.ErrInvalid) || len(entries) != 0 {
				t.Errorf("RecordReview() = %v with the entries %+v, want ErrInvalid and none", recorded, entries)
			}
		})
	}
}

// savedStates are Work Items that note whether each save has its Work Item
// closed, and run before ahead of the first one.
type savedStates struct {
	repository.WorkItems
	closed []bool
	before func() error
}

func (items *savedStates) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.closed = append(items.closed, item.Closed)
	if before := items.before; before != nil {
		items.before = nil
		if err := before(); err != nil {
			return repository.WorkItem{}, err
		}
	}
	return items.WorkItems.Save(ctx, item)
}

// A Review of a closed Work Item starts nothing, so no save of it has the Work
// Item open, not even for a moment, whether it is stored at once, fails, or
// meets another Review.
func TestAReviewOfAClosedWorkItemNeverOpensIt(t *testing.T) {
	for name, test := range map[string]struct {
		before func(review func(key string) error) error
		want   error
		stored int
	}{
		"stored at once":           {stored: 1},
		"a failed save":            {before: func(func(string) error) error { return errStore }, want: errStore},
		"another Review meanwhile": {before: func(review func(string) error) error { return review("k2") }, stored: 2},
	} {
		t.Run(name, func(t *testing.T) {
			run := mirroringOf(t, true)
			run.start()
			run.alter(func(item *repository.WorkItem) {
				(&engine{item: item, attempt: 0, now: run.now}).closeAttempt(reasonCancelled)
				item.Closed, item.Mirror.LeftApart = true, true
			})
			run.provider.closed = true
			items := &savedStates{WorkItems: run.config.Repositories.WorkItems}
			run.config.Repositories.WorkItems = items
			run.config.Provider = &reviewedProvider{reviewed: reviewedReads{proposal: integration.ChangeProposal{State: integration.ChangeProposalMerged, Number: 8, Head: "c1"}}}
			review := func(key string) error {
				_, err := run.SubmitReview(t.Context(), run.reference.ID, Submission{By: ann, Key: key}, repository.Review{Verdict: definition.ReviewApproved})
				return err
			}
			if test.before != nil {
				items.before = func() error { return test.before(review) }
			}
			if err := review("k1"); !errors.Is(err, test.want) {
				t.Errorf("SubmitReview() = %v, want %v", err, test.want)
			}
			if len(items.closed) == 0 || slices.Contains(items.closed, false) {
				t.Errorf("the saves have the Work Item closed: %v, want it closed in each", items.closed)
			}
			if item := run.item(); !item.Closed || item.Dormant || !item.Mirror.LeftApart {
				t.Errorf("the Work Item is closed: %t, dormant: %t, with %+v, want it closed as before", item.Closed, item.Dormant, item.Mirror)
			}
			entries, err := run.config.Repositories.Conversation.List(t.Context(), run.reference.ID)
			run.must(err)
			if reviews := slices.DeleteFunc(entries, func(entry repository.Entry) bool { return entry.Kind != repository.EntryReview }); len(reviews) != test.stored {
				t.Errorf("Reviews = %+v, want %d", reviews, test.stored)
			}
		})
	}
}
