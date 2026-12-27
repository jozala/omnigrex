package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// publishOutcome is the one outcome of a repository_publish Stage (M7-Q54).
const publishOutcome = "published"

// PublishState is the GitHub provider's evaluation state of a
// repository_publish activation (integration.Evaluation.State) as it
// writes its plan: the Side Pull Request it opened or updated, the head it
// pushed, the plan revision it wrote, the base branch the Side Pull Request
// targets, and, between the two steps of a write (writePlan), the commit
// it recorded. Its zero value is an activation that wrote nothing yet.
type PublishState struct {
	PullRequest int64  `json:"pull_request,omitempty"`
	Head        string `json:"head,omitempty"`
	Revision    int    `json:"revision,omitempty"`
	Base        string `json:"base,omitempty"`
	// Opened records that the activation opened the Side Pull Request,
	// rather than adding a commit to one that was open.
	Opened bool `json:"opened,omitempty"`
	// Parent is the head of the open Side Pull Request on which the
	// activation added its commit, "" when it opened the Side Pull Request
	// or added nothing: until GitHub reports the new head, it may still
	// report this one, which the Stage waits out for publishLagPolls
	// polls, counting them in LagPolls.
	Parent   string `json:"parent,omitempty"`
	LagPolls int    `json:"lag_polls,omitempty"`
	// Pending is the commit of the plan that the activation created and
	// recorded before any branch points at it, and PendingParent the
	// commit it was created on: the head of the open Side Pull Request
	// PullRequest, or, with PullRequest 0, the default branch's head, at
	// which a new branch is created. A later poll moves the branch to it,
	// and it then becomes Head (M7-Q54). Until then it is recorded only in
	// the state, since the head an activation records never changes once
	// set (repository.ChecksEvaluation.ProviderHead); this activation and
	// every later one trust it, the later ones through
	// integration.Publication.States.
	Pending       string `json:"pending,omitempty"`
	PendingParent string `json:"pending_parent,omitempty"`
	// Path is the path of the plan's file, and Linked records that the
	// comment on the Issue that links the Side Pull Request PullRequest
	// was posted.
	Path   string `json:"path,omitempty"`
	Linked bool   `json:"linked,omitempty"`
}

// publishLagPolls is how many polls after it added a commit to its open
// Side Pull Request the Stage waits while GitHub still reports the head it
// wrote onto, about two minutes at the 15-second poll: GitHub updates a
// Pull Request after a push within seconds, so a head that stays there
// longer is one someone reset the branch to. The state counts polls rather
// than holding a time, so the wait follows the coordinator's poll clock.
const publishLagPolls = 8

// recoverSidePullRequest is how a human recovers from a Side Pull Request
// that the Stage cannot build on or merge.
const recoverSidePullRequest = " Close the Side Pull Request and resume to publish the plan anew from the default branch, or merge it yourself and resume;" +
	" a resume publishes the plan anew if what you merged differs from it."

// sidePullRequestOperation is the operation of the marker of the Side Pull
// Requests of the repository_publish Stage stage: their own marker, beside
// the Work Item's, which no Change Proposal carries (M7-Q54).
func sidePullRequestOperation(stage string) string { return "publish-" + stage }

// sidePullRequestLinkOperation is the operation of the marker of the comment
// on the Work Item's Issue that links the Side Pull Request number, posted
// once for each Side Pull Request (M7-Q54).
func sidePullRequestLinkOperation(number int64) string {
	return "side-pull-request-" + strconv.FormatInt(number, 10)
}

