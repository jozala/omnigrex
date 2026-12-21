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
// repository_publish activation (integration.Evaluation.State) once it has
// written its plan: the Side Pull Request it opened or updated, the head it
// pushed, the plan revision it wrote, and the base branch the Side Pull
// Request targets. Its zero value is an activation that wrote nothing yet.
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
const recoverSidePullRequest = " Close the Side Pull Request and resume to publish the plan anew from the default branch, or merge it yourself and resume."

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
// byte for byte, to the Stage's path with its message, through the contents
// API with the Developer App, on the Stage's own branch
// (SidePullRequestBranch): as a commit on the open Side Pull Request of that
// branch, never rewriting it, or, when none is open, on the branch created
// again from the default branch's head, from which it opens a Side Pull
// Request with the Stage's own marker and no closing reference. A comment
// on the Issue links each Side Pull Request. Without merge, it then decides
// published; with merge, it waits, polling, for the required checks of the
// default branch on the head it pushed and for GitHub's mergeability, merges
// only that head with the Stage's method, deletes the branch, and decides
// published.
//
// Every write is repeatable: a poll after a lost response finds the open
// Side Pull Request, a file that already holds the plan is not written
// again, and the linking comment is posted once by its marker. A plan the
// default branch already holds at the path is published without a Side
// Pull Request.
//
// A Work Item without the plan, an invalid path or message, a write, Pull
// Request, or merge that GitHub refused, failed checks, a conflict, and a
// Side Pull Request that someone else closed, merged at another head,
// retargeted, or pushed to before the merge hand off with cause
// PUBLISH_REFUSED. A read or write that failed for now waits for the next
// poll, and a deadline that passes first hands off with cause
// PUBLISH_TIMED_OUT.
func (provider *Integration) evaluatePublish(ctx context.Context, request integration.EvaluationRequest, stage definition.Stage) integration.Evaluation {
	evaluation := publishEvaluation{request: request, stage: stage}
	// The state is decoded first, so that every evaluation, even one that
	// waits for a read the coordinator could not make, records the head the
	// activation pushed again rather than clearing it from Publication.Pushed.
	if err := json.Unmarshal(orEmpty(request.State), &evaluation.state); err != nil {
		return evaluation.handOff("The publication state of the activation is not the GitHub provider's.")
	}
	if request.Unread != 0 {
		unread := "the plan to publish"
		if request.Unread == integration.UnreadDefinitionSnapshot {
			unread = unreadRead(request.Unread)
		}
		return evaluation.wait(unread, errors.New("the coordinator could not read what the Stage needs"))
	}
	subject, err := DecodeSubject(request.WorkItem.Subject)
	if err != nil {
		return evaluation.handOff("The Subject of the Work Item is not a GitHub Issue.")
	}
	evaluation.subject = subject
	credential, err := provider.credential(ctx, subject.Repository)
	if err != nil {
		return evaluation.wait("the credential of the Developer App", err)
	}
	if evaluation.state.Head == "" {
		written, decided := provider.writePlan(ctx, evaluation, credential)
		if decided != nil {
			return *decided
		}
		evaluation.state = written
	}
	if Publish(stage).Merge == nil {
		return evaluation.decide(evaluation.publishedSummary(""))
	}
	return provider.mergeSidePullRequest(ctx, evaluation, credential)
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
// poll instead.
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
		placeholderIssue:    strconv.FormatInt(subject.Issue.Number, 10),
		placeholderRevision: strconv.Itoa(publication.Revision),
	}
	if len(publication.Source) != 0 {
		source, err := DecodeSubject(publication.Source)
		if err != nil {
			return stop(evaluation.handOff("The Subject of the Source Work Item is not a GitHub Issue."))
		}
		values[placeholderSourceIssue] = strconv.FormatInt(source.Issue.Number, 10)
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
	text := []byte(publication.Text)
	branch := SidePullRequestBranch(subject.Issue.Number, stage.Name())
	defaultBranch, err := github.ResolveDefaultBranch(ctx, credential, target.Owner, target.Name)
	if err != nil {
		return stop(evaluation.waitOrRefused("the default branch", err))
	}
	open, decided := provider.openSidePullRequest(ctx, evaluation, credential, branch)
	if decided != nil {
		return stop(*decided)
	}
	state := PublishState{Revision: publication.Revision, Base: defaultBranch.Name}
	if open != nil {
		// A commit on the open Side Pull Request, on its branch's head,
		// never rewrites what it holds (M7-Q54).
		if open.Base.Ref != defaultBranch.Name {
			return stop(evaluation.handOff(fmt.Sprintf("The Side Pull Request #%d targets %s instead of the default branch %s.", open.Number, Sanitize(open.Base.Ref), Sanitize(defaultBranch.Name))))
		}
		if decided := provider.verifyOwnHead(ctx, evaluation, credential, open, defaultBranch.CommitSHA, path, message, text); decided != nil {
			return stop(*decided)
		}
		written, decided := provider.commitPlan(ctx, evaluation, credential, branch, open.Head.SHA, path, message, text)
		if decided != nil {
			return stop(*decided)
		}
		state.PullRequest, state.Head = int64(open.Number), written.Commit
		if written.Commit != open.Head.SHA {
			state.Parent = written.Parent
		}
	} else {
		held, err := fileAt(ctx, github, credential, target, path, defaultBranch.CommitSHA)
		if err != nil {
			return stop(evaluation.waitOrRefused(fmt.Sprintf("%s on the default branch", Sanitize(path)), err))
		}
		if held != nil && bytes.Equal(held, text) {
			// The default branch holds the plan already, so there is
			// nothing to open or merge, and the activation pushed no head.
			return stop(evaluation.with(state).decide(fmt.Sprintf("The default branch %s at %s already holds revision P%d of the plan at %s, so no Side Pull Request was opened.",
				Sanitize(defaultBranch.Name), defaultBranch.CommitSHA, publication.Revision, Sanitize(path))))
		}
		// The branch of a Side Pull Request that was merged or closed,
		// or of a poll whose write was cut off before it opened one, is
		// created again from the default branch's head.
		if err := github.DeleteBranch(ctx, credential, target.Owner, target.Name, branch); err != nil && !githubapi.BranchMissing(err) {
			return stop(evaluation.waitOrRefused("the deletion of the earlier branch "+branch, err))
		}
		if err := github.CreateBranch(ctx, credential, target.Owner, target.Name, branch, defaultBranch.CommitSHA); err != nil {
			if githubapi.BranchExists(err) {
				return stop(provider.existingBranch(ctx, evaluation, credential, branch, err))
			}
			return stop(evaluation.waitOrRefused("the creation of the branch "+branch, err))
		}
		written, decided := provider.commitPlan(ctx, evaluation, credential, branch, defaultBranch.CommitSHA, path, message, text)
		if decided != nil {
			return stop(*decided)
		}
		marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: request.WorkItem.ID, OperationID: sidePullRequestOperation(stage.Name())})
		if err != nil {
			return stop(evaluation.handOff(fmt.Sprintf("The marker of the Side Pull Request cannot be rendered: %v.", err)))
		}
		body := fmt.Sprintf("Omnigrex publishes revision P%d of the plan of #%d to `%s` from the Stage `%s`.\n\n"+
			"This Side Pull Request is not the Change Proposal of #%d: merging it publishes the plan and does not close the Issue.",
			publication.Revision, subject.Issue.Number, path, stage.Name(), subject.Issue.Number)
		opened, err := github.OpenSidePullRequest(ctx, credential, target.Owner, target.Name, githubapi.SidePullRequestRequest{
			Title: title(message), Body: body, Head: branch, Base: defaultBranch.Name, Marker: marker,
		})
		if err != nil {
			// A Pull Request that an earlier try opened is found open by
			// the next poll.
			return stop(evaluation.waitOrRefused("the opening of the Side Pull Request from "+branch, err))
		}
		state.PullRequest, state.Head, state.Opened = int64(opened.Number), written.Commit, true
	}
	issue := issueOf{provider: provider, credential: credential, repository: target, number: subject.Issue.Number, workItemIssue: subject.Issue.Number, noun: "Issue"}
	link := fmt.Sprintf("Omnigrex opened the Side Pull Request #%d, which publishes the plan of this Issue to `%s` from the Stage `%s`. It is not this Issue's Change Proposal.",
		state.PullRequest, path, stage.Name())
	if err := issue.comment(ctx, request.WorkItem.ID, sidePullRequestLinkOperation(state.PullRequest), fixedText(link)); err != nil {
		// The state stays unrecorded, so the next poll, which finds the
		// Side Pull Request open and holding the plan, posts it again.
		return stop(evaluation.waitOrRefused("the comment that links the Side Pull Request", err))
	}
	return state, nil
}

