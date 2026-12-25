package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// The body of a Linked Issue is the description of its Work Item and, after
// it, what Omnigrex adds: a block between two markers, and the markers by which
// Omnigrex finds the Issue or its own earlier write. None of that is part of
// the description, and every write keeps what is there.
const (
	blockStart = "added"
	blockEnd   = "added:end"
	// createdOperation is the operation of the marker of an Issue that was
	// created for its Work Item.
	createdOperation = "issue"
	// maxAdded is how much of a body, in bytes, is left for what Omnigrex adds
	// when an agent writes the description.
	maxAdded = 4096

	collapsedStart = "<details>\n<summary>Original description of this Issue</summary>"
	collapsedEnd   = "</details>"
	collapsedCut   = "\n\n_Omnigrex cut this text to fit GitHub's limit._\n\n"
)

// addedBlock is the block with the blank lines before it, up to the end of the
// body when somebody removed its closing marker.
var addedBlock = regexp.MustCompile(`(?s)\s*<!-- omnigrex:v1 workflow=([^ >]+) operation=` + blockStart + ` -->.*?(?:<!-- omnigrex:v1 workflow=[^ >]+ operation=` + blockEnd + ` -->|\z)`)

// description is body without what Omnigrex adds to it.
func description(body string) string { return unmarked(addedBlock.ReplaceAllString(body, "")) }

// block renders the block of the Work Item workItem with parts, or "" without
// any.
func block(workItem string, parts ...string) (string, error) {
	content := githubapi.JoinBodyParts(parts...)
	if content == "" {
		return "", nil
	}
	return markedBlock(workItem, content)
}

func markedBlock(workItem, content string) (string, error) {
	start, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: blockStart})
	if err != nil {
		return "", err
	}
	end, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: blockEnd})
	if err != nil {
		return "", err
	}
	return githubapi.JoinBodyParts(start, content, end), nil
}

// addedTo is what Omnigrex added to body, to follow another description: its
// block and its other markers.
func addedTo(body string) (added string, markers []string) {
	added = strings.TrimSpace(addedBlock.FindString(body))
	for _, marker := range omnigrexMarker.FindAllString(addedBlock.ReplaceAllString(body, ""), -1) {
		markers = append(markers, strings.TrimSpace(marker))
	}
	return added, markers
}

// joinedBody is text followed by what Omnigrex adds to it. When that is over
// GitHub's limit, the quoted original description is cut as far as needed.
func joinedBody(text, added string, markers ...string) string {
	join := func(added string) string {
		return githubapi.JoinBodyParts(append([]string{text, added}, markers...)...)
	}
	body := join(added)
	excess := len(body) - githubapi.MaxPostedBodyLength
	start, end := strings.Index(added, collapsedStart)+len(collapsedStart), strings.LastIndex(added, collapsedEnd)
	if excess <= 0 || end < start {
		return body
	}
	quote := added[start:end]
	quote = strings.ToValidUTF8(quote[:max(0, len(quote)-excess-len(collapsedCut))], "")
	return join(added[:start] + quote + collapsedCut + added[end:])
}

// roomForAdded is marker with what stands in for the most that Omnigrex adds to
// a body, which a description has to leave room for.
func roomForAdded(marker string) string {
	return githubapi.JoinBodyParts(marker, strings.Repeat("-", maxAdded))
}

// writtenTitle and writtenDescription are a title and a description as Omnigrex
// writes them to an Issue. They are the person's own words, but nothing in them
// may read as an Omnigrex marker.
func writtenTitle(title string) string {
	return issueTitle(strings.TrimSpace(withoutMarkers(withoutControlCharacters(title))))
}

// ShowsTitle implements integration.Provider.
func (*Integration) ShowsTitle(title string) bool { return writtenTitle(title) != "" }

func writtenDescription(description string) string {
	return strings.TrimSpace(withoutMarkers(description))
}

// publicDescription is text as an Issue gets it: what an agent wrote is
// rendered as in a comment, where it mentions only the logins of live
// (decision 0093).
func publicDescription(text integration.IssueText, live mentionable) string {
	if text.Agent {
		return markdown(text.Public, live)
	}
	return writtenDescription(text.Public)
}

// IsTitle implements integration.Provider.
func (*Integration) IsTitle(text integration.IssueText, shown string) bool {
	return text.Is(shown, writtenTitle)
}

