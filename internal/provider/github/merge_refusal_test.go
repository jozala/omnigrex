package github

import (
	"errors"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// A failure without a GitHub response, such as a configuration that cannot
// be used, is described by its own sanitized text in a merge Handoff
// detail, never as GitHub's refusal.
func TestAMergeHandoffDescribesAFailureWithoutAGitHubResponse(t *testing.T) {
	failure := &githubapi.ConfigurationError{Cause: errors.New("branch `x` @alice <b>[y]</b> is unusable")}
	described := refusal(failure)
	refused := mergeEvaluation{}.refused("Pull Request #2", PullRequest{}, failure)
	if refused.Handoff == nil {
		t.Fatalf("refused() = %+v, want a Handoff", refused)
	}
	for name, detail := range map[string]string{"refusal()": described, "refused()": refused.Handoff.Detail} {
		if strings.Contains(detail, "GitHub answered") || strings.Contains(detail, "GitHub refused") {
			t.Errorf("%s = %q, want no GitHub answer or refusal named", name, detail)
		}
		if !strings.Contains(detail, "is unusable") || strings.ContainsAny(detail, "`@<>[]") {
			t.Errorf("%s = %q, want the failure's text without markup characters", name, detail)
		}
	}
	if !strings.HasPrefix(refused.Handoff.Detail, "Pull Request #2 could not be merged: ") {
		t.Errorf("refused() detail = %q, want it to say the Pull Request could not be merged", refused.Handoff.Detail)
	}
}