// evaluatePublish evaluates an activation of the repository_publish Stage
// stage (M7-Q43, Q54). It writes the plan of the request's Publication,
// byte for byte, to the Stage's path with its message, with the Developer
// App, on the Stage's own branch (SidePullRequestBranch): as a commit on
// the open Side Pull Request of that branch, never rewriting it, or, when
// none is open, on the branch created again from the default branch's
// head, from which it opens a Side Pull Request with the Stage's own marker
// and no closing reference. It writes in two polls (writePlan): it creates
// the commit through the git data API and records it, and only a later
// poll points the branch at it, so the branch can hold no commit of the
// Stage's that the Stage did not record. A comment on the Issue links each
// Side Pull Request. It then reads the Side Pull Request (openAtHead),
// which must be open at the head it pushed or merged there. One already
// merged at that head is published (with merge, once it deletes the
// branch) without waiting for checks. Otherwise, without merge, it
// decides published; with merge, it waits, polling, for the required
// checks of the default branch on the head it pushed and for GitHub's
// mergeability, merges only that head with the Stage's method, deletes the
// branch, and decides published.
//
// Every write is repeatable: a poll after a lost response creates another
// commit, which no branch reaches, finds the branch at the recorded commit
// or the open Side Pull Request, writes no file that already holds the
// plan, and posts the linking comment once by its marker. A plan the
// default branch already holds at the path is published without a Side
// Pull Request.
//
// A Work Item without the plan, an invalid path or message, a write, Pull
// Request, or merge that GitHub refused, failed checks, a conflict, and a
// Side Pull Request that someone else closed, merged at another head,
// retargeted, or pushed to before the Stage published the plan through it,
// with or without merge, hand off with cause PUBLISH_REFUSED. A read or
// write that failed for now waits for the next poll, and a deadline that
// passes first hands off with cause PUBLISH_TIMED_OUT.
func (provider *Integration) evaluatePublish(ctx context.Context, request integration.EvaluationRequest, stage definition.Stage) integration.Evaluation {
	evaluation := publishEvaluation{request: request, stage: stage}
	// The state is decoded first, so that every evaluation, even one that
	// waits for a read the coordinator could not make, records the head the
	// activation pushed again rather than clearing it from Publication.Pushed.
	if err := json.Unmarshal(orEmpty(request.State), &evaluation.state); err != nil {
		return evaluation.handOff("The publication state of the activation is not the GitHub provider's.")
	}
	if request.Unread != 0 {
		unread := "the read of the plan to publish"
		if request.Unread == integration.UnreadDefinitionSnapshot {
			unread = "the read of " + unreadRead(request.Unread)
		}
		return evaluation.wait(unread, errors.New("the coordinator could not read what the Stage needs"))
	}
	subject, err := inRepository(request.WorkItem)
	if err != nil {
		return evaluation.handOff("The Work Item has no GitHub repository.")
	}
	evaluation.subject = subject
	credential, err := provider.credential(ctx, subject.Repository)
	if err != nil {
		return evaluation.wait("the read of the credential of the Developer App", err)
	}
	if evaluation.state.Head == "" {
		written, decided := provider.writePlan(ctx, evaluation, credential)
		if decided != nil {
			return *decided
		}
		evaluation.state = written
	}
	link := ""
	if !evaluation.state.Linked {
		posted, decided := provider.linkSidePullRequest(ctx, evaluation, credential)
		if decided != nil {
			return *decided
		}
		link, evaluation.state.Linked = posted, true
	}
	evaluated := provider.finishPublish(ctx, evaluation, credential)
	if link != "" {
		evaluated.Message, evaluated.MessageKey = link, sidePullRequestLinkOperation(evaluation.state.PullRequest)
	}
	return evaluated
}

// finishPublish evaluates the open Side Pull Request that holds the plan and
// is linked from the Issue (evaluatePublish).
func (provider *Integration) finishPublish(ctx context.Context, evaluation publishEvaluation, credential string) integration.Evaluation {
	pullRequest, decided := provider.openAtHead(ctx, evaluation, credential)
	if decided != nil {
		return *decided
	}
	if Publish(evaluation.stage).Merge == nil {
		return evaluation.decide(evaluation.publishedSummary(""))
	}
	return provider.mergeSidePullRequest(ctx, evaluation, credential, pullRequest)
}

// orEmpty is state, or an empty JSON object for none.
func orEmpty(state json.RawMessage) json.RawMessage {
	if len(state) == 0 {
		return json.RawMessage(`{}`)
	}
	return state
}

// writePlan writes the plan of the activation's Publication into a Side
// Pull Request (evaluatePublish) and links it from the Issue, and returns
// the state that records it, or the evaluation that ends or postpones the
// poll instead. It writes in two steps, each in its own poll: it creates
// the plan's commit without moving a branch and records it as the state's
// Pending, and a later poll moves the branch to that commit, without force,
// or creates the branch at it. The Stage thus builds on, waits for, and
// merges only heads that it recorded, its Publication's Pushed and its
// Pending, and refuses every other head: a lost response leaves at most a
// commit that no branch reaches, or the branch at the recorded commit.
func (provider *Integration) writePlan(ctx context.Context, evaluation publishEvaluation, credential string) (PublishState, *integration.Evaluation) {
	request, stage, subject := evaluation.request, evaluation.stage, evaluation.subject
	target, github := subject.Repository, provider.config.GitHub
	settings := Publish(stage)
	stop := func(decided integration.Evaluation) (PublishState, *integration.Evaluation) {
		return PublishState{}, &decided
	}
	publication := request.Publication
	if publication == nil {
		detail := "The Work Item has no plan to publish: it holds no plan revision of its own."
		if settings.Document == definition.DocumentPinnedPlan {
			detail = "The Work Item has no plan to publish: it pins no plan, since no Dispatcher started it under one."
		}
		return stop(evaluation.handOff(detail))
	}
	values := map[string]string{
		placeholderWorkItem: branchName(subject.Number),
		placeholderRevision: strconv.Itoa(publication.Revision),
	}
	if publication.Source.Number != 0 {
		values[placeholderSourceWorkItem] = branchName(publication.Source.Number)
	}
	path, err := renderPublishTemplate(settings.Path, values)
	if err == nil {
		if reason := validPublishPath(path); reason != "" {
			err = errors.New(reason)
		}
	}
	if err != nil {
		return stop(evaluation.handOff(fmt.Sprintf("The path %s of the Stage %s is invalid for this Work Item: %v.", Sanitize(settings.Path), stage.Name(), err)))
	}
	message, err := renderPublishTemplate(settings.Message, values)
	if err != nil {
		return stop(evaluation.handOff(fmt.Sprintf("The message of the Stage %s is invalid for this Work Item: %v.", stage.Name(), err)))
	}
	write := planWrite{provider: provider, credential: credential, branch: SidePullRequestBranch(subject.Number, stage.Name()), path: path, message: message, text: []byte(publication.Text)}
	defaultBranch, err := github.ResolveDefaultBranch(ctx, credential, target.Owner, target.Name)
	if err != nil {
		return stop(evaluation.waitOrRefused("the read of the default branch", err))
	}
	open, decided := provider.openSidePullRequest(ctx, evaluation, credential, write.branch)
	if decided != nil {
		return stop(*decided)
	}
	state := evaluation.state
	state.Revision, state.Base = publication.Revision, defaultBranch.Name
	evaluation = evaluation.with(state)
	if open != nil {
		if open.Base.Ref != defaultBranch.Name {
			return stop(evaluation.handOff(fmt.Sprintf("The Side Pull Request #%d targets %s instead of the default branch %s.", open.Number, Sanitize(open.Base.Ref), Sanitize(defaultBranch.Name))))
		}
		state, decided = write.onOpen(ctx, evaluation, open)
	} else {
		state, decided = write.onNewBranch(ctx, evaluation, defaultBranch)
	}
	if decided != nil {
		return stop(*decided)
	}
	state.Path, state.Linked = path, false
	return state, nil
}