// IsDescription implements integration.Provider. An Issue shows what an agent
// wrote as publicDescription renders it, whichever mentions that kept live, or as
// it is where a person wrote the same. Saving an Issue on GitHub changes the ends
// of its lines, which makes no other text of it. Any other difference is an edit,
// also a zero-width space that breaks no mention.
func (*Integration) IsDescription(text integration.IssueText, shown string) bool {
	if text.Is(shown, func(description string) string { return writtenDescription(withoutControlCharacters(description)) }) {
		return true
	}
	if !text.Agent {
		return false
	}
	unmentioned := strings.TrimSpace(breakMentions(withoutControlCharacters(shown), nil))
	return unmentioned == strings.TrimSpace(markdown(text.Text, nil)) || unmentioned == strings.TrimSpace(markdown(text.Public, nil))
}

// shown is which of texts live is, by is, since updated, or live itself when it
// is none of them.
func shown(texts []integration.IssueText, live string, updated time.Time, is func(integration.IssueText, string) bool) integration.ShownText {
	for index, text := range slices.Backward(texts) {
		if is(text, live) {
			return integration.ShownText{Known: index + 1, Updated: updated}
		}
	}
	return integration.ShownText{Text: live, Updated: updated}
}

func (provider *Integration) shownTitle(titles []integration.IssueText, live githubapi.Issue) integration.ShownText {
	return shown(titles, stored(live.Title), live.UpdatedAt, provider.IsTitle)
}

func (provider *Integration) shownDescription(descriptions []integration.IssueText, live githubapi.Issue) integration.ShownText {
	return shown(descriptions, description(stored(live.Body)), live.UpdatedAt, provider.IsDescription)
}

// since is after, which the Issue shows once it was written, with the time of
// before, which it showed until then, when that is the same text: the write
// left it alone, so its time tells nothing of it.
func since(before, after integration.ShownText) integration.ShownText {
	if before.Known == after.Known && before.Text == after.Text {
		return before
	}
	return after
}

// explained is err with the status that GitHub answered, or why it answered
// none, which the client's own text leaves out. A person reads it.
func explained(err error) error {
	switch detail := githubapi.SafeFailureDiagnostics(err); {
	case detail.HTTPStatus >= http.StatusMultipleChoices:
		return fmt.Errorf("%w: GitHub answered %d %s", err, detail.HTTPStatus, http.StatusText(detail.HTTPStatus))
	case detail.Reason == "transport_failed" || detail.Reason == "deadline_exceeded":
		return fmt.Errorf("%w: GitHub gave no answer", err)
	}
	return err
}

