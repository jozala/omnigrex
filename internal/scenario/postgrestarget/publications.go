package postgrestarget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/workspace"
)

// remotePublications are the publications of the fake Git remote as the
// GitHub capability group reconciles them in mutation recovery, which
// verifies every succeeded publish_changes of a recovered execution again.
// The shared fake publisher does not model reconciliation
// (fakegithub.ErrNotModeled), and only this target recovers executions with
// publications, so it reconciles them here, from the remote's state alone:
// the branch head that ObserveRemoteBranch reports and the commit graph that
// the fake GitHub's Git commits endpoint serves. It decides exactly as
// workspace.Lifecycle.ReconcilePublication decides for a history
// publication, the only kind publish_changes makes: a branch at the expected
// old head is ABSENT, a missing branch is UNKNOWN, and the proposed tip is
// FOUND when the branch head reaches it and the publication base is on its
// first-parent chain; any other head proves nothing and is UNKNOWN. A
// publication without a proposed tip is identified by its commit trailer,
// which the fake's commits do not carry, so it stays UNKNOWN.
type remotePublications struct {
	*fakegithub.Publisher
	github *fakegithub.Server
}

func (publications remotePublications) ReconcilePublication(ctx context.Context, input workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error) {
	if input.ProposedRevision != "" && (!input.HistoryPublication || input.ProposedRevision == input.BaseRevision) ||
		input.ExpectedOldHead != "" && input.ExpectedOldHead != input.BaseRevision {
		return workspace.PublicationReconciliationResult{}, workspace.ErrInvalidPublicationReconciliation
	}
	actual, err := publications.ObserveRemoteBranch(ctx, input.RepositoryURL, input.Credential, input.Branch)
	if err != nil {
		return workspace.PublicationReconciliationResult{}, err
	}
	switch {
	case actual == input.ExpectedOldHead:
		return workspace.PublicationReconciliationResult{Outcome: workspace.PublicationReconciliationAbsent, Head: actual}, nil
	case actual == "":
		return workspace.PublicationReconciliationResult{Outcome: workspace.PublicationReconciliationUnknown}, nil
	case input.ProposedRevision == "":
		return workspace.PublicationReconciliationResult{Outcome: workspace.PublicationReconciliationUnknown, Head: actual}, nil
	}
	reaches, err := publications.reaches(ctx, input.Credential, actual, input.ProposedRevision)
	if err != nil {
		return workspace.PublicationReconciliationResult{}, err
	}
	based, err := publications.firstParentReaches(ctx, input.Credential, input.ProposedRevision, input.BaseRevision)
	if err != nil {
		return workspace.PublicationReconciliationResult{}, err
	}
	if !reaches || !based {
		return workspace.PublicationReconciliationResult{Outcome: workspace.PublicationReconciliationUnknown, Head: actual}, nil
	}
	return workspace.PublicationReconciliationResult{Outcome: workspace.PublicationReconciliationFound, Head: input.ProposedRevision}, nil
}

// reaches reports whether commit is head or one of its ancestors.
func (publications remotePublications) reaches(ctx context.Context, credential, head, commit string) (bool, error) {
	pending, seen := []string{head}, map[string]bool{}
	for len(pending) != 0 {
		sha := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if sha == commit {
			return true, nil
		}
		if seen[sha] {
			continue
		}
		seen[sha] = true
		parents, err := publications.parents(ctx, credential, sha)
		if err != nil {
			return false, err
		}
		pending = append(pending, parents...)
	}
	return false, nil
}

// firstParentReaches reports whether commit is on the first-parent chain of
// head, head included.
func (publications remotePublications) firstParentReaches(ctx context.Context, credential, head, commit string) (bool, error) {
	for sha := head; sha != ""; {
		if sha == commit {
			return true, nil
		}
		parents, err := publications.parents(ctx, credential, sha)
		if err != nil || len(parents) == 0 {
			return false, err
		}
		sha = parents[0]
	}
	return false, nil
}

// parents reads the parents of commit sha through the fake GitHub's Git
// commits endpoint, authenticated by credential.
func (publications remotePublications) parents(ctx context.Context, credential, sha string) ([]string, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/git/commits/%s", publications.github.URL(), scenario.Owner, scenario.Repository, sha)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+credential)
	response, err := publications.github.Client().Do(request)
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: read commit %s: %w", sha, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("postgrestarget: read commit %s: HTTP %d", sha, response.StatusCode)
	}
	var commit struct {
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := json.NewDecoder(response.Body).Decode(&commit); err != nil {
		return nil, fmt.Errorf("postgrestarget: decode commit %s: %w", sha, err)
	}
	parents := make([]string, 0, len(commit.Parents))
	for _, parent := range commit.Parents {
		parents = append(parents, parent.SHA)
	}
	return parents, nil
}