// linkSidePullRequest posts the comment on the Work Item's Issue that links
// the Side Pull Request of the state, once by its marker, and returns its
// text, which the conversation alone holds without a Linked Issue, or the
// evaluation that postpones or ends the poll instead, which records the state
// with the head the activation pushed, so the next poll posts it again without
// writing anew.
func (provider *Integration) linkSidePullRequest(ctx context.Context, evaluation publishEvaluation, credential string) (string, *integration.Evaluation) {
	subject, state := evaluation.subject, evaluation.state
	noun := subjectNoun(subject)
	link := fmt.Sprintf("Omnigrex opened the Side Pull Request #%d, which publishes the plan of this %s to `%s` from the Stage `%s`. It is not this %s's Change Proposal.",
		state.PullRequest, noun, state.Path, evaluation.stage.Name(), noun)
	if !linked(subject) {
		return link, nil
	}
	issue := issueOf{provider: provider, credential: credential, repository: subject.Repository, number: subject.Issue.Number, workItemIssue: subject.Issue.Number, noun: "Issue"}
	posted, err := issue.comment(ctx, evaluation.request.WorkItem.ID, sidePullRequestLinkOperation(state.PullRequest), fixedText(link))
	if err != nil {
		decided := evaluation.waitOrRefused("the posting of the comment that links the Side Pull Request", err)
		return "", &decided
	}
	return posted, nil
}

// planWrite is the write of a plan's text to path with message on branch
// with the Developer App's credential (writePlan).
type planWrite struct {
	provider              *Integration
	credential            string
	branch, path, message string
	text                  []byte
}

// trusted reports whether head is one that the Stage recorded: a head
// that an activation of the Stage recorded (integration.Publication.Pushed),
// or a commit that this or an earlier activation created and recorded
// before a branch pointed at it (PublishState.Pending, in
// integration.Publication.States), which a response lost at the deadline
// may have left the branch at.
func trusted(evaluation publishEvaluation, head string) bool {
	if head == "" {
		return false
	}
	publication := evaluation.request.Publication
	if head == evaluation.state.Pending || slices.Contains(publication.Pushed, head) {
		return true
	}
	return slices.ContainsFunc(publication.States, func(recorded json.RawMessage) bool {
		var earlier PublishState
		return json.Unmarshal(recorded, &earlier) == nil && earlier.Pending == head
	})
}

// refuseHead hands off for the Side Pull Request number at head, which the
// Stage did not record.
func refuseHead(evaluation publishEvaluation, number int, head string) *integration.Evaluation {
	decided := evaluation.handOff(fmt.Sprintf("The Side Pull Request #%d is at %s, which no activation of the Stage %s recorded, and the Stage builds on and merges only what it recorded."+recoverSidePullRequest,
		number, Sanitize(head), evaluation.stage.Name()))
	return &decided
}

