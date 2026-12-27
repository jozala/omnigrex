package doctor

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/role"
)

// settingDefinition is a Workflow of one Developer Stage with the top-level
// members, the triggers beside workflow.started, and the actions of its outcome.
func settingDefinition(members, triggers, actions string) string {
	if actions != "" {
		actions = "        actions:\n" + actions
	}
	return "version: 1\n" + members + `stages:
  development:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
` + triggers + `    outcomes:
      published:
        kind: change_proposal_published
` + actions
}

// The kinds that belong to the collaboration on GitHub (UI-Q14).
const (
	labelKind       = "github_label"
	commentKind     = "github_comment"
	addLabelKind    = "github_label_add"
	removeLabelKind = "github_label_remove"
)

// settingDefinitions are Workflows by name, each with the collaboration kinds
// that it uses. One uses none, but a push, which belongs to the Code Host.
var settingDefinitions = map[string]struct {
	document string
	kinds    []string
}{
	"triggered": {settingDefinition("", "      - github_label: work:again\n", ""), []string{labelKind}},
	"indicated": {settingDefinition("states:\n  idle: {github_label: omnigrex:idle}\n", "", ""), []string{labelKind}},
	"commented": {settingDefinition("", "", "          - github_comment: It is published.\n"), []string{commentKind}},
	"relabelled": {settingDefinition("", "", "          - github_label_add: work:open\n            on: change_proposal\n          - github_label_remove: work:planned\n"),
		[]string{addLabelKind, removeLabelKind}},
	"unaffected": {settingDefinition("", "      - github_push: change_proposal\n", ""), nil},
}

// settingNotice is the notice of the agent-profiles check, "" for none, on a
// repository of the settingDefinitions names, with OMNIGREX_GITHUB_COLLABORATION
// set to value. It stops the test when the check fails.
func settingNotice(t *testing.T, value string, names ...string) string {
	t.Helper()
	files := map[string]string{".omnigrex/team/developer.md": preflightProfile("developer", role.Developer, "openai/gpt-4o-mini")}
	for _, name := range names {
		files[".omnigrex/workflows/"+name+".yaml"] = settingDefinitions[name].document
	}
	state, _, _ := repositoryPreflight(t, files)
	environment := map[string]string{
		"OMNIGREX_GITHUB_COLLABORATION":              value,
		"OMNIGREX_PI_IMAGE":                          state.settings.PiImage,
		"OMNIGREX_PI_PLATFORM":                       "linux/amd64",
		"OMNIGREX_GITHUB_DEVELOPER_APP_ID":           "101",
		"OMNIGREX_GITHUB_REVIEWER_APP_ID":            "202",
		"OMNIGREX_GITHUB_DEVELOPER_PRIVATE_KEY_FILE": "/secrets/developer.pem",
		"OMNIGREX_GITHUB_REVIEWER_PRIVATE_KEY_FILE":  "/secrets/reviewer.pem",
		"OMNIGREX_GITHUB_WEBHOOK_SECRET_FILE":        "/secrets/webhook",
		"OMNIGREX_PROVIDER_CREDENTIALS_FILE":         "/secrets/provider.json",
	}
	settings, err := config.Load(func(key string) string { return environment[key] })
	if err != nil {
		t.Fatalf("load the settings: %v", err)
	}
	settings.GitHubAPIURL, settings.ReadinessTimeout = state.settings.GitHubAPIURL, state.settings.ReadinessTimeout
	state.settings = settings

	err = state.checkAgentProfiles(context.Background())
	var notice Notice
	if err != nil && !errors.As(err, &notice) {
		t.Fatalf("the agent-profiles check of %q failed, want it to pass: doctor reports and enforces nothing: %v", names, err)
	}
	return string(notice)
}

// doctor-reports-kinds-without-effect (UI-Q14; M8 plan section 2.8): with the
// integration off, doctor passes and names each Workflow Definition with the
// kinds in it that have no effect, and no other. With it on, which is the
// default, it says nothing of the kind.
func TestDoctorReportsKindsWithoutEffect(t *testing.T) {
	t.Parallel()
	allKinds := []string{labelKind, commentKind, addLabelKind, removeLabelKind}
	word := func(text string) *regexp.Regexp { return regexp.MustCompile(`\b` + text + `\b`) }
	var all []string
	for name, definition := range settingDefinitions {
		all = append(all, name)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			notice := settingNotice(t, "off", name)
			if len(definition.kinds) == 0 {
				if notice != "" {
					t.Errorf("notice = %q, want none for a Definition whose kinds all have an effect", notice)
				}
				return
			}
			if !word(name).MatchString(notice) {
				t.Errorf("notice = %q, want it to name the Definition %s", notice, name)
			}
			used := strings.Join(definition.kinds, " ")
			for _, kind := range allKinds {
				if named, want := word(kind).MatchString(notice), word(kind).MatchString(used); named != want {
					t.Errorf("notice = %q names %s: %t, want %t", notice, kind, named, want)
				}
			}
		})
	}
	t.Run("several Definitions", func(t *testing.T) {
		t.Parallel()
		notice := settingNotice(t, "off", all...)
		for name, definition := range settingDefinitions {
			if named, want := word(name).MatchString(notice), len(definition.kinds) != 0; named != want {
				t.Errorf("notice = %q names the Definition %s: %t, want %t", notice, name, named, want)
			}
		}
	})
	for _, value := range []string{"on", ""} {
		t.Run("on by "+value, func(t *testing.T) {
			t.Parallel()
			if notice := settingNotice(t, value, all...); notice != "" {
				t.Errorf("notice = %q with the integration on, want none", notice)
			}
		})
	}
}