// lasting marks a failure of mirroring that no retry can cure as
// integration.ErrPermanent (permanent), such as a comment on a locked Issue,
// which GitHub refuses as unprocessable, or on one that was transferred, and
// explains it.
func lasting(err error) error {
	if err == nil {
		return nil
	}
	err = explained(err)
	var apiError *githubapi.APIError
	switch {
	case errors.Is(err, githubapi.ErrOtherResource):
		return fmt.Errorf("%w: GitHub answers for another Issue, as after a transfer: %w", integration.ErrPermanent, err)
	case errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnprocessableEntity:
		return fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	return permanent(err)
}

// WriteIssue implements integration.Provider: it reads the Issue and changes
// what differs in one request, so a try after one whose response was lost
// changes nothing. It tells what GitHub answers that the Issue shows then, so an
// edit between the two requests is told too.
func (provider *Integration) WriteIssue(ctx context.Context, write integration.IssueWrite) (integration.WrittenIssue, error) {
	written, err := provider.writeIssue(ctx, write)
	return written, lasting(err)
}

func (provider *Integration) writeIssue(ctx context.Context, write integration.IssueWrite) (integration.WrittenIssue, error) {
	issue, err := provider.issue(ctx, "", write.WorkItem, 0)
	if err != nil {
		return integration.WrittenIssue{}, err
	}
	live, err := (&reads{provider: provider, credential: issue.credential, subject: write.WorkItem}).issue(ctx)
	if err != nil {
		return integration.WrittenIssue{}, err
	}
	existing := addedBlock.FindStringSubmatch(live.Body)
	takeover := write.Takeover && (existing == nil || existing[1] != write.WorkItem.ID)
	lacks := func(shown integration.ShownText, texts []integration.IssueText) bool {
		return takeover || shown.Known != 0 && shown.Known != len(texts)
	}
	titleBefore, descriptionBefore := provider.shownTitle(write.Titles, live), provider.shownDescription(write.Descriptions, live)
	var update githubapi.IssueUpdate
	if lacks(titleBefore, write.Titles) {
		title := writtenTitle(write.Titles[len(write.Titles)-1].Public)
		update.Title = &title
	}
	if lacks(descriptionBefore, write.Descriptions) {
		added, markers := addedTo(live.Body)
		if takeover {
			if added, err = markedBlock(write.WorkItem.ID, collapsedOriginal(description(stored(live.Body)))); err != nil {
				return integration.WrittenIssue{}, err
			}
		}
		latest, mentioned := write.Descriptions[len(write.Descriptions)-1], mentionable(nil)
		if latest.Agent {
			if mentioned, err = issue.mentionable(ctx); err != nil {
				return integration.WrittenIssue{}, err
			}
		}
		body := joinedBody(publicDescription(latest, mentioned), added, markers...)
		if len(body) > githubapi.MaxPostedBodyLength {
			return integration.WrittenIssue{}, fmt.Errorf("%w: the description takes %d bytes in the body of the Issue, over GitHub's limit of %d", integration.ErrPermanent, len(body), githubapi.MaxPostedBodyLength)
		}
		update.Body = &body
	}
	if closed := live.State == "closed"; write.Closed != nil && closed != *write.Closed {
		state := "open"
		if *write.Closed {
			state = "closed"
		}
		update.State = &state
	}
	if update != (githubapi.IssueUpdate{}) {
		target := issue.repository
		if live, err = provider.config.GitHub.UpdateIssue(ctx, issue.credential, target.Owner, target.Name, int(issue.number), update); err != nil {
			return integration.WrittenIssue{}, fmt.Errorf("update Issue #%d: %w", issue.number, err)
		}
	}
	return integration.WrittenIssue{
		Issue: write.WorkItem.Issue, Closed: live.State == "closed",
		Title: since(titleBefore, provider.shownTitle(write.Titles, live)), Description: since(descriptionBefore, provider.shownDescription(write.Descriptions, live)),
	}, nil
}

// collapsedOriginal quotes the body that an Issue had before it was linked in a
// collapsed section (UI-Q16).
func collapsedOriginal(original string) string {
	if strings.TrimSpace(original) == "" {
		return ""
	}
	return collapsedStart + "\n\n" + quoted(original) + "\n\n" + collapsedEnd
}

// CreateIssue implements integration.Provider: the Issue that an earlier try
// created is found by its marker (createdIssue).
func (provider *Integration) CreateIssue(ctx context.Context, creation integration.IssueCreation) (integration.WrittenIssue, error) {
	written, err := provider.createLinkedIssue(ctx, creation)
	return written, lasting(err)
}

func (provider *Integration) createLinkedIssue(ctx context.Context, creation integration.IssueCreation) (integration.WrittenIssue, error) {
	workItem := creation.WorkItem
	credential, err := provider.credential(ctx, workItem.Repository)
	if err != nil {
		return integration.WrittenIssue{}, err
	}
	target := issueOf{provider: provider, credential: credential, repository: workItem.Repository, noun: "Issue"}
	created, found, err := target.createdIssue(ctx, workItem.ID, creation.Asked)
	if err != nil {
		return integration.WrittenIssue{}, err
	}
	if !found {
		marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem.ID, OperationID: createdOperation})
		if err != nil {
			return integration.WrittenIssue{}, err
		}
		added, err := block(workItem.ID, origin(creation), provider.link(workItem))
		if err != nil {
			return integration.WrittenIssue{}, err
		}
		description, mentioned := creation.Descriptions[len(creation.Descriptions)-1], mentionable(nil)
		if description.Agent && creation.Parent.Number != 0 {
			target.number, target.workItemIssue = creation.Parent.Number, creation.Parent.Number
			// A source's Issue that is gone has nobody to mention.
			if mentioned, err = target.mentionable(ctx); err != nil && !errors.Is(lasting(err), integration.ErrPermanent) {
				return integration.WrittenIssue{}, err
			}
		}
		created, err = provider.config.GitHub.CreateIssue(ctx, credential, workItem.Repository.Owner, workItem.Repository.Name, githubapi.CreateIssueRequest{
			Title: writtenTitle(creation.Titles[len(creation.Titles)-1].Public), Body: githubapi.JoinBodyParts(publicDescription(description, mentioned), added),
			Labels: creation.Labels, Marker: marker,
		})
		if err != nil {
			return integration.WrittenIssue{}, fmt.Errorf("create the Issue: %w", err)
		}
	}
	return integration.WrittenIssue{
		Issue: Issue{ID: created.ID, Number: int64(created.Number)}, Title: provider.shownTitle(creation.Titles, created), Description: provider.shownDescription(creation.Descriptions, created),
		Closed: created.State == "closed",
	}, nil
}

