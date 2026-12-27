package coordinator

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/getplan"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	"github.com/jozala/omnigrex/internal/mcp"
)

// MaxConversationText bounds, in characters, the texts of the conversation
// that a prompt inlines in the work_item input, and those since a Human
// Handoff in the resume context (decision 0094).
const MaxConversationText = 16000

// said is an entry of a conversation as agents read it, with the text of the
// record it references.
type said struct {
	repository.Entry
	// did is what the author did, such as wrote or answered R3.
	did string
	// text is the whole text, and read what a prompt says instead of a text
	// that it leaves to a tool, or "".
	text, read string
	// round, input, and declared are the record that the entry references: the
	// question round, the human input, whose target is the reference of what it
	// answers or amends, or the declaration. open tells that the round waits for
	// its answer.
	round    collaboration.Round
	open     bool
	input    collaboration.Input
	target   string
	declared repository.Declaration
}

// kindWords are the kinds of an author as a prompt names them (decision
// 0094).
var kindWords = map[repository.PersonKind]string{
	repository.PersonOmnigrexUser: "human", repository.PersonGitHubUser: "human", repository.PersonOmnigrex: "Omnigrex",
	repository.PersonAgent: "agent", repository.PersonBot: "bot",
}

// authorText names person with its kind, such as alice (human), and
// Omnigrex itself by its name alone.
func authorText(person repository.Person) string {
	if person == repository.OmnigrexPerson {
		return person.Name
	}
	return fmt.Sprintf("%s (%s)", person.Name, kindWords[person.Kind])
}

// conversation reads the Work Item id with its conversation, oldest first,
// with the texts of the records that its entries reference, without secrets.
// The records are read after the entries, so every reference is found.
func (coordinator *Coordinator) conversation(ctx context.Context, id string, secrets ...string) (repository.WorkItem, []said, error) {
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, id)
	if err != nil {
		return repository.WorkItem{}, nil, err
	}
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	if err != nil {
		return repository.WorkItem{}, nil, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	state, err := coordinator.config.Repositories.Collaboration.Get(ctx, item.ID)
	if err != nil {
		return repository.WorkItem{}, nil, fmt.Errorf("read the collaboration of Work Item %s: %w", item.ID, err)
	}
	conversation := make([]said, 0, len(entries))
	for _, entry := range entries {
		spoken := said{Entry: entry, did: "wrote", text: entry.Text}
		switch entry.Kind {
		case repository.EntryAnswer, repository.EntryAmendment, repository.EntrySteering:
			index := slices.IndexFunc(state.Inputs, func(input collaboration.Input) bool { return input.ID == entry.Input })
			if index < 0 {
				return repository.WorkItem{}, nil, fmt.Errorf("the collaboration of Work Item %s holds no input %s", item.ID, entry.Input)
			}
			input := state.Inputs[index]
			spoken.input, spoken.target = input, targetReference(state, input)
			spoken.did = "gave the instruction " + input.Reference
			if entry.Kind != repository.EntrySteering {
				spoken.did = fmt.Sprintf("gave the %s %s to %s", strings.ToLower(string(entry.Kind)), input.Reference, spoken.target)
			}
			// An edited comment holds its own text, and a deleted one none.
			if !entry.Edited && !entry.Deleted {
				spoken.text = state.InputText(input)
			}
		case repository.EntryHumanAction:
			if entry.CommentID == 0 {
				spoken.did = "acted"
			}
		case repository.EntryQuestions:
			index := slices.IndexFunc(state.Rounds, func(round collaboration.Round) bool { return round.ID == entry.Round })
			if index < 0 {
				return repository.WorkItem{}, nil, fmt.Errorf("the collaboration of Work Item %s holds no question round %s", item.ID, entry.Round)
			}
			spoken.round = state.Rounds[index]
			_, spoken.open = item.OpenRound(entry, state)
			// After the merge no agent goes on with an answer (UI-Q55).
			spoken.open = spoken.open && !merged(item)
			spoken.did, spoken.text = "asked "+spoken.round.Reference, questionsText(spoken.round)
		case repository.EntryOutcome, repository.EntryStageOutput:
			declared, found := item.Declaration(entry.Operation)
			if !found {
				return repository.WorkItem{}, nil, fmt.Errorf("the Work Item %s holds no declaration %s", item.ID, entry.Operation)
			}
			spoken.declared, spoken.did = declared, "declared the outcome "+declared.Outcome
			if entry.Kind == repository.EntryOutcome {
				// A Stage takes the summary of the declaration that started it
				// through its event input, so the prompt only names the outcome.
				spoken.text = coordinator.redact(repository.Redacted(declared.Summary, declared.RedactedSummary), secrets...)
				spoken.read = mcp.ToolListConversation + " reads its summary"
				break
			}
			if declared.PlanRevision != 0 {
				spoken.did = fmt.Sprintf("declared the plan revision P%d", declared.PlanRevision)
				spoken.read = getplan.ToolName + " reads it"
				spoken.text = fmt.Sprintf("Plan revision P%d; %s.", declared.PlanRevision, spoken.read)
				break
			}
			spoken.did = "declared a Stage output"
			spoken.text = coordinator.redact(repository.Redacted(declared.Output, declared.RedactedOutput), secrets...)
			spoken.read = mcp.ToolListConversation + " reads it"
		case repository.EntryHandoff:
			attempt := item.Attempts[entry.Attempt-1]
			spoken.did = fmt.Sprintf("moved Attempt %d to Human Handoff (%s)", entry.Attempt, attempt.Handoff.Cause)
			spoken.read = mcp.ToolListConversation + " tells the detail"
			spoken.text = fmt.Sprintf("Attempt %d, %s: %s", entry.Attempt, attempt.Handoff.Cause, coordinator.redactedHandoffDetail(attempt))
		case repository.EntryRefusal:
			spoken.did = "refused"
		case repository.EntryReview:
			spoken.did = "gave a Review with the verdict " + verdictText(*entry.Review)
		}
		conversation = append(conversation, spoken)
	}
	return item, conversation, nil
}

