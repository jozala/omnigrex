package definition

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
)

// Source reads repository files at exact commits. A missing directory is an
// empty listing, not an error.
type Source interface {
	ResolveDefaultBranchCommit(ctx context.Context, credential, owner, repository string) (string, error)
	ListRepositoryDirectoryFiles(ctx context.Context, credential, owner, repository, directory, commitSHA string) ([]string, error)
	FetchRepositoryFile(ctx context.Context, credential, owner, repository, path, commitSHA string) ([]byte, error)
}

// Loader loads every Definition of a repository's default branch, following
// the Agent Profile loader (Q7, plan section 6.6).
type Loader struct {
	source   Source
	profiles *agentprofile.Loader
	provider Provider
}

// NewLoader returns a Loader that reads through source, validates Agent
// Profiles against policies, and validates every Definition for provider,
// the provider of the Work Items whose Definitions it loads (Q29, Q33).
func NewLoader(source Source, policies role.PolicyCatalog, provider Provider) *Loader {
	loader := &Loader{source: source, provider: provider}
	if source != nil {
		loader.profiles = agentprofile.NewLoader(source, policies)
	}
	return loader
}

// Set is every Definition of one exact default-branch commit, with the Agent
// Profiles of that commit that their Stages bind.
type Set struct {
	commitSHA   string
	definitions map[string]Definition
	profiles    map[agentprofile.Name]agentprofile.Profile
	// configuration is the provider's configuration of the repository at
	// the commit (Provider.Configure).
	configuration any
}

// Load resolves the default branch once and reads every Definition and Agent
// Profile at that exact commit. Any invalid file, a Definition with no Stage that
// workflow.started activates, which could never start (Q11), a Stage with
// an outcome kind whose evidence the Loader's provider cannot verify, a
// Stage whose Agent Profile the commit does not hold, a Stage whose
// Profile's Role may not declare one of its outcome kinds, which could
// never complete fails the whole load with ErrInvalidDefinition: no
// Definition of the commit is usable then (Q7, Q18, Q19, Q33).
// Other failures are reads that a later attempt may get past. A Set that
// starts an Attempt is configured too (Configured).
func (loader *Loader) Load(ctx context.Context, credential, owner, repository string) (Set, error) {
	if loader == nil || loader.source == nil {
		return Set{}, ErrMissingSource
	}
	commitSHA, err := loader.source.ResolveDefaultBranchCommit(ctx, credential, owner, repository)
	if err != nil {
		return Set{}, fmt.Errorf("resolve the Workflow Definition default-branch commit: %w", err)
	}
	if !validCommitSHA(commitSHA) {
		return Set{}, ErrInvalidCommitSHA
	}
	paths, err := loader.source.ListRepositoryDirectoryFiles(ctx, credential, owner, repository, Directory, commitSHA)
	if err != nil {
		return Set{}, fmt.Errorf("list the Workflow Definition directory: %w", err)
	}
	set := Set{commitSHA: commitSHA, definitions: map[string]Definition{}, profiles: map[agentprofile.Name]agentprofile.Profile{}}
	if len(paths) == 0 {
		return set, nil
	}
	files := map[string]string{}
	for _, path := range slices.Sorted(slices.Values(paths)) {
		content, err := loader.source.FetchRepositoryFile(ctx, credential, owner, repository, path, commitSHA)
		if err != nil {
			return Set{}, fmt.Errorf("fetch the Workflow Definition %s: %w", path, err)
		}
		definition, err := Parse(path, content)
		if err != nil {
			return Set{}, err
		}
		if _, found := definition.Activated(EventWorkflowStarted); !found {
			return Set{}, fmt.Errorf("%w %s: no Stage of Workflow `%s` is activated by %s, so it could never start", ErrInvalidDefinition, path, definition.Name(), EventWorkflowStarted)
		}
		for _, stageName := range definition.StageNames() {
			if kinds := definition.stages[stageName].unverifiableKinds(loader.provider); len(kinds) > 0 {
				return Set{}, fmt.Errorf("%w %s: Stage %s has outcomes of the kinds %s, whose evidence the %s provider cannot verify", ErrInvalidDefinition, path, stageName, strings.Join(kinds, ", "), loader.provider.Name)
			}
		}
		set.definitions[definition.Name()] = definition
		files[definition.Name()] = path
	}
	profiles, err := loader.profiles.Profiles(ctx, credential, owner, repository, commitSHA)
	if err != nil {
		if errors.Is(err, agentprofile.ErrInvalidProfile) || errors.Is(err, agentprofile.ErrProfileTooLarge) || errors.Is(err, agentprofile.ErrInvalidCatalog) {
			return Set{}, fmt.Errorf("%w: the Agent Profiles at %s: %w", ErrInvalidDefinition, commitSHA, err)
		}
		return Set{}, fmt.Errorf("load the Agent Profiles at %s: %w", commitSHA, err)
	}
	for _, name := range set.Names() {
		for _, stageName := range set.definitions[name].StageNames() {
			stage := set.definitions[name].stages[stageName]
			if stage.profile == "" {
				continue
			}
			profile, found := profiles[agentprofile.Name(stage.profile)]
			if !found {
				return Set{}, fmt.Errorf("%w %s: Stage %s binds the Agent Profile %s, which .omnigrex/team does not hold at %s", ErrInvalidDefinition, files[name], stageName, stage.profile, commitSHA)
			}
			if kinds := stage.undeclarableKinds(profile.Role()); len(kinds) > 0 {
				return Set{}, fmt.Errorf("%w %s: Stage %s binds the Agent Profile %s of Role %s, which may not declare its outcome kinds %s", ErrInvalidDefinition, files[name], stageName, stage.profile, profile.Role(), strings.Join(kinds, ", "))
			}
			set.profiles[profile.Name()] = profile
		}
	}
	return set, nil
}

// Configured returns set with the provider's configuration of the
// repository at the Set's commit (Provider.Configure), which a Set needs to
// start an Attempt. Load and Configured together are the validation of the
// repository configuration that binding and omnigrex doctor share; the
// configuration is read only once a Workflow is about to start, as the
// settings were read before the provider boundary. A configuration that is
// invalid there is a *ConfigurationError, which fails like an invalid load.
func (loader *Loader) Configured(ctx context.Context, credential, owner, repository string, set Set) (Set, error) {
	if loader.provider.Configure == nil {
		return set, nil
	}
	configuration, err := loader.provider.Configure(ctx, loader.source, credential, owner, repository, set)
	if err != nil {
		return Set{}, err
	}
	set.configuration = configuration
	return set, nil
}

// Configuration is the provider's configuration of the repository at the
// Set's commit (Configured), or nil for a Set that was not configured.
func (set Set) Configuration() any { return set.configuration }

// CommitSHA is the default-branch commit the Set was loaded from.
func (set Set) CommitSHA() string { return set.commitSHA }

// Names returns the Workflow names, sorted.
func (set Set) Names() []string { return slices.Sorted(maps.Keys(set.definitions)) }

// Definition returns the named Workflow's Definition.
func (set Set) Definition(name string) (Definition, bool) {
	definition, found := set.definitions[name]
	return definition, found
}

// Profile returns an Agent Profile of the Set's commit that a Stage binds.
func (set Set) Profile(name string) (agentprofile.Profile, bool) {
	profile, found := set.profiles[agentprofile.Name(name)]
	return profile, found
}
