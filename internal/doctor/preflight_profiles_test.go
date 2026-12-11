package doctor

// Phase-two slice F2d, orchestrator decision on the F2d test ambiguities
// (2026-12-11), from Q3 and decision 0078: a repository without a Workflow
// Definition does nothing, so a missing .omnigrex/workflows directory (a 404
// from the Contents API) is an empty set; the agent-profiles check passes
// and reports, as a Notice, that the repository has no Workflow Definitions
// so binding labels will be rejected. Every Agent Profile in .omnigrex/team/
// is validated whether or not a Definition names it, as the Definition load
// fails on any invalid Agent Profile.
//
// A Notice is a check outcome that passes with a message: the Runner
// reports it as Result.Notice with a nil Err, and the doctor command prints
// it after PASS.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/role"
)

func TestRunnerReportsANoticeAsAPassingResult(t *testing.T) {
	runner, err := NewRunner(time.Second, []Check{
		{Name: "noted", Run: func(context.Context) error { return Notice("nothing to check yet") }},
		{Name: "plain", Run: func(context.Context) error { return nil }},
	})
	if err != nil {
		t.Fatal(err)
	}
	results := runner.Run(context.Background())
	if len(results) != 2 || results[0].Err != nil || results[0].Notice != "nothing to check yet" || results[1].Err != nil || results[1].Notice != "" {
		t.Fatalf("results = %#v, want the notice as a passing result", results)
	}
}

// A repository without .omnigrex/workflows passes the agent-profiles check
// with a notice, and its Agent Profiles are still loaded and validated.
func TestPreflightPassesWithANoticeWithoutWorkflowDefinitions(t *testing.T) {
	files := map[string]string{
		".omnigrex/team/developer.md": preflightProfile("developer", role.Developer, "openai/gpt-4o-mini"),
		".omnigrex/team/reviewer.md":  preflightProfile("reviewer", role.Reviewer, "anthropic/claude-sonnet-4-5"),
	}
	state, fake, qualified := repositoryPreflight(t, files)
	err := state.checkAgentProfiles(context.Background())
	var notice Notice
	if !errors.As(err, &notice) {
		t.Fatalf("agent-profiles check without .omnigrex/workflows: error = %v, want a Notice", err)
	}
	text := strings.ToLower(string(notice))
	if !strings.Contains(text, "no workflow definitions") || !strings.Contains(text, "binding label") {
		t.Errorf("notice %q does not say that the repository has no Workflow Definitions so binding labels will be rejected", notice)
	}
	listed := false
	for _, path := range fake.requestedPaths() {
		listed = listed || strings.HasSuffix(path, "/contents/.omnigrex/workflows")
	}
	if !listed {
		t.Error("preflight did not look for .omnigrex/workflows")
	}
	if len(*qualified) == 0 {
		t.Error("agent-profiles check qualified no repository environment for the repository's Profiles")
	}

	writeProviderCredentials(t, state, `{"openai":{"type":"api_key","key":"fixture-only"},"anthropic":{"type":"api_key","key":"fixture-only"}}`)
	if err := state.checkEffectiveProfiles(context.Background()); err != nil {
		t.Fatalf("effective-agent-profiles check after the notice: error = %v, want nil", err)
	}
	writeProviderCredentials(t, state, `{"openai":{"type":"api_key","key":"fixture-only"}}`)
	if err := state.checkEffectiveProfiles(context.Background()); err == nil || !strings.Contains(err.Error(), "reviewer") {
		t.Fatalf("effective-agent-profiles check without the reviewer's provider credential: error = %v, want a failure naming the reviewer Profile", err)
	}
}

// A Profile in .omnigrex/team/ that no Definition names is validated too.
func TestPreflightValidatesProfilesThatNoDefinitionNames(t *testing.T) {
	files := severalReviewerFiles()
	files[".omnigrex/team/spare-reviewer.md"] = preflightProfile("spare-reviewer", role.Reviewer, "google/gemini-2.5-pro")
	state, _, _ := repositoryPreflight(t, files)
	if err := state.checkAgentProfiles(context.Background()); err != nil {
		t.Fatalf("agent-profiles check: error = %v, want nil", err)
	}
	writeProviderCredentials(t, state, `{"openai":{"type":"api_key","key":"fixture-only"},"anthropic":{"type":"api_key","key":"fixture-only"}}`)
	err := state.checkEffectiveProfiles(context.Background())
	if err == nil || !strings.Contains(err.Error(), "spare-reviewer") {
		t.Fatalf("effective-agent-profiles check without the unnamed spare-reviewer's provider credential: error = %v, want a failure naming spare-reviewer", err)
	}
}