// verdictText is the verdict of review with the commit that it judged, such as
// changes requested at commit 1f2e3d.
func verdictText(review repository.Review) string {
	verdict := strings.ReplaceAll(review.Verdict, "_", " ")
	if review.Commit == "" {
		return verdict
	}
	return verdict + " at commit " + review.Commit
}

// MaxReview bounds, in characters, the text of the review input with its
// inline comments (Q17).
const MaxReview = 16000

// reviewInput renders the review input: the Review that triggerInput names, by
// its author, with its inline comments, each with its file and lines, as the
// conversation records it (UI-Q25); "" when no Review triggered the Stage.
func reviewInput(triggerInput json.RawMessage, conversation []said) (string, error) {
	trigger, err := integration.DecodeTriggerInput(triggerInput)
	if err != nil || trigger.Review == "" {
		return "", err
	}
	index := slices.IndexFunc(conversation, func(entry said) bool {
		return entry.Kind == repository.EntryReview && entry.Operation == trigger.Review
	})
	if index < 0 {
		return "", fmt.Errorf("the conversation holds no Review %s", trigger.Review)
	}
	entry, left, cut := conversation[index], MaxReview, false
	bounded := func(text string) string {
		runes := []rune(text)
		if len(runes) > left {
			runes, cut = runes[:left], true
		}
		left -= len(runes)
		return strconv.Quote(string(runes))
	}
	var text strings.Builder
	fmt.Fprintf(&text, "- The Review by %s", authorText(entry.Author))
	if entry.ChangeProposal != 0 {
		fmt.Fprintf(&text, " of Change Proposal #%d", entry.ChangeProposal)
	}
	fmt.Fprintf(&text, " with the verdict %s", verdictText(*entry.Review))
	if strings.TrimSpace(entry.Text) == "" {
		text.WriteString(", without a text.\n")
	} else {
		fmt.Fprintf(&text, ", with the text %s.\n", bounded(entry.Text))
	}
	for _, comment := range entry.Review.Comments {
		if left == 0 {
			cut = true
			break
		}
		// A path may hold any character Git allows, so it is quoted too.
		fmt.Fprintf(&text, "  - Inline comment on %s%s: %s\n", strconv.Quote(comment.Path), comment.Lines(), bounded(comment.Text))
	}
	if cut {
		fmt.Fprintf(&text, "  The Review was truncated to %d characters of its text and inline comments; read it whole with %s.\n", MaxReview, mcp.ToolListReviews)
	}
	return text.String(), nil
}

