package github

import (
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

// Reads implements integration.Provider: the reads of a Work Item's Issue
// and repository with the Developer App's credential, which it resolves
// now: the delivery's credential while the core applies its trigger
// (deliveryCredential), and a fresh one otherwise. Within its delivery the
// reads name the repository as the delivery's event does now.
func (provider *Integration) Reads(ctx context.Context, delivery string, workItem integration.WorkItemReference) (integration.Reads, error) {
	subject, err := linkedTo(workItem)
	if err != nil {
		return nil, err
	}
	if scoped := scopeOf(ctx, delivery); scoped != nil && scoped.repository.ID == subject.Repository.ID {
		subject.Repository = scoped.repository
	}
	var credential string
	if delivery != "" {
		credential, err = provider.deliveryCredential(ctx, delivery, subject.Repository)
	} else {
		credential, err = provider.credential(ctx, subject.Repository)
	}
	if err != nil {
		return nil, err
	}
	return &reads{provider: provider, credential: credential, subject: subject, workItem: workItem.ID}, nil
}

// reads are the reads of one Work Item's Issue and repository with one
// credential.
type reads struct {
	provider   *Integration
	credential string
	subject    integration.WorkItemReference
	workItem   string
}

var _ integration.Reads = (*reads)(nil)

func (reads *reads) github() GitHub { return reads.provider.config.GitHub }

// DefaultBranchCommit implements definition.Content.
func (reads *reads) DefaultBranchCommit(ctx context.Context) (string, error) {
	return reads.content().DefaultBranchCommit(ctx)
}

// ListDirectoryFiles implements definition.Content: a directory that the
// commit does not hold is empty.
func (reads *reads) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	return reads.content().ListDirectoryFiles(ctx, directory, commitSHA)
}

// FetchFile implements definition.Content.
func (reads *reads) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	return reads.content().FetchFile(ctx, path, commitSHA)
}

// content is the content of the Work Item's repository.
func (reads *reads) content() definition.Content {
	repository := reads.subject.Repository
	return RepositoryContent(reads.github(), reads.credential, repository.Owner, repository.Name)
}

// Open reads whether the Issue is open now; an Issue number that names
// another Issue is an error.
func (reads *reads) Open(ctx context.Context) (bool, error) {
	issue, err := reads.issue(ctx)
	return issue.State == "open", err
}

// Texts implements integration.Reads: the author is the account that opened
// the Issue by its login and numeric ID (UI-Q18): a GitHub User, one of the
// Omnigrex Apps, which is Omnigrex, or any other App or bot. The Issue of a
// deleted account, which GitHub reports without one, is by the User ghost,
// as GitHub shows it. NUL characters are removed from both texts, as from
// what an agent reads (mcp), since PostgreSQL stores none.
func (reads *reads) Texts(ctx context.Context) (bool, repository.TextRevision, error) {
	issue, err := reads.issue(ctx)
	if err != nil || issue.State != "open" {
		return false, repository.TextRevision{}, err
	}
	author := repository.Person{Kind: repository.PersonGitHubUser, Name: issue.User.Login, ExternalID: strconv.FormatInt(issue.User.ID, 10)}
	switch {
	case issue.User.Login == "":
		author.Name, author.ExternalID = "ghost", ""
	case !humanAuthor(issue.User):
		apps, err := reads.provider.apps(ctx)
		if err != nil {
			return false, repository.TextRevision{}, err
		}
		author.Kind = repository.PersonBot
		if authorKind(issue.User, apps) == authorOmnigrex {
			author.Kind = repository.PersonOmnigrex
		}
	}
	text := func(value string) string { return strings.ReplaceAll(value, "\x00", "") }
	return true, repository.TextRevision{Title: text(issue.Title), Description: text(issue.Body), Author: author, At: issue.CreatedAt}, nil
}

