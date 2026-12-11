package github

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
)

// configure is the GitHub provider's validation of a repository's
// configuration at the commit of a loaded Definition set
// (definition.Provider.Configure), which binding and omnigrex doctor share:
// the repository's GitHub settings file must load (Q19), and no Definition
// of the set may name the COMPLETED or the Human Handoff label it projects
// (projectedLabelConflict). The Set keeps the loaded settings.
func configure(ctx context.Context, source definition.Source, credential, owner, repository string, set definition.Set) (any, error) {
	settings, err := loadSettings(ctx, source, credential, owner, repository, set.CommitSHA())
	if errors.Is(err, githubsettings.ErrInvalid) {
		return nil, &definition.ConfigurationError{Reason: fmt.Errorf("the GitHub settings file of the default branch does not load: %w", err)}
	}
	if err != nil {
		return nil, err
	}
	if reason, conflict := projectedLabelConflict(set, settings); conflict {
		return nil, &definition.ConfigurationError{Reason: errors.New("the labels of the default branch conflict: " + reason)}
	}
	return settings, nil
}

// loadSettings loads the repository's GitHub settings file at commit; a
// commit without one has the default settings. As the Agent Profile loader
// does for its optional files, it reads the file only when the .omnigrex
// directory of the commit lists it.
func loadSettings(ctx context.Context, source definition.Source, credential, owner, repository, commit string) (githubsettings.Settings, error) {
	files, err := source.ListRepositoryDirectoryFiles(ctx, credential, owner, repository, path.Dir(githubsettings.Path), commit)
	if err != nil {
		return githubsettings.Settings{}, fmt.Errorf("list %s at %s: %w", path.Dir(githubsettings.Path), commit, err)
	}
	if !slices.Contains(files, githubsettings.Path) {
		return githubsettings.Default(), nil
	}
	content, err := source.FetchRepositoryFile(ctx, credential, owner, repository, githubsettings.Path, commit)
	if err != nil {
		return githubsettings.Settings{}, fmt.Errorf("read %s at %s: %w", githubsettings.Path, commit, err)
	}
	return githubsettings.Parse(content)
}

// projectedLabelConflict reports a Definition of the set that names the
// COMPLETED or the Human Handoff label of the repository's GitHub settings,
// in any case, as a status label or in a label action, hooks included:
// those labels are Omnigrex's own labels of the repository (Q12, Q19, Q28),
// so such a Definition is invalid there, as any invalid Definition fails
// the whole load (Q7).
func projectedLabelConflict(set definition.Set, settings githubsettings.Settings) (string, bool) {
	projected := map[string]string{settings.CompletedLabel: "COMPLETED", settings.HumanHandoffLabel: "Human Handoff"}
	for _, name := range set.Names() {
		loaded, _ := set.Definition(name)
		for _, label := range Labels(loaded) {
			for _, own := range settings.Labels() {
				if githubsettings.SameLabel(label, own) {
					return fmt.Sprintf("the Workflow `%s` names the label `%s`, which is the %s label `%s` of %s.", name, label, projected[own], own, githubsettings.Path), true
				}
			}
		}
	}
	return "", false
}

// PresentationLabels are the COMPLETED and Human Handoff labels of the
// GitHub settings that a Set loaded for the GitHub provider holds, which an
// Attempt that starts on the Set records (V5 r1) until V12 replaces them
// with the Definition's indicators.
func PresentationLabels(set definition.Set) (completed, handoff string, err error) {
	settings, loaded := set.Configuration().(githubsettings.Settings)
	if !loaded {
		return "", "", fmt.Errorf("the Workflow Definitions at %s were not loaded for the GitHub provider", set.CommitSHA())
	}
	return settings.CompletedLabel, settings.HumanHandoffLabel, nil
}