// targetReference is the short reference of the round that input answers, or
// of the input that it amends.
func targetReference(state collaboration.State, input collaboration.Input) string {
	for _, round := range state.Rounds {
		if round.ID == input.Target {
			return round.Reference
		}
	}
	for _, amended := range state.Inputs {
		if amended.ID == input.Target {
			return amended.Reference
		}
	}
	return input.Target
}

func questionsText(round collaboration.Round) string {
	var lines []string
	if round.Introduction != "" {
		lines = append(lines, round.Introduction)
	}
	for _, question := range round.Questions {
		lines = append(lines, question.ID+": "+question.Body)
		for _, option := range question.Options {
			line := "- " + strconv.Quote(option.Label)
			if option.ID == question.Recommended {
				line += " (recommended)"
			}
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// workItemInput renders the work_item input (decision 0094): the Work Item's
// title and its whole current description, by who opened it and who last
// wrote the description, and the newest entries of its conversation that fit
// MaxConversationText, oldest first, each attributed with its author's kind.
// Every text is quoted, so none of it becomes a line of the prompt or is read
// as a command.
func workItemInput(item repository.WorkItem, conversation []said) string {
	opener, latest := item.Texts[0].Author, item.Texts[len(item.Texts)-1]
	var text strings.Builder
	fmt.Fprintf(&text, "- Work Item %s %s, opened by %s", repository.WorkItemName(item.Number), strconv.Quote(latest.Title), authorText(opener))
	if strings.TrimSpace(latest.Description) == "" {
		text.WriteString(", without a description.\n")
	} else {
		fmt.Fprintf(&text, ", with the description %s.\n", strconv.Quote(latest.Description))
	}
	switch author := describedBy(item.Texts).Author; {
	case author == opener:
	case author.Kind == repository.PersonOmnigrex:
		text.WriteString("  Omnigrex, not necessarily the Work Item's opener, last wrote this description through a Workflow action, such as a published plan.\n")
	default:
		fmt.Fprintf(&text, "  %s, not the Work Item's opener, last wrote this description.\n", authorText(author))
	}
	conversation = slices.DeleteFunc(slices.Clone(conversation), func(entry said) bool { return entry.Deleted })
	if len(conversation) == 0 {
		text.WriteString("  Its conversation is empty.\n")
		return text.String()
	}
	text.WriteString("  Its conversation, oldest first:\n")
	renderConversation(&text, conversation)
	return text.String()
}

// describedBy is the revision that wrote the current description: the first
// one since which it is the same, whatever happened to the title. One by
// unknownPerson gives way to the next one that names somebody.
func describedBy(texts []repository.TextRevision) repository.TextRevision {
	latest := texts[len(texts)-1]
	wrote := latest
	for _, revision := range slices.Backward(texts) {
		if revision.Description != latest.Description {
			break
		}
		if revision.Author != unknownPerson || wrote.Author == unknownPerson {
			wrote = revision
		}
	}
	return wrote
}

// resumeContext renders what humans wrote since the Human Handoff of handoff,
// oldest first, wherever they wrote it (LL5): what follows the entry of the Human
// Handoff in the conversation of item, and before it the action, the command, or
// the Review that caused it, which no agent read. The times of the entries do not
// tell that: the cause has the time of its Human Handoff, and a comment that of
// another clock. A backfilled entry was written before the Issue was linked,
// whenever that was, so it is left out.
func resumeContext(item repository.WorkItem, conversation []said, handoff TurnHandoff) (string, error) {
	since, named := cmp.Or(handoff.Since, handoff.Attempt), handoff.named()
	first := item.Attempts[since-1].Handoff
	refused, err := integration.DecodeTriggerInput(json.RawMessage(first.TriggerInput))
	if err != nil {
		return "", err
	}
	// The entry of a Review on the Code Host has another operation than the
	// occurrence that brought it, whose input names it.
	caused := func(entry said) bool {
		return entry.Operation != "" && (entry.Operation == first.Occurrence || entry.Operation == refused.Review)
	}
	var written []said
	followed := false
	for _, entry := range conversation {
		if entry.Kind == repository.EntryHandoff && entry.Attempt == since {
			followed = true
		}
		if (followed || caused(entry)) && kindWords[entry.Author.Kind] == "human" && !entry.Backfilled && !entry.Deleted && hasText(entry.Entry) {
			written = append(written, entry)
		}
	}
	if len(written) == 0 {
		return fmt.Sprintf("No human wrote in the Work Item's conversation since %s.\n", named), nil
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Since %s, humans wrote in the Work Item's conversation, oldest first:\n", named)
	renderConversation(&text, written)
	return text.String(), nil
}

// renderConversation renders the newest of entries, oldest first, whose texts
// fit MaxConversationText together, each on a line that names its author,
// with the lines that say what the bound cut or left out and the tool that
// reads it. The newest text is cut to what is left of the bound instead of
// left out, also when entries that quote no text or only tell what a human did
// follow it.
func renderConversation(text *strings.Builder, entries []said) {
	quoted := func(entry said) string {
		if entry.read != "" {
			return ""
		}
		if entry.Review == nil {
			return entry.text
		}
		text := entry.text
		for _, comment := range entry.Review.Comments {
			text += fmt.Sprintf("\n%s%s: %s", comment.Path, comment.Lines(), comment.Text)
		}
		return strings.TrimPrefix(text, "\n")
	}
	first, used := len(entries), 0
	for first > 0 && used+utf8.RuneCountInString(quoted(entries[first-1])) <= MaxConversationText {
		first--
		used += utf8.RuneCountInString(quoted(entries[first]))
	}
	cut := first > 0 && !slices.ContainsFunc(entries[first:], func(entry said) bool {
		return hasText(entry.Entry) && quoted(entry) != ""
	})
	if cut {
		first--
	}
	for index, entry := range entries[first:] {
		where, body := "", quoted(entry)
		if entry.ChangeProposal != 0 {
			where = fmt.Sprintf(" on Change Proposal #%d", entry.ChangeProposal)
		}
		if entry.Edited {
			where += ", as edited since"
		}
		if cut && index == 0 {
			body = string([]rune(body)[:MaxConversationText-used])
		}
		if entry.read != "" {
			fmt.Fprintf(text, "  - %s %s; %s.\n", authorText(entry.Author), entry.did, entry.read)
			continue
		}
		fmt.Fprintf(text, "  - %s %s%s: %s\n", authorText(entry.Author), entry.did, where, strconv.Quote(body))
	}
	if cut {
		fmt.Fprintf(text, "  The text of the first entry here was truncated to its first %d characters; read it whole with %s.\n", MaxConversationText-used, mcp.ToolListConversation)
	}
	if first > 0 {
		fmt.Fprintf(text, "  %d older entries were truncated from this list to keep it within %d characters; read them with %s.\n", first, MaxConversationText, mcp.ToolListConversation)
	}
}

// descriptionNotice tells the Turn that the description changed since the
// Turn before it, which was shown the revision before, or 0 for none (UI-Q5).
func descriptionNotice(texts []repository.TextRevision, before int) string {
	if before == 0 || texts[before-1].Description == texts[len(texts)-1].Description {
		return ""
	}
	return fmt.Sprintf("\nThe description of the Work Item was changed since the Turn before this one, last by %s; %s reads it as it is now.\n",
		authorText(describedBy(texts).Author), mcp.ToolGetWorkItem)
}

// WorkItem returns the Turn's Work Item (get_work_item).
func (ports turnPorts) WorkItem(ctx context.Context) (workitem.WorkItem, error) {
	item, err := ports.coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return workitem.WorkItem{}, fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	latest, described := item.Texts[len(item.Texts)-1], describedBy(item.Texts)
	return workitem.WorkItem{
		Reference: repository.WorkItemName(item.Number), Repository: item.Repository.Owner + "/" + item.Repository.Name, Workflow: item.Workflow,
		LinkedIssue: ports.coordinator.issueOf(item).Number, Title: latest.Title, Description: latest.Description,
		WrittenBy: authorText(described.Author), WrittenAt: described.At, Revision: len(item.Texts),
	}, nil
}

// Conversation returns the conversation of the Turn's Work Item
// (list_conversation, list_reviews).
func (ports turnPorts) Conversation(ctx context.Context) ([]workitem.Entry, error) {
	_, conversation, err := ports.coordinator.conversation(ctx, ports.turn.WorkItem, ports.turnSecrets()...)
	if err != nil {
		return nil, err
	}
	entries := make([]workitem.Entry, 0, len(conversation))
	for _, entry := range conversation {
		entries = append(entries, workitem.Entry{
			Position: entry.Position, Kind: strings.ToLower(string(entry.Kind)), Author: authorText(entry.Author), At: entry.At, Text: entry.text,
			ChangeProposal: entry.ChangeProposal, URL: entry.URL, Edited: entry.Edited, Deleted: entry.Deleted, Review: entry.Review,
		})
	}
	return entries, nil
}

// RecordMessage records what the Turn's agent said (integration.ConversationPorts).
func (ports turnPorts) RecordMessage(ctx context.Context, operation, text string, changeProposal int64) error {
	return ports.coordinator.recordMessage(ctx, ports.turn, operation, ports.coordinator.redact(text, ports.turnSecrets()...), changeProposal)
}

// RecordMessage records what the recovered Turn's agent said in a comment
// that reconciliation found, without the deployment's credentials; nobody holds
// those of the ended Turn any more.
func (ports recoveryPorts) RecordMessage(ctx context.Context, operation, text string, changeProposal int64) error {
	return ports.coordinator.recordMessage(ctx, ports.turn, operation, ports.coordinator.redact(text), changeProposal)
}

func (coordinator *Coordinator) recordMessage(ctx context.Context, turn Turn, operation, text string, changeProposal int64) error {
	return coordinator.Record(ctx, turn.WorkItem, repository.Entry{
		Kind: repository.EntryMessage, Author: repository.Person{Kind: repository.PersonAgent, Name: turn.Profile},
		Text: text, Operation: operation, Activation: turn.Activation, ChangeProposal: changeProposal,
	})
}

// RecordReview records the Review that the Turn's agent submitted
// (integration.ConversationPorts).
func (ports turnPorts) RecordReview(ctx context.Context, operation, text string, review repository.Review, changeProposal int64) error {
	return ports.coordinator.Record(ctx, ports.turn.WorkItem, ports.reviewEntry(operation, text, review, changeProposal))
}

// reviewEntry is the entry of a Review that the Turn's agent submits.
func (ports turnPorts) reviewEntry(operation, text string, review repository.Review, changeProposal int64) repository.Entry {
	return ports.coordinator.reviewEntry(ports.turn, operation, text, review, changeProposal, ports.turnSecrets()...)
}

// RecordReview records the Review that the recovered Turn's agent submitted in
// a native review that reconciliation found. The credentials of its Turn are no
// longer known, so only those of the deployment are left out.
func (ports recoveryPorts) RecordReview(ctx context.Context, operation, text string, review repository.Review, changeProposal int64) error {
	return ports.coordinator.Record(ctx, ports.turn.WorkItem, ports.coordinator.reviewEntry(ports.turn, operation, text, review, changeProposal))
}

// reviewEntry is the entry of the Review that the agent of turn gives now,
// without secrets.
func (coordinator *Coordinator) reviewEntry(turn Turn, operation, text string, review repository.Review, changeProposal int64, secrets ...string) repository.Entry {
	review = coordinator.redactedReview(review, secrets...)
	return repository.Entry{
		Kind: repository.EntryReview, Author: repository.Person{Kind: repository.PersonAgent, Name: turn.Profile}, At: coordinator.config.Now(),
		Text: coordinator.redact(text, secrets...), Operation: operation, Activation: turn.Activation, ChangeProposal: changeProposal, Review: &review,
	}
}

// confirmQuestions confirms that a question round was published, and records
// the round in the conversation. Both happen once for a round, however often
// the publication is confirmed.
func (coordinator *Coordinator) confirmQuestions(ctx context.Context, turn Turn, workItem, round string, source collaboration.Source) error {
	if err := coordinator.config.Repositories.Collaboration.ConfirmPublication(ctx, workItem, round, source); err != nil {
		return err
	}
	return coordinator.Record(ctx, workItem, repository.Entry{
		Kind: repository.EntryQuestions, Author: repository.Person{Kind: repository.PersonAgent, Name: turn.Profile},
		Operation: strings.TrimPrefix(round, "R"), Activation: turn.Activation, Round: round, URL: source.URL,
	})
}