// onOpen writes onto the open Side Pull Request open, whose head the Stage
// must have recorded. With the activation's commit recorded for that Side
// Pull Request, it moves the branch to it, or finds the branch there; with
// none, it records the plan's commit on the head, unless the head holds
// the plan already. A branch that moved to another head the Stage recorded
// since, as a stale list of Pull Requests shows, gets the commit rebuilt on
// it; one that moved anywhere else hands off.
func (write planWrite) onOpen(ctx context.Context, evaluation publishEvaluation, open *githubapi.PullRequest) (PublishState, *integration.Evaluation) {
	state, head := evaluation.state, open.Head.SHA
	if !trusted(evaluation, head) {
		return state, refuseHead(evaluation, open.Number, head)
	}
	number := int64(open.Number)
	switch {
	case state.Pending != "" && head == state.Pending:
		// A poll whose response was lost already pointed the branch at it.
		return state.pushedPending(number), nil
	case state.Pending != "" && state.PullRequest == number:
		target := write.provider.config.GitHub
		repository := evaluation.subject.Repository
		err := target.UpdateBranch(ctx, write.credential, repository.Owner, repository.Name, write.branch, state.Pending)
		switch {
		case err == nil:
			return state.pushedPending(number), nil
		case githubapi.NotFastForward(err):
			moved, read := target.ResolveBranchHead(ctx, write.credential, repository.Owner, repository.Name, write.branch)
			if read != nil {
				decided := evaluation.waitOrRefused("the read of the branch "+write.branch, read)
				return state, &decided
			}
			if !trusted(evaluation, moved) {
				decided := evaluation.handOff(fmt.Sprintf("Someone pushed onto the branch %s while the Stage wrote the plan: it is at %s, which no activation of the Stage recorded, not at %s, the head the Stage built on."+recoverSidePullRequest,
					write.branch, Sanitize(moved), state.PendingParent))
				return state, &decided
			}
			head = moved
		default:
			decided := evaluation.waitOrRefused(fmt.Sprintf("the update of the branch %s to %s", write.branch, state.Pending), err)
			return state, &decided
		}
	}
	held, err := fileAt(ctx, write.provider.config.GitHub, write.credential, evaluation.subject.Repository, write.path, head)
	if err != nil {
		decided := evaluation.waitOrRefused(fmt.Sprintf("the read of %s at %s", Sanitize(write.path), head), err)
		return state, &decided
	}
	if held != nil && bytes.Equal(held, write.text) {
		// The head holds the plan already, so nothing is written.
		state.PullRequest, state.Head, state.Opened, state.Pending, state.PendingParent = number, head, false, "", ""
		return state, nil
	}
	return write.pend(ctx, evaluation, head, number)
}

// sidePullRequestBody is the visible body of a Side Pull Request that
// publishes the plan revision of the state to path: it names the Work Item
// and closes nothing (M7-Q54).
func sidePullRequestBody(evaluation publishEvaluation, path string) string {
	workItem := repository.WorkItemName(evaluation.subject.Number)
	named, closes := workItem, workItem
	if linked(evaluation.subject) {
		named, closes = fmt.Sprintf("%s, the Work Item of #%d,", workItem, evaluation.subject.Issue.Number), "the Issue"
	}
	return fmt.Sprintf("Omnigrex publishes revision P%d of the plan of %s to `%s` from the Stage `%s`.\n\n"+
		"This Side Pull Request is not the Change Proposal of %s: merging it publishes the plan and does not close %s.",
		evaluation.state.Revision, named, path, evaluation.stage.Name(), workItem, closes)
}

// onNewBranch writes the plan when no Side Pull Request is open: the
// default branch that holds it already is published without one;
// otherwise it records the plan's commit on the default branch's head and,
// on a later poll, creates the branch at that commit, deleting the branch
// that a merged or closed Side Pull Request left, and opens the Side Pull
// Request from it.
func (write planWrite) onNewBranch(ctx context.Context, evaluation publishEvaluation, defaultBranch githubapi.DefaultBranch) (PublishState, *integration.Evaluation) {
	state := evaluation.state
	target, repository := write.provider.config.GitHub, evaluation.subject.Repository
	held, err := fileAt(ctx, target, write.credential, repository, write.path, defaultBranch.CommitSHA)
	if err != nil {
		decided := evaluation.waitOrRefused(fmt.Sprintf("the read of %s on the default branch", Sanitize(write.path)), err)
		return state, &decided
	}
	if held != nil && bytes.Equal(held, write.text) {
		// The default branch holds the plan already, so there is nothing
		// to open or merge; a recorded commit stays unreached.
		state.PullRequest, state.Pending, state.PendingParent = 0, "", ""
		decided := evaluation.with(state).decide(fmt.Sprintf("The default branch %s at %s already holds revision P%d of the plan at %s, so no Side Pull Request was opened.",
			Sanitize(defaultBranch.Name), defaultBranch.CommitSHA, state.Revision, Sanitize(write.path)))
		return state, &decided
	}
	if state.Pending == "" || state.PullRequest != 0 {
		return write.pend(ctx, evaluation, defaultBranch.CommitSHA, 0)
	}
	// The branch of a Side Pull Request that was merged or closed, or of a
	// poll whose write was cut off before it opened one, is created again
	// at the recorded commit, whose parent is a head of the default branch.
	// A branch that a poll whose response was lost created at that commit
	// is created again too: its deletion closes a Side Pull Request that
	// the poll opened and a stale list of Pull Requests does not show yet.
	_, err = target.ResolveBranchHead(ctx, write.credential, repository.Owner, repository.Name, write.branch)
	switch {
	case err == nil || NotFound(err):
		if err == nil {
			if err := target.DeleteBranch(ctx, write.credential, repository.Owner, repository.Name, write.branch); err != nil && !githubapi.BranchMissing(err) {
				decided := evaluation.waitOrRefused("the deletion of the earlier branch "+write.branch, err)
				return state, &decided
			}
		}
		if err := target.CreateBranch(ctx, write.credential, repository.Owner, repository.Name, write.branch, state.Pending); err != nil {
			decided := evaluation.waitOrRefused("the creation of the branch "+write.branch, err)
			if githubapi.BranchExists(err) {
				decided = write.provider.existingBranch(ctx, evaluation, write.credential, write.branch, err)
			}
			return state, &decided
		}
	default:
		decided := evaluation.waitOrRefused("the read of the branch "+write.branch, err)
		return state, &decided
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: evaluation.request.WorkItem.ID, OperationID: sidePullRequestOperation(evaluation.stage.Name())})
	if err != nil {
		decided := evaluation.handOff(fmt.Sprintf("The marker of the Side Pull Request cannot be rendered: %v.", err))
		return state, &decided
	}
	opened, err := target.OpenSidePullRequest(ctx, write.credential, repository.Owner, repository.Name, githubapi.SidePullRequestRequest{
		Title: title(write.message), Body: sidePullRequestBody(evaluation, write.path), Head: write.branch, Base: defaultBranch.Name, Marker: marker,
	})
	if err != nil {
		// A Pull Request that an earlier try opened is found open by the
		// next poll, at the recorded commit.
		decided := evaluation.waitOrRefused("the opening of the Side Pull Request from "+write.branch, err)
		return state, &decided
	}
	return state.pushedPending(int64(opened.Number)), nil
}