// origin tells where a Work Item comes from that a Workflow created, or is "" for
// any other: the Issue of its Source Work Item, which GitHub links from there
// too, and, for a Started Work Item, a line for each Work Item it depends on
// (M7-Q40), which is shown and not enforced (M7-Q64).
func origin(creation integration.IssueCreation) string {
	if creation.Parent.Number == 0 {
		return ""
	}
	if !creation.Started {
		return fmt.Sprintf("Planned in #%d.", creation.Parent.Number)
	}
	lines := []string{fmt.Sprintf("Started from #%d.", creation.Parent.Number)}
	for _, dependency := range creation.DependsOn {
		lines = append(lines, fmt.Sprintf("Depends on %s.", nameOf(dependency)))
	}
	return strings.Join(lines, "\n")
}

// NestIssue implements integration.Provider. GitHub refuses an Issue that is a
// sub-issue already as it refuses one that cannot be one, so after a refusal the
// sub-issues of parent tell whether an earlier try nested it.
func (provider *Integration) NestIssue(ctx context.Context, workItem integration.WorkItemReference, parent repository.LinkedIssue) error {
	return lasting(provider.nestIssue(ctx, workItem, parent))
}

func (provider *Integration) nestIssue(ctx context.Context, workItem integration.WorkItemReference, parent repository.LinkedIssue) error {
	credential, err := provider.credential(ctx, workItem.Repository)
	if err != nil {
		return err
	}
	github, target := provider.config.GitHub, workItem.Repository
	refused := github.AddSubIssue(ctx, credential, target.Owner, target.Name, int(parent.Number), workItem.Issue.ID)
	if refused == nil {
		return nil
	}
	refused = fmt.Errorf("add Issue #%d as a sub-issue of Issue #%d: %w", workItem.Issue.Number, parent.Number, refused)
	var apiError *githubapi.APIError
	if !errors.As(refused, &apiError) || apiError.StatusCode != http.StatusUnprocessableEntity {
		return refused
	}
	nested, err := github.HasSubIssue(ctx, credential, target.Owner, target.Name, int(parent.Number), workItem.Issue.ID)
	if err != nil {
		return fmt.Errorf("read the sub-issues of Issue #%d: %w", parent.Number, err)
	}
	if nested {
		return nil
	}
	return refused
}

// ReadIssue implements integration.Provider.
func (provider *Integration) ReadIssue(ctx context.Context, repository repository.CodeRepository, number int64) (integration.ExistingIssue, error) {
	existing, err := provider.readIssue(ctx, repository, number)
	return existing, explained(err)
}

func (provider *Integration) readIssue(ctx context.Context, repository repository.CodeRepository, number int64) (integration.ExistingIssue, error) {
	if number <= 0 {
		return integration.ExistingIssue{}, integration.Unlinkable("an Issue has a positive number")
	}
	credential, err := provider.credential(ctx, repository)
	if err != nil {
		return integration.ExistingIssue{}, err
	}
	read, err := provider.config.GitHub.GetIssue(ctx, credential, repository.Owner, repository.Name, int(number))
	var apiError *githubapi.APIError
	unlinkable := func(format string, arguments ...any) (integration.ExistingIssue, error) {
		return integration.ExistingIssue{}, integration.Unlinkable(fmt.Sprintf(format, arguments...))
	}
	switch {
	case errors.Is(err, githubapi.ErrPullRequest):
		return unlinkable("#%d is a Pull Request", number)
	case errors.Is(err, githubapi.ErrOtherResource):
		return unlinkable("Issue #%d is not in %s any more", number, repository.FullName())
	case errors.As(err, &apiError) && (apiError.StatusCode == http.StatusNotFound || apiError.StatusCode == http.StatusGone):
		return unlinkable("Issue #%d does not exist in %s", number, repository.FullName())
	case err != nil:
		return integration.ExistingIssue{}, fmt.Errorf("read Issue #%d: %w", number, err)
	case read.State != "open":
		return unlinkable("Issue #%d is closed", number)
	}
	issue := Issue{ID: read.ID, Number: number}
	comments, err := (&reads{provider: provider, credential: credential, subject: integration.WorkItemReference{Repository: repository, Issue: issue}}).Comments(ctx)
	return integration.ExistingIssue{Issue: issue, Comments: comments}, err
}

