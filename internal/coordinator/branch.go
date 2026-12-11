package coordinator

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// branchProposals are the Pull Requests of a Work Item's branch
// omnigrex/issue-<number> that the Developer App opened with the Work
// Item's Omnigrex marker, from the branch into a base of the Work Item's
// repository, as the list endpoint reports them now: the one open Pull
// Request a Work Item without an association adopts (Q20), and the numbers
// of those that were merged and of those closed without being merged.
type branchProposals struct {
	// adoptable is the association of the one open Pull Request, if there
	// is exactly one, and head its head commit.
	adoptable *completestage.PullRequest
	head      string
	merged    []int64
	closed    []int64
}

// branchProposals reads the Pull Requests of the Work Item's branch (Q20,
// V5 r2 E5, r3 F2, N3).
func (coordinator *Coordinator) branchProposals(ctx context.Context, credential string, repository githubprovider.Repository, issue int64, workItem string) (branchProposals, error) {
	developer, err := coordinator.reads.DeveloperLogin(ctx)
	if err != nil {
		return branchProposals{}, err
	}
	branch := branchPrefix + strconv.FormatInt(issue, 10)
	pullRequests, err := coordinator.reads.GitHub.ListPullRequests(ctx, credential, repository.Owner, repository.Name, githubapi.ListPullRequestsRequest{Head: branch})
	if err != nil {
		return branchProposals{}, fmt.Errorf("read the Pull Requests of the branch %s: %w", branch, err)
	}
	var found branchProposals
	var open []githubapi.PullRequest
	for _, pullRequest := range pullRequests {
		if !strings.EqualFold(pullRequest.User.Login, developer) || !slices.ContainsFunc(githubapi.ParseMarkers(pullRequest.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == workItem
		}) {
			continue
		}
		// The association records the branches and the base repository
		// the CI gate verifies the Pull Request against, as open_pr's does
		// (V4).
		if base := pullRequest.Base.Repository; base == nil || base.ID != repository.ID || pullRequest.Head.Ref != branch || pullRequest.Base.Ref == "" {
			continue
		}
		switch {
		case pullRequest.Merged:
			found.merged = append(found.merged, int64(pullRequest.Number))
		case pullRequest.State == "open":
			open = append(open, pullRequest)
		default:
			found.closed = append(found.closed, int64(pullRequest.Number))
		}
	}
	slices.Sort(found.merged)
	slices.Sort(found.closed)
	if len(open) == 1 {
		pullRequest := open[0]
		found.adoptable = &completestage.PullRequest{
			ID: pullRequest.ID, Number: int64(pullRequest.Number),
			HeadRef: pullRequest.Head.Ref, BaseRef: pullRequest.Base.Ref, BaseRepositoryID: pullRequest.Base.Repository.ID,
		}
		found.head = pullRequest.Head.SHA
	}
	return found, nil
}
