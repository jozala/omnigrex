package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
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
	result, err := coordinator.SubmitReview(t.Context(), reference.ID, Submission{By: by, Key: "k1"}, definition.ReviewApproved, nil)
	if entries, listErr := conversation.List(t.Context(), reference.ID); err != nil || !result.Accepted || listErr != nil || len(entries) != 1 || entries[0].ChangeProposal != 0 || entries[0].Review.Commit != "" {
		t.Errorf("SubmitReview() = %+v, %v with the entries %+v (%v), want one Review without a Change Proposal and a commit", result, err, entries, listErr)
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
	_, err = coordinator.SubmitReview(t.Context(), reference.ID, Submission{By: by, Key: "k1"}, definition.ReviewCommented, []repository.InlineComment{
		{Path: "a.go", StartLine: 5, Line: 3, Side: repository.ReviewSideRight, Text: "Here."},
	})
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