// pend creates the plan's commit on parent, the head of the open Side Pull
// Request number or, with number 0, the default branch's head, and ends the
// poll with it recorded as Pending: the next poll points the branch at it.
func (write planWrite) pend(ctx context.Context, evaluation publishEvaluation, parent string, number int64) (PublishState, *integration.Evaluation) {
	state := evaluation.state
	repository := evaluation.subject.Repository
	commit, err := write.provider.config.GitHub.CreateFileCommit(ctx, write.credential, repository.Owner, repository.Name, githubapi.CommitFileRequest{
		Parent: parent, Path: write.path, Message: write.message, Content: write.text,
	})
	if err != nil {
		decided := evaluation.waitOrRefused(fmt.Sprintf("the creation of the plan's commit on %s", parent), err)
		return state, &decided
	}
	state.PullRequest, state.Pending, state.PendingParent, state.Opened = number, commit, parent, false
	decided := evaluation.with(state).waitOr(fmt.Sprintf("The plan could not be published within %s: the Stage created its commit %s but did not point the branch %s at it before the deadline.",
		evaluation.stage.Deadline(), commit, write.branch), nil)
	return state, &decided
}

// pushedPending is the state once the branch of the Side Pull Request
// number points at Pending, which becomes the head the activation pushed.
// On a Side Pull Request that was open already, GitHub may still report
// the head the commit was created on for a while (openAtHead);
// one created on the default branch's head (PullRequest 0) was opened by
// the activation.
func (state PublishState) pushedPending(number int64) PublishState {
	state.Parent, state.Opened = state.PendingParent, false
	if state.PullRequest == 0 {
		state.Parent, state.Opened = "", true
	}
	state.PullRequest, state.Head = number, state.Pending
	state.Pending, state.PendingParent = "", ""
	return state
}

// existingBranch is the evaluation after GitHub refused to create branch
// because a reference exists, err: a branch of that name, which a
// concurrent poll may have created, waits for the next poll, which finds
// it at the recorded commit or creates it again; with no such
// branch, the name conflicts with another branch, which git cannot hold
// beside it, such as omnigrex/publish or omnigrex/publish/w-<number>,
// and it hands off.
func (provider *Integration) existingBranch(ctx context.Context, evaluation publishEvaluation, credential, branch string, err error) integration.Evaluation {
	target := evaluation.subject.Repository
	_, read := provider.config.GitHub.ResolveBranchHead(ctx, credential, target.Owner, target.Name, branch)
	switch {
	case read == nil:
		return evaluation.wait("the creation of the branch "+branch, err)
	case NotFound(read):
		return evaluation.handOff(fmt.Sprintf("GitHub refused to create the branch %s of the Stage %s because another branch's name conflicts with it, such as a branch named by a prefix of it, "+
			"which git cannot hold beside it. Rename or delete that branch and resume.", branch, evaluation.stage.Name()))
	}
	return evaluation.waitOrRefused("the read of the branch "+branch, read)
}

// openSidePullRequest returns the open Side Pull Request of branch, which
// the Developer App opened with the Stage's marker, or nil when none is
// open. An open Pull Request of the branch that is not one hands off, since
// the Stage never writes onto a branch another Pull Request uses.
func (provider *Integration) openSidePullRequest(ctx context.Context, evaluation publishEvaluation, credential, branch string) (*githubapi.PullRequest, *integration.Evaluation) {
	target, github := evaluation.subject.Repository, provider.config.GitHub
	developer, err := provider.developerLogin(ctx)
	if err != nil {
		decided := evaluation.wait("the read of the login of the Developer App", err)
		return nil, &decided
	}
	pullRequests, err := github.ListPullRequests(ctx, credential, target.Owner, target.Name, githubapi.ListPullRequestsRequest{Head: branch})
	if err != nil {
		decided := evaluation.waitOrRefused("the read of the Pull Requests of the branch "+branch, err)
		return nil, &decided
	}
	operation := sidePullRequestOperation(evaluation.stage.Name())
	for index := range pullRequests {
		pullRequest := &pullRequests[index]
		if pullRequest.State != "open" || pullRequest.Merged || pullRequest.Head.Ref != branch {
			continue
		}
		base := pullRequest.Base.Repository
		if !strings.EqualFold(pullRequest.User.Login, developer) || base == nil || base.ID != target.ID ||
			!slices.ContainsFunc(githubapi.ParseMarkers(pullRequest.Body), func(marker githubapi.Marker) bool {
				return marker.WorkflowID == evaluation.request.WorkItem.ID && marker.OperationID == operation
			}) {
			decided := evaluation.handOff(fmt.Sprintf("The branch %s of the Stage %s is the head of Pull Request #%d, which is not its Side Pull Request.", branch, evaluation.stage.Name(), pullRequest.Number))
			return nil, &decided
		}
		return pullRequest, nil
	}
	return nil, nil
}