// existingBranch is the evaluation after GitHub refused to create branch
// because a reference exists, err: a branch of that name, which a
// concurrent poll may have created, waits for the next poll, which finds
// its Side Pull Request open or creates the branch again; with no such
// branch, the name conflicts with another branch, which git cannot hold
// beside it, such as omnigrex/publish or omnigrex/publish/issue-<number>,
// and it hands off.
func (provider *Integration) existingBranch(ctx context.Context, evaluation publishEvaluation, credential, branch string, err error) integration.Evaluation {
	target := evaluation.subject.Repository
	_, read := provider.config.GitHub.ResolveBranchHead(ctx, credential, target.Owner, target.Name, branch)
	switch {
	case read == nil:
		return evaluation.wait("the branch "+branch, err)
	case NotFound(read):
		return evaluation.handOff(fmt.Sprintf("GitHub refused to create the branch %s of the Stage %s because another branch's name conflicts with it, such as a branch named by a prefix of it, "+
			"which git cannot hold beside it. Rename or delete that branch and resume.", branch, evaluation.stage.Name()))
	}
	return evaluation.waitOrRefused("the branch "+branch, read)
}

// openSidePullRequest returns the open Side Pull Request of branch, which
// the Developer App opened with the Stage's marker, or nil when none is
// open. An open Pull Request of the branch that is not one hands off, since
// the Stage never writes onto a branch another Pull Request uses.
func (provider *Integration) openSidePullRequest(ctx context.Context, evaluation publishEvaluation, credential, branch string) (*githubapi.PullRequest, *integration.Evaluation) {
	target, github := evaluation.subject.Repository, provider.config.GitHub
	developer, err := provider.developerLogin(ctx)
	if err != nil {
		decided := evaluation.wait("the login of the Developer App", err)
		return nil, &decided
	}
	pullRequests, err := github.ListPullRequests(ctx, credential, target.Owner, target.Name, githubapi.ListPullRequestsRequest{Head: branch})
	if err != nil {
		decided := evaluation.waitOrRefused("the Pull Requests of the branch "+branch, err)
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

// verifyOwnHead returns nil when the Stage may build on the head of its
// open Side Pull Request, or the evaluation that hands off instead: the
// Stage builds on, waits for, and merges only heads that its activations
// recorded (M7-Q54), and a head of the exact shape and message of its own
// write whose response GitHub lost. The head is the Stage's own when an
// activation of the Stage recorded it (integration.Publication.Pushed).
// Any other head is accepted only as such a lost write: one commit, with
// message exactly, on a single parent that the Stage recorded or that the
// default branch, at defaultHead, holds, as the commit that a branch
// created from the default branch starts from, that adds or modifies only
// path, which holds text.
//
// The rule cannot tell that write from a human's commit of the same shape
// and message, so it accepts either, whoever pushed it: GitHub documents
// that it signs a commit that an App makes through the API, but not whom it
// records as that commit's committer, and a commit's author is whatever its
// creator asserts, so neither its verification nor its author proves that
// the Developer App wrote it. Such a commit carries only the plan and the
// Stage's message onto the default branch (M7-Q74).
func (provider *Integration) verifyOwnHead(ctx context.Context, evaluation publishEvaluation, credential string, open *githubapi.PullRequest, defaultHead, path, message string, text []byte) *integration.Evaluation {
	target, github, head, pushed := evaluation.subject.Repository, provider.config.GitHub, open.Head.SHA, evaluation.request.Publication.Pushed
	if slices.Contains(pushed, head) {
		return nil
	}
	refuse := func(why string) *integration.Evaluation {
		decided := evaluation.handOff(fmt.Sprintf("The Side Pull Request #%d is at %s, which no activation of the Stage %s pushed: %s, and the Stage builds only on what it pushed."+recoverSidePullRequest,
			open.Number, Sanitize(head), evaluation.stage.Name(), why))
		return &decided
	}
	unavailable := func(what string, err error) *integration.Evaluation {
		decided := evaluation.waitOrRefused(what, err)
		return &decided
	}
	commit, err := github.GetCommit(ctx, credential, target.Owner, target.Name, head)
	if err != nil {
		return unavailable(fmt.Sprintf("the commit %s of the Side Pull Request #%d", Sanitize(head), open.Number), err)
	}
	if len(commit.Parents) != 1 {
		return refuse("it is not one commit on a single parent")
	}
	if commit.Message != message {
		return refuse("its commit message is not the Stage's message")
	}
	if len(commit.Files) != 1 || commit.Files[0].Filename != path ||
		commit.Files[0].Status != githubapi.PullRequestFileAdded && commit.Files[0].Status != githubapi.PullRequestFileModified {
		return refuse(fmt.Sprintf("it changes more than adding or modifying %s", Sanitize(path)))
	}
	if parent := commit.Parents[0]; !slices.Contains(pushed, parent) {
		// The commits of parent that the default branch lacks: none for a
		// commit of the default branch.
		foreign, err := github.CommitsBehind(ctx, credential, target.Owner, target.Name, parent, defaultHead)
		if err != nil {
			return unavailable(fmt.Sprintf("the comparison of %s with the default branch", Sanitize(parent)), err)
		}
		if foreign != 0 {
			return refuse(fmt.Sprintf("its parent %s is neither a head the Stage pushed nor a commit of the default branch", Sanitize(parent)))
		}
	}
	held, err := fileAt(ctx, github, credential, target, path, head)
	if err != nil {
		return unavailable(fmt.Sprintf("%s on the Side Pull Request #%d", Sanitize(path), open.Number), err)
	}
	if held == nil || !bytes.Equal(held, text) {
		return refuse(fmt.Sprintf("%s there is not the plan", Sanitize(path)))
	}
	return nil
}

// commitPlan writes text to path with message onto branch, whose head is
// parent, and returns the commit it pushed and the head GitHub wrote it
// on; a file at parent that already holds text, as a write whose response
// was lost left it, is not written again, and parent is the commit. A
// write that GitHub put on a commit the Stage did not push, since someone
// pushed onto the branch meanwhile, hands off: the Stage never builds on
// what it did not push. One that GitHub put on another head the Stage
// pushed, as a list of Pull Requests that GitHub had not yet updated with
// the head of the branch may leave it for a new file, is the Stage's own;
// for a file it replaces, GitHub refuses such a write with 409 instead,
// since the file it names is not the branch's, and the next poll tries
// again.
func (provider *Integration) commitPlan(ctx context.Context, evaluation publishEvaluation, credential, branch, parent, path, message string, text []byte) (githubapi.WrittenFile, *integration.Evaluation) {
	target, github := evaluation.subject.Repository, provider.config.GitHub
	held, err := fileAt(ctx, github, credential, target, path, parent)
	if err != nil {
		decided := evaluation.waitOrRefused(fmt.Sprintf("%s on the branch %s", Sanitize(path), branch), err)
		return githubapi.WrittenFile{}, &decided
	}
	if held != nil && bytes.Equal(held, text) {
		return githubapi.WrittenFile{Commit: parent, Parent: parent}, nil
	}
	write := githubapi.WriteFileRequest{Path: path, Branch: branch, Message: message, Content: text}
	if held != nil {
		write.BlobSHA = githubapi.BlobSHA(held)
	}
	written, err := github.WriteRepositoryFile(ctx, credential, target.Owner, target.Name, write)
	var apiError *githubapi.APIError
	switch {
	case errors.As(err, &apiError) && apiError.StatusCode == http.StatusConflict:
		// The file at the head of the branch is not the one at parent, as
		// when a list of Pull Requests that GitHub had not yet updated
		// reported an earlier head: the next poll lists the Side Pull
		// Request and verifies its head again.
		decided := evaluation.wait(fmt.Sprintf("the write of %s onto the branch %s, whose head is not %s", Sanitize(path), branch, parent), err)
		return githubapi.WrittenFile{}, &decided
	case err != nil:
		decided := evaluation.waitOrRefused(fmt.Sprintf("the write of %s onto the branch %s", Sanitize(path), branch), err)
		return githubapi.WrittenFile{}, &decided
	}
	if written.Parent != parent && !slices.Contains(evaluation.request.Publication.Pushed, written.Parent) {
		decided := evaluation.handOff(fmt.Sprintf("Someone pushed onto the branch %s while the Stage wrote the plan: GitHub wrote it on %s, not on %s, the head the Stage built on."+recoverSidePullRequest,
			branch, Sanitize(written.Parent), parent))
		return githubapi.WrittenFile{}, &decided
	}
	return written, nil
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

// mergeSidePullRequest is the evaluation of a repository_publish activation
// with merge once it wrote its plan (evaluatePublish): it waits for the
// required checks of the default branch on the head it pushed and for
// GitHub's mergeability, merges only that head, and deletes the branch.
// The head is the Stage's own: writePlan recorded it only after it pushed
// it or verified it (verifyOwnHead), and the merge passes it to GitHub as
// the expected head.
func (provider *Integration) mergeSidePullRequest(ctx context.Context, evaluation publishEvaluation, credential string) integration.Evaluation {
	request, stage, state := evaluation.request, evaluation.stage, evaluation.state
	target, github := evaluation.subject.Repository, provider.config.GitHub
	number := fmt.Sprintf("Side Pull Request #%d", state.PullRequest)
	pullRequest, err := github.GetPullRequest(ctx, credential, target.Owner, target.Name, int(state.PullRequest))
	if err != nil {
		return evaluation.waitOrRefused(number, err)
	}
	switch {
	case pullRequest.Merged && pullRequest.Head.SHA == state.Head:
		// A merge whose response an earlier poll lost, or a human's, left
		// it merged at the head the Stage pushed.
		return provider.deleteSideBranch(ctx, evaluation, credential, pullRequest.Head.Ref, false)
	case pullRequest.Merged:
		return evaluation.handOff(fmt.Sprintf("%s was merged at %s, not at %s, the head the Stage pushed.", number, Sanitize(pullRequest.Head.SHA), state.Head))
	case pullRequest.State != "open":
		return evaluation.handOff(fmt.Sprintf("%s was closed before the Stage merged it; resume to publish the plan anew in a new Side Pull Request.", number))
	case state.Parent != "" && pullRequest.Head.SHA == state.Parent && state.LagPolls < publishLagPolls:
		// GitHub reports the head of a Pull Request after a push with a
		// delay, so it may still report the head the Stage wrote onto.
		state.LagPolls++
		return evaluation.with(state).waitOr(fmt.Sprintf("GitHub did not report %s, the head the Stage pushed, as the head of %s within %s.", state.Head, number, stage.Deadline()), nil)
	case pullRequest.Head.SHA != state.Head:
		return evaluation.handOff(fmt.Sprintf("The head of %s moved from %s, which the Stage pushed, to %s: the Stage merges only the head it pushed."+recoverSidePullRequest, number, state.Head, Sanitize(pullRequest.Head.SHA)))
	case pullRequest.Base.Ref != state.Base:
		return evaluation.handOff(fmt.Sprintf("%s was retargeted from %s to %s."+recoverSidePullRequest, number, Sanitize(state.Base), Sanitize(pullRequest.Base.Ref)))
	}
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
	subject Subject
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

// wait waits for the next poll after a read or write of what unavailable
// names failed with failure, or, with an empty unavailable, after a poll
// that decided nothing; once the deadline has passed, it hands off with
// cause PUBLISH_TIMED_OUT.
func (evaluation publishEvaluation) wait(unavailable string, failure error) integration.Evaluation {
	detail := fmt.Sprintf("The plan could not be published within %s.", evaluation.stage.Deadline())
	if unavailable != "" {
		detail = fmt.Sprintf("The plan could not be published within %s: the read or write of %s was unavailable.", evaluation.stage.Deadline(), unavailable)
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

// waitOrRefused is the evaluation after a read or write of what names
// failed with err: one that a later try may cure waits for the next poll,
// and any other hands off with cause PUBLISH_REFUSED and GitHub's answer.
func (evaluation publishEvaluation) waitOrRefused(what string, err error) integration.Evaluation {
	if retryable(err) {
		return evaluation.wait(what, err)
	}
	return evaluation.handOff(fmt.Sprintf("GitHub refused the read or write of %s: %s", what, refusal(err)))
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