// issue reads the Work Item's Issue; an Issue that is gone, or a number that
// names another Issue, is integration.ErrPermanent.
func (reads *reads) issue(ctx context.Context) (githubapi.Issue, error) {
	repository, issue := reads.subject.Repository, reads.subject.Issue
	read, err := reads.github().GetIssue(ctx, reads.credential, repository.Owner, repository.Name, int(issue.Number))
	if err != nil {
		err = fmt.Errorf("read the state of Issue #%d: %w", issue.Number, err)
		var apiError *githubapi.APIError
		if errors.As(err, &apiError) && (apiError.StatusCode == http.StatusNotFound || apiError.StatusCode == http.StatusGone) {
			return githubapi.Issue{}, gone{err}
		}
		return githubapi.Issue{}, err
	}
	if read.ID != issue.ID {
		return githubapi.Issue{}, gone{fmt.Errorf("issue #%d is no longer the Issue %d", issue.Number, issue.ID)}
	}
	return read, nil
}

// gone is the failure to read a subject that no longer exists as the one
// referenced, which is integration.ErrPermanent with the message of the
// failure alone.
type gone struct{ error }

func (failure gone) Unwrap() []error { return []error{integration.ErrPermanent, failure.error} }

// ChangeProposal reads the Pull Request of a Change Proposal reference
// (PullRequest): one whose number names another Pull Request now is
// replaced.
func (reads *reads) ChangeProposal(ctx context.Context, reference json.RawMessage) (integration.ChangeProposal, error) {
	association, err := DecodePullRequest(reference)
	if err != nil {
		return integration.ChangeProposal{}, err
	}
	pullRequest, err := reads.pullRequest(ctx, association)
	if err != nil {
		return integration.ChangeProposal{}, err
	}
	if pullRequest == nil {
		return integration.ChangeProposal{State: integration.ChangeProposalReplaced, Number: association.Number}, nil
	}
	return changeProposalOf(*pullRequest), nil
}

// pullRequest reads the Pull Request of an association, or nil when its
// number names another Pull Request now.
func (reads *reads) pullRequest(ctx context.Context, association PullRequest) (*githubapi.PullRequest, error) {
	return readPullRequest(ctx, reads.github(), reads.credential, reads.subject.Repository, association)
}

// readPullRequest reads the Pull Request of an association with credential,
// or nil when its number names another Pull Request now.
func readPullRequest(ctx context.Context, github Reader, credential string, repository Repository, association PullRequest) (*githubapi.PullRequest, error) {
	pullRequest, err := github.GetPullRequest(ctx, credential, repository.Owner, repository.Name, int(association.Number))
	if err != nil {
		return nil, fmt.Errorf("read the Change Proposal: %w", err)
	}
	if pullRequest.ID != association.ID {
		return nil, nil
	}
	return &pullRequest, nil
}

// changeProposalOf is the Change Proposal of a Pull Request as read now.
func changeProposalOf(pullRequest githubapi.PullRequest) integration.ChangeProposal {
	read := integration.ChangeProposal{
		State: integration.ChangeProposalOpen, Number: int64(pullRequest.Number),
		Head: pullRequest.Head.SHA, HeadBranch: pullRequest.Head.Ref, BaseBranch: pullRequest.Base.Ref,
	}
	switch {
	case pullRequest.Merged:
		read.State = integration.ChangeProposalMerged
	case pullRequest.State != "open":
		read.State = integration.ChangeProposalClosed
	}
	return read
}

// branch is the Work Item's branch.
func (reads *reads) branch() string { return branch(reads.subject) }