// PostEntry implements integration.Provider: the Developer App comments on the
// Issue, or on the entry's Pull Request, once under the entry's key (comment).
// A Review is a comment too, and never a native review, which would claim a
// verdict that nobody gave on GitHub (UI-Q26).
func (provider *Integration) PostEntry(ctx context.Context, entry integration.MirroredEntry) error {
	issue, err := provider.issue(ctx, "", entry.WorkItem, entry.ChangeProposal)
	if err != nil {
		return lasting(err)
	}
	_, err = issue.comment(ctx, entry.WorkItem.ID, entry.Key, func(comments []githubapi.IssueComment) (string, error) {
		return issue.mirroredText(ctx, entry, comments)
	})
	return lasting(err)
}

// mirroredText is the text of the comment that mirrors entry: a question round
// or what an agent said, signed by the agent; the notice of a Human Handoff; or
// what a person said or did in Omnigrex (UI-Q17), a Review with its verdict and
// its inline comments, each after its file and lines.
func (issue issueOf) mirroredText(ctx context.Context, entry integration.MirroredEntry, comments []githubapi.IssueComment) (string, error) {
	marker, err := longestMarker(entry.WorkItem.ID)
	if err != nil {
		return "", err
	}
	signature := githubapi.RenderSignature(entry.Author.Name, entry.RoleDisplayName)
	switch {
	case entry.Kind == repository.EntryHandoff:
		return issue.handoffNotice(ctx, entry, marker, comments)
	case entry.Kind == repository.EntryQuestions:
		return boundedText(githubapi.RenderClarification(entry.Round, ""), signature, marker), nil
	case entry.Author.Kind == repository.PersonAgent:
		return boundedText(withoutMarkers(entry.Text), signature, marker), nil
	}
	head, text := "**"+displayName(entry.Author.Name)+"** in Omnigrex", ownWords(entry.Text)
	switch {
	case len(entry.Answers) != 0:
		text = answersText(entry.Round, entry.Answers)
	case entry.Kind == repository.EntryReview:
		head += " " + verdictText(entry.Review)
		text = reviewText(entry)
	}
	if text == "" {
		head += "."
	} else {
		head += ":"
	}
	text = githubapi.JoinBodyParts(head, text)
	return boundedText(text, issue.provider.link(entry.WorkItem), marker), nil
}

// ownWords is text as a person wrote it, without what reads as an Omnigrex
// marker or would not show.
func ownWords(text string) string {
	return strings.TrimSpace(withoutMarkers(readable(withoutMarkers(withoutControlCharacters(text)))))
}

// answersText is the text of answers to single questions of round. The
// questions go by the numbers that the comment with the round gives them, and
// a chosen option by its label, as that comment shows it.
func answersText(round collaboration.Round, answers []collaboration.QuestionAnswer) string {
	parts := []string{"Answers to " + round.Reference + ":"}
	var open []string
	for index, question := range round.Questions {
		number := strconv.Itoa(index + 1)
		at := slices.IndexFunc(answers, func(answer collaboration.QuestionAnswer) bool { return answer.QuestionID == question.ID })
		if at < 0 {
			open = append(open, number)
			continue
		}
		answered := "**Question " + number + ":**"
		for _, option := range question.Options {
			if option.ID == answers[at].Option {
				answered += " " + githubapi.CodeSpan(strings.TrimSpace(option.Label))
			}
		}
		parts = append(parts, answered, closeFence(ownWords(answers[at].Text)))
	}
	if len(open) != 0 {
		parts = append(parts, "**Left open:** question "+strings.Join(open, ", "))
	}
	return githubapi.JoinBodyParts(parts...)
}

// verdictText says what the author of review did, and at which commit, if any.
func verdictText(review repository.Review) string {
	verdict := map[string]string{
		definition.ReviewApproved: "approved", definition.ReviewChangesRequested: "requested changes", definition.ReviewCommented: "commented",
	}[review.Verdict]
	if review.Commit == "" {
		return verdict
	}
	return verdict + " at commit " + review.Commit
}

