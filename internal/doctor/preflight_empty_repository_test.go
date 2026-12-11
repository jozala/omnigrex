package doctor

// F2d fix round 1, nit 3 (Q3): a repository without Workflow Definitions
// does nothing, so the agent-profiles check passes with the no-Definitions
// notice also when the repository has no .omnigrex directory, no
// .omnigrex/team directory, or no Agent Profile. A Definition that names a
// Profile still fails the check when .omnigrex/team is missing.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPreflightPassesWithANoticeWithoutAnyRepositoryConfiguration(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no .omnigrex directory":       {"README.md": "Widgets.\n"},
		"no .omnigrex/team directory":  {".omnigrex/turn-configuration.yaml": "version: 1\n"},
		"no Agent Profile in the team": {".omnigrex/team/README.txt": "Not a Profile.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			state, _, qualified := repositoryPreflight(t, files)
			err := state.checkAgentProfiles(context.Background())
			var notice Notice
			if !errors.As(err, &notice) || !strings.Contains(strings.ToLower(string(notice)), "no workflow definitions") {
				t.Fatalf("agent-profiles check of a repository without configuration: error = %v, want the no-Definitions notice", err)
			}
			if len(*qualified) != 0 {
				t.Errorf("agent-profiles check qualified %d repository environments without Agent Profiles", len(*qualified))
			}
			writeProviderCredentials(t, state, `{"openai":{"type":"api_key","key":"fixture-only"}}`)
			if err := state.checkEffectiveProfiles(context.Background()); err != nil {
				t.Fatalf("effective-agent-profiles check without Agent Profiles: error = %v, want nil", err)
			}
		})
	}
}

func TestPreflightReportsADefinitionWithoutTheTeamDirectory(t *testing.T) {
	state, _, _ := repositoryPreflight(t, map[string]string{preflightWorkflow: twoReviewerDefinition})
	err := state.checkAgentProfiles(context.Background())
	var notice Notice
	if err == nil || errors.As(err, &notice) || !strings.Contains(err.Error(), "developer") || !strings.Contains(err.Error(), preflightWorkflow) {
		t.Fatalf("agent-profiles check of a Definition without .omnigrex/team: error = %v, want the Definition loader's missing-Profile error", err)
	}
}

// F2d fix round 1, nit 4: only a Notice that a check returns itself passes;
// a failure that wraps one stays a failure.
func TestRunnerReportsAWrappedNoticeAsAFailure(t *testing.T) {
	runner, err := NewRunner(time.Second, []Check{
		{Name: "wrapped", Run: func(context.Context) error {
			return fmt.Errorf("check failed: %w", errors.Join(Notice("nothing to check yet"), errors.New("cause")))
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	results := runner.Run(context.Background())
	if len(results) != 1 || results[0].Err == nil || results[0].Notice != "" {
		t.Fatalf("results = %#v, want the wrapped notice reported as a failure", results)
	}
}