// Branch reads the Pull Requests of the Work Item's branch that the
// Developer App opened with the Work Item's Omnigrex marker, from the branch
// into a base of the Work Item's repository, as the list endpoint reports
// them now (Q20, V5 r2 E5, r3 F2, N3): the one open Pull Request a Work
// Item without an association adopts, if there is exactly one, with the
// head branch, base branch, and base repository that its association
// records and the CI gate verifies it against, as open_pr's does (V4), and
// the numbers of those that were merged and of those closed without being
// merged.
func (reads *reads) Branch(ctx context.Context) (integration.Branch, error) {
	developer, err := reads.provider.developerLogin(ctx)
	if err != nil {
		return integration.Branch{}, err
	}
	repository, branch := reads.subject.Repository, reads.branch()
	pullRequests, err := reads.github().ListPullRequests(ctx, reads.credential, repository.Owner, repository.Name, githubapi.ListPullRequestsRequest{Head: branch})
	if err != nil {
		return integration.Branch{}, fmt.Errorf("read the Pull Requests of the branch %s: %w", branch, err)
	}
	var found integration.Branch
	var open []githubapi.PullRequest
	for _, pullRequest := range pullRequests {
		if !strings.EqualFold(pullRequest.User.Login, developer) || !slices.ContainsFunc(githubapi.ParseMarkers(pullRequest.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == reads.workItem
		}) {
			continue
		}
		if base := pullRequest.Base.Repository; base == nil || base.ID != repository.ID || pullRequest.Head.Ref != branch || pullRequest.Base.Ref == "" {
			continue
		}
		switch {
		case pullRequest.Merged:
			found.Merged = append(found.Merged, int64(pullRequest.Number))
		case pullRequest.State == "open":
			open = append(open, pullRequest)
		default:
			found.Closed = append(found.Closed, int64(pullRequest.Number))
		}
	}
	slices.Sort(found.Merged)
	slices.Sort(found.Closed)
	if len(open) == 1 {
		pullRequest := open[0]
		adoptable, err := EncodePullRequest(PullRequest{
			ID: pullRequest.ID, Number: int64(pullRequest.Number),
			HeadRef: pullRequest.Head.Ref, BaseRef: pullRequest.Base.Ref, BaseRepositoryID: pullRequest.Base.Repository.ID,
		})
		if err != nil {
			return integration.Branch{}, err
		}
		found.Adoptable, found.Head = adoptable, pullRequest.Head.SHA
	}
	return found, nil
}

// BranchHead reads the head commit of the Work Item's branch, or "" when
// the branch does not exist.
func (reads *reads) BranchHead(ctx context.Context) (string, error) {
	repository, branch := reads.subject.Repository, reads.branch()
	head, err := reads.github().ResolveBranchHead(ctx, reads.credential, repository.Owner, repository.Name, branch)
	if NotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the branch %s: %w", branch, err)
	}
	return head, nil
}

// EvidenceState captures the review watermark (ReviewWatermark) of the
// Pull Request of reference: its ID and the greatest ID of a native review
// of it visible now.
func (reads *reads) EvidenceState(ctx context.Context, reference json.RawMessage) (json.RawMessage, error) {
	association, err := DecodePullRequest(reference)
	if err != nil {
		return nil, err
	}
	repository := reads.subject.Repository
	reviews, err := reads.github().ListPullRequestReviews(ctx, reads.credential, repository.Owner, repository.Name, int(association.Number))
	if err != nil {
		return nil, fmt.Errorf("read the Change Proposal's reviews: %w", err)
	}
	watermark := ReviewWatermark{ChangeProposal: association.ID}
	for _, review := range reviews {
		watermark.Review = max(watermark.Review, review.ID)
	}
	return json.Marshal(watermark)
}

// Claims implements integration.Provider: the Pull Request a review, a
// label, or a command is on may be the Work Item's Change Proposal only
// when it is in the Work Item's repository, from the Work Item's branch, as
// far as the event tells, and, once the Work Item has an association, its
// associated Pull Request.
func (provider *Integration) Claims(workItem integration.WorkItemReference, association, changeProposal json.RawMessage) bool {
	subject, err := linkedTo(workItem)
	if err != nil {
		return false
	}
	reference, err := DecodeChangeProposalReference(changeProposal)
	if err != nil || reference.Repository.ID != subject.Repository.ID ||
		reference.HeadRef != "" && reference.HeadRef != branch(subject) {
		return false
	}
	if len(association) == 0 {
		return true
	}
	associated, err := DecodePullRequest(association)
	return err == nil && sameChangeProposal(reference, associated)
}