// fileAt is the content of the file at path in the commit sha, or nil when
// the commit has no such file.
func fileAt(ctx context.Context, github GitHub, credential string, target Repository, path, sha string) ([]byte, error) {
	content, err := github.FetchRepositoryFile(ctx, credential, target.Owner, target.Name, path, sha)
	if NotFound(err) {
		return nil, nil
	}
	if err == nil && content == nil {
		content = []byte{}
	}
	return content, err
}

// title is the title of a Side Pull Request: the first line of its commit
// message.
func title(message string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(message), "\n")
	return bounded(strings.TrimSpace(first), 256)
}

// openAtHead reads the Side Pull Request of a repository_publish activation
// once it wrote its plan (evaluatePublish) and returns it when it is open
// at the head the activation pushed, so the Stage decides published or
// merges only then; otherwise it returns the evaluation that ends or
// postpones the poll. A Side Pull Request merged at that head, by a merge
// whose response an earlier poll lost or by a human, also between the
// Stage's read of the open Side Pull Requests and its write, publishes; one
// merged at another head, closed, retargeted, or at another head hands off,
// and one that GitHub still reports at the head the Stage wrote onto is
// waited out.
func (provider *Integration) openAtHead(ctx context.Context, evaluation publishEvaluation, credential string) (githubapi.PullRequest, *integration.Evaluation) {
	stage, state := evaluation.stage, evaluation.state
	target := evaluation.subject.Repository
	number := fmt.Sprintf("Side Pull Request #%d", state.PullRequest)
	stop := func(decided integration.Evaluation) (githubapi.PullRequest, *integration.Evaluation) {
		return githubapi.PullRequest{}, &decided
	}
	pullRequest, err := provider.config.GitHub.GetPullRequest(ctx, credential, target.Owner, target.Name, int(state.PullRequest))
	if err != nil {
		return stop(evaluation.waitOrRefused("the read of "+number, err))
	}
	switch {
	case pullRequest.Merged && pullRequest.Head.SHA == state.Head:
		if Publish(stage).Merge == nil {
			return stop(evaluation.decide(evaluation.publishedSummary(fmt.Sprintf("%s was merged at %s into %s", number, state.Head, Sanitize(state.Base)))))
		}
		return stop(provider.deleteSideBranch(ctx, evaluation, credential, pullRequest.Head.Ref, false))
	case pullRequest.Merged:
		return stop(evaluation.handOff(fmt.Sprintf("%s was merged at %s, not at %s, the head the Stage pushed.", number, Sanitize(pullRequest.Head.SHA), state.Head)))
	case pullRequest.State != "open":
		return stop(evaluation.handOff(fmt.Sprintf("%s was closed before the Stage published the plan through it; resume to publish the plan anew in a new Side Pull Request.", number)))
	case state.Parent != "" && pullRequest.Head.SHA == state.Parent && state.LagPolls < publishLagPolls:
		// GitHub reports the head of a Pull Request after a push with a
		// delay, so it may still report the head the Stage wrote onto.
		state.LagPolls++
		return stop(evaluation.with(state).waitOr(fmt.Sprintf("GitHub did not report %s, the head the Stage pushed, as the head of %s within %s.", state.Head, number, stage.Deadline()), nil))
	case pullRequest.Head.SHA != state.Head:
		return stop(evaluation.handOff(fmt.Sprintf("The head of %s moved from %s, which the Stage pushed, to %s: the Stage builds on and merges only heads it recorded."+recoverSidePullRequest, number, state.Head, Sanitize(pullRequest.Head.SHA))))
	case pullRequest.Base.Ref != state.Base:
		return stop(evaluation.handOff(fmt.Sprintf("%s was retargeted from %s to %s."+recoverSidePullRequest, number, Sanitize(state.Base), Sanitize(pullRequest.Base.Ref))))
	}
	return pullRequest, nil
}