// reviewText is the text of a Review, and each of its inline comments after its
// file, on one line, and its lines.
func reviewText(entry integration.MirroredEntry) string {
	parts := []string{closeFence(ownWords(entry.Text))}
	for _, comment := range entry.Review.Comments {
		path := strings.Join(strings.Fields(withoutMarkers(withoutControlCharacters(comment.Path))), " ")
		parts = append(parts, githubapi.CodeSpan(path)+comment.Lines()+":", closeFence(ownWords(comment.Text)))
	}
	return githubapi.JoinBodyParts(parts...)
}

// boundedText is text and then footer, with text truncated visibly when they
// would not fit GitHub's limit beside the marker. A code block that text, or the
// cut, leaves open ends before the notice of the cut and the footer.
func boundedText(text, footer, marker string) string {
	rest := githubapi.JoinBodyParts(footer, marker)
	closed := closeFence(text)
	if len(githubapi.JoinBodyParts(closed, rest)) > githubapi.MaxPostedBodyLength {
		cut, room := text, githubapi.MaxPostedBodyLength-len(githubapi.JoinBodyParts(truncationNotice, rest))-len("\n\n")
		for len(closed) > room {
			cut = strings.ToValidUTF8(cut[:max(0, min(len(cut), room)-(len(closed)-len(cut)))], "")
			closed = closeFence(cut)
		}
		closed = githubapi.JoinBodyParts(closed, truncationNotice)
	}
	return githubapi.JoinBodyParts(closed, footer)
}

// displayName renders the display name of a person as plain text on one line,
// which forms no Markdown and mentions nobody (UI-Q43).
func displayName(name string) string {
	return breakMentions(githubapi.EscapeSignatureDisplayName(strings.Join(strings.Fields(withoutControlCharacters(name)), " ")), nil)
}

// link links the Work Item in the Omnigrex UI, or is "" when the UI has no
// address (UI-Q43).
func (provider *Integration) link(workItem integration.WorkItemReference) string {
	if provider.config.UIAddress == "" {
		return ""
	}
	name := repository.WorkItemName(workItem.Number)
	return fmt.Sprintf("[%s in Omnigrex](%s/work-items/%s)", name, strings.TrimRight(provider.config.UIAddress, "/"), name)
}

// handoffText starts the notice of a Human Handoff, and outputLeftOut follows it
// when the agent's output does not fit.
const (
	handoffText   = "Omnigrex stopped working on this Issue and needs a human. Resolve the cause, then add the label `" + resumeLabel + "` to resume."
	outputLeftOut = "The agent's output does not fit in this comment and is left out. It stays in Omnigrex."
)

// handoffNotice is the notice of a Human Handoff with its cause and what the
// agent that caused it reported, rendered as a github_comment renders them
// (renderComment). An output that does not fit gives way to its summary and a
// note.
func (issue issueOf) handoffNotice(ctx context.Context, entry integration.MirroredEntry, marker string, comments []githubapi.IssueComment) (string, error) {
	request := integration.ActionRequest{
		Kind: ActionComment, WorkItem: entry.WorkItem, Value: handoffText, IncludeHandoffCause: true, IncludeAgentOutput: true, Context: entry.Handoff,
	}
	var live mentionable
	if strings.TrimSpace(entry.Handoff.RedactedOutput) != "" {
		participants, err := issue.participants(ctx, comments)
		if err != nil {
			return "", err
		}
		live = participants
	}
	notice, err := renderComment(request, marker, live)
	var tooLarge definition.OutputTooLargeError
	if errors.As(err, &tooLarge) {
		request.Value, request.Context.RedactedOutput = githubapi.JoinBodyParts(handoffText, outputLeftOut), ""
		return renderComment(request, marker, nil)
	}
	return notice, err
}

// MirroringAdvice implements integration.Provider.
func (*Integration) MirroringAdvice(lane repository.MirrorLane, linked bool) string {
	switch {
	case lane == repository.MirrorReviews:
		return "Check that the Pull Request is not locked, and that the Omnigrex Developer App may write Issues and Pull requests in the repository. What was not posted stays only in Omnigrex, and the next Review is posted again."
	case lane == repository.MirrorConversation:
		return "Check that the Issue still exists and is not locked, and that the Omnigrex Developer App may write Issues in the repository. What was not posted stays only in Omnigrex, and the next entry is posted again."
	case linked:
		return "Check that the Issue still exists, and that the Omnigrex Developer App may write Issues in the repository. Then change the title or the description here, which writes them to the Issue again."
	default:
		return "Check that the repository has Issues turned on, and that the Omnigrex Developer App may write them. Then create the Issue again here."
	}
}