// sameChangeProposal reports whether a trigger's Pull Request is the
// associated one: by its identity, or, for a comment, which names it only
// by its number, by that.
func sameChangeProposal(reference ChangeProposalReference, associated PullRequest) bool {
	if reference.ID != 0 {
		return reference.ID == associated.ID && reference.Number == associated.Number
	}
	return reference.Number == associated.Number
}

// Associated implements integration.Provider: a review, a label, or a
// command concerns the Work Item's associated Pull Request when it is on
// that Pull Request, and a push when it updated its recorded head branch,
// or the Work Item's branch for an association without one, in the Work
// Item's repository (V5 r1 D12).
func (provider *Integration) Associated(workItem integration.WorkItemReference, association, changeProposal json.RawMessage) bool {
	subject, err := linkedTo(workItem)
	if err != nil {
		return false
	}
	reference, err := DecodeChangeProposalReference(changeProposal)
	if err != nil || reference.Repository.ID != subject.Repository.ID {
		return false
	}
	associated, err := DecodePullRequest(association)
	if err != nil {
		return false
	}
	if reference.ID != 0 || reference.Number != 0 {
		return sameChangeProposal(reference, associated)
	}
	head := associated.HeadRef
	if head == "" {
		head = branch(subject)
	}
	return reference.HeadRef == head
}

// ObserveReview implements integration.Provider: it observes the review
// evidence of a declaration (Q5) on GitHub through the Reviewer App's
// credential: the Work Item's associated Pull Request, whether it is open,
// its current head, and the native reviews whose author is the Reviewer
// App, in submission order. Only a review submitted after the activation
// started, one whose ID is greater than the activation's review watermark
// (ReviewWatermark), is evidence of its declaration: a review of an earlier
// Turn never stands in for this one's. An activation without a watermark of
// the associated Pull Request, because the Work Item had no Change Proposal
// or another one when its Turn was first submitted, has no review evidence
// at all.
func (provider *Integration) ObserveReview(ctx context.Context, workItem integration.WorkItemReference, association, evidenceState json.RawMessage) (definition.ReviewEvidence, error) {
	subject, err := linkedTo(workItem)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	associated, err := DecodePullRequest(association)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	watermark, err := DecodeReviewWatermark(evidenceState)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	if watermark.ChangeProposal != associated.ID {
		return definition.ReviewEvidence{}, fmt.Errorf("%w: the activation recorded no review watermark of the Work Item's associated Change Proposal, so no review of it is evidence of this activation",
			definition.ErrOutcomeEvidence)
	}
	reviewer, err := provider.reviewerLogin(ctx)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	repository := subject.Repository
	credential, err := provider.reviewerCredential(ctx, repository)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	github := provider.config.GitHub
	pullRequest, err := readPullRequest(ctx, github, credential, repository, associated)
	if err != nil || pullRequest == nil {
		return definition.ReviewEvidence{}, err
	}
	evidence := definition.ReviewEvidence{Associated: true, Open: pullRequest.State == "open" && !pullRequest.Merged, Head: pullRequest.Head.SHA}
	reviews, err := github.ListPullRequestReviews(ctx, credential, repository.Owner, repository.Name, int(associated.Number))
	if err != nil {
		return definition.ReviewEvidence{}, fmt.Errorf("read the Change Proposal's reviews: %w", err)
	}
	for _, review := range reviews {
		if strings.EqualFold(review.User.Login, reviewer) && review.ID > watermark.Review {
			evidence.Reviews = append(evidence.Reviews, definition.NativeReview{State: review.State, Commit: review.CommitID})
		}
	}
	return evidence, nil
}