// mergeSidePullRequest is the evaluation of a repository_publish activation
// with merge once its Side Pull Request is open at the head it pushed
// (openAtHead): it waits for the required checks of the default branch on
// that head and for GitHub's mergeability, merges only that head, and
// deletes the branch. The head is the Stage's own: writePlan recorded it
// before the branch pointed at it, or found it among the heads the Stage
// recorded, and the merge passes it to GitHub as the expected head.
func (provider *Integration) mergeSidePullRequest(ctx context.Context, evaluation publishEvaluation, credential string, pullRequest githubapi.PullRequest) integration.Evaluation {
	request, stage, state := evaluation.request, evaluation.stage, evaluation.state
	target, github := evaluation.subject.Repository, provider.config.GitHub
	number := fmt.Sprintf("Side Pull Request #%d", state.PullRequest)
	evidence := Evidence{
		Inventory: github.DiscoverRequiredCI(ctx, credential, target.Owner, target.Name, target.ID, state.Base),
		Mapping:   githubapi.CITargetMapping{RepositoryID: target.ID, ReviewedHead: state.Head, State: "head_only"},
	}
	evidence.Observations = []githubapi.CIObservation{github.ObserveCI(ctx, credential, target.Owner, target.Name, state.Head, target.ID)}
	checks := Evaluate(CheckSelection{Required: true}, evidence, Window{Started: request.Started, Deadline: request.Deadline}, request.Now())
	switch checks.Verdict {
	case Failed:
		failed := make([]string, 0, len(checks.Failing))
		for _, failing := range checks.Failing {
			failed = append(failed, failedEntry(false, failing))
		}
		return evaluation.handOff(listed(fmt.Sprintf("The required checks of %s failed on %s. Rerun them and resume, or close the Side Pull Request and resume to publish the plan anew from the default branch, or merge it yourself and resume.",
			Sanitize(state.Base), state.Head), failed, checks.Omitted, omittedChecks))
	case Waiting, TimedOut:
		unavailable := unavailableEvidence(CheckSelection{Required: true}, state.Base, evidence)
		detail := fmt.Sprintf("The required checks of %s did not pass on %s, the head of %s, within %s.", Sanitize(state.Base), state.Head, number, stage.Deadline())
		if len(unavailable) > 0 {
			detail = fmt.Sprintf("The required checks of %s on %s could not be read within %s: %s.", Sanitize(state.Base), state.Head, stage.Deadline(), unavailableReads(unavailable))
		}
		return evaluation.waitOr(detail, nil)
	}
	switch {
	case pullRequest.Mergeable == nil:
		return evaluation.waitOr(fmt.Sprintf("GitHub did not compute whether %s can merge within %s.", number, stage.Deadline()), nil)
	case !*pullRequest.Mergeable:
		return evaluation.handOff(fmt.Sprintf("%s at %s conflicts with %s."+recoverSidePullRequest, number, state.Head, Sanitize(state.Base)))
	}
	method := Publish(stage).Merge.Method
	if _, err := github.MergePullRequest(ctx, credential, target.Owner, target.Name, int(state.PullRequest), state.Head, method); err != nil {
		return evaluation.refusedMerge(number, err)
	}
	return provider.deleteSideBranch(ctx, evaluation, credential, pullRequest.Head.Ref, true)
}

// deleteSideBranch deletes the branch of the merged Side Pull Request and
// decides published. A deletion that failed for now waits for the next
// poll, which finds the Side Pull Request merged and deletes the branch
// again; once the deadline has passed, or for a deletion that GitHub
// refused, published is decided with the branch kept, which its summary
// says.
func (provider *Integration) deleteSideBranch(ctx context.Context, evaluation publishEvaluation, credential, branch string, merged bool) integration.Evaluation {
	target, state := evaluation.subject.Repository, evaluation.state
	what := fmt.Sprintf("Side Pull Request #%d was merged at %s into %s", state.PullRequest, state.Head, Sanitize(state.Base))
	if merged {
		what = fmt.Sprintf("Merged Side Pull Request #%d at %s into %s by %s", state.PullRequest, state.Head, Sanitize(state.Base), Publish(evaluation.stage).Merge.Method)
	}
	err := provider.config.GitHub.DeleteBranch(ctx, credential, target.Owner, target.Name, branch)
	switch {
	case err == nil || githubapi.BranchMissing(err):
		return evaluation.decide(evaluation.publishedSummary(what + " and its branch " + Sanitize(branch) + " was deleted"))
	case retryable(err) && evaluation.request.Now().Before(evaluation.request.Deadline):
		return evaluation.wait("", fmt.Errorf("delete the branch %s: %w", Sanitize(branch), err))
	}
	decided := evaluation.decide(evaluation.publishedSummary(what + "; its branch " + Sanitize(branch) + " could not be deleted"))
	decided.Warning = fmt.Sprintf("GitHub refused to delete the branch %s of the merged Side Pull Request #%d: %v", Sanitize(branch), state.PullRequest, err)
	return decided
}

// publishEvaluation builds the evaluation of a repository_publish
// activation.
type publishEvaluation struct {
	request integration.EvaluationRequest
	stage   definition.Stage
	subject integration.WorkItemReference
	state   PublishState
}

// with is the evaluation once the activation recorded state.
func (evaluation publishEvaluation) with(state PublishState) publishEvaluation {
	evaluation.state = state
	return evaluation
}

// base is the evaluation that the activation records: the head it pushed,
// if any, and its state.
func (evaluation publishEvaluation) base() integration.Evaluation {
	state := evaluation.request.State
	if evaluation.state != (PublishState{}) {
		// The state of the provider's own type always encodes.
		state, _ = json.Marshal(evaluation.state)
	}
	// The head is recorded once the branch points at it, and never changes
	// after (repository.ChecksEvaluation.ProviderHead): a Pending commit,
	// which a rebuild may replace, is recorded only in the state, which
	// later activations read through integration.Publication.States.
	return integration.Evaluation{Head: evaluation.state.Head, Started: evaluation.request.Started, State: state}
}

// handOff hands the Attempt off with cause PUBLISH_REFUSED and detail.
func (evaluation publishEvaluation) handOff(detail string) integration.Evaluation {
	decided := evaluation.base()
	decided.Handoff = &integration.Handoff{Cause: repository.HandoffPublishRefused, Detail: detail}
	return decided
}

// decide decides published with summary, recording the revision written.
func (evaluation publishEvaluation) decide(summary string) integration.Evaluation {
	decided := evaluation.base()
	decided.Verdict, decided.Outcome, decided.Summary = publishOutcome, publishOutcome, bounded(summary, definition.MaxSummaryLength)
	decided.Published = evaluation.state.Revision
	return decided
}

// publishedSummary is the summary of published, after what the merge did,
// if anything.
func (evaluation publishEvaluation) publishedSummary(merged string) string {
	state := evaluation.state
	revision := fmt.Sprintf("revision P%d of the plan", state.Revision)
	switch {
	case merged != "":
		return fmt.Sprintf("%s, which publishes %s.", merged, revision)
	case state.Opened:
		return fmt.Sprintf("Opened Side Pull Request #%d at %s with %s; a human merges it.", state.PullRequest, state.Head, revision)
	}
	return fmt.Sprintf("The open Side Pull Request #%d holds %s at %s; a human merges it.", state.PullRequest, revision, state.Head)
}

// wait waits for the next poll after the read or write that unavailable
// names, such as "the read of the default branch", failed with failure,
// or, with an empty unavailable, after a poll that decided nothing; once
// the deadline has passed, it hands off with cause PUBLISH_TIMED_OUT.
func (evaluation publishEvaluation) wait(unavailable string, failure error) integration.Evaluation {
	detail := fmt.Sprintf("The plan could not be published within %s.", evaluation.stage.Deadline())
	if unavailable != "" {
		detail = fmt.Sprintf("The plan could not be published within %s: %s was unavailable.", evaluation.stage.Deadline(), unavailable)
	}
	return evaluation.waitOr(detail, failure)
}

// waitOr waits for the next poll, or, once the deadline has passed, hands
// off with cause PUBLISH_TIMED_OUT and detail.
func (evaluation publishEvaluation) waitOr(detail string, failure error) integration.Evaluation {
	request := evaluation.request
	if !request.Now().Before(request.Deadline) {
		decided := evaluation.base()
		decided.Handoff = &integration.Handoff{Cause: repository.HandoffPublishTimedOut, Detail: detail}
		decided.Failure = failure
		return decided
	}
	waiting := evaluation.base()
	waiting.NextPoll, waiting.Failure = NextPoll(request.Now(), request.Deadline), failure
	return waiting
}

// waitOrRefused is the evaluation after the read or write that what names,
// such as "the creation of the branch b", failed with err: one that a
// later try may cure waits for the next poll, and any other, one that is
// not temporary, for example with 403, 404, 409, or 422, such as a
// policy's refusal, hands off with cause PUBLISH_REFUSED and GitHub's
// answer.
func (evaluation publishEvaluation) waitOrRefused(what string, err error) integration.Evaluation {
	if retryable(err) {
		return evaluation.wait(what, err)
	}
	return evaluation.handOff(fmt.Sprintf("GitHub refused %s: %s", what, refusal(err)))
}

// refusedMerge is the evaluation of a merge of the Side Pull Request number
// that GitHub did not perform: a refusal that a later read may explain, or
// any failure for now, waits for the next poll, which merges, finds the
// Side Pull Request merged, or hands off; any other refusal hands off with
// cause PUBLISH_REFUSED and GitHub's message.
func (evaluation publishEvaluation) refusedMerge(number string, err error) integration.Evaluation {
	var permission *githubapi.PermissionError
	var apiError *githubapi.APIError
	switch {
	case errors.As(err, &permission) && permission.APIError != nil && permission.StatusCode == http.StatusForbidden:
		return evaluation.handOff(fmt.Sprintf("GitHub denied the Developer App permission to merge %s: %s", number, Sanitize(permission.Message)))
	case retryable(err):
		return evaluation.wait("the merge of "+number, err)
	case errors.As(err, &apiError) && raced(apiError):
		return evaluation.waitOr(fmt.Sprintf("The plan could not be published within %s: GitHub kept refusing the merge of %s (%s).",
			evaluation.stage.Deadline(), number, Sanitize(apiError.Message)), err)
	case errors.As(err, &apiError) && apiError.StatusCode == http.StatusConflict:
		return evaluation.handOff(fmt.Sprintf("GitHub refused to merge %s at %s, the head the Stage pushed: its head moved."+recoverSidePullRequest, number, evaluation.state.Head))
	case errors.As(err, &apiError) && outOfDate(apiError):
		return evaluation.handOff(fmt.Sprintf("GitHub refused to merge %s, whose branch is behind %s, which requires branches to be up to date."+recoverSidePullRequest,
			number, Sanitize(evaluation.state.Base)))
	}
	return evaluation.handOff(fmt.Sprintf("GitHub refused to merge %s: %s", number, refusal(err)))
}
