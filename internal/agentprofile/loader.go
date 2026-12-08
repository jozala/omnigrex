package agentprofile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/jozala/omnigrex/internal/repoenvironment"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnconfig"
)

var (
	ErrInvalidCommitSHA = errors.New("invalid Agent Profile commit SHA")
	ErrMissingSource    = errors.New("Agent Profile Source is required")
)

type Source interface {
	ResolveDefaultBranchCommit(context.Context, string, string, string) (string, error)
	ListRepositoryDirectoryFiles(context.Context, string, string, string, string, string) ([]string, error)
	FetchRepositoryFile(context.Context, string, string, string, string, string) ([]byte, error)
}

type Loader struct {
	source   Source
	policies role.PolicyCatalog
	allowed  []string
}

func NewLoader(source Source, policies role.PolicyCatalog, allowed ...string) *Loader {
	return &Loader{source: source, policies: policies, allowed: append([]string(nil), allowed...)}
}

type Snapshot struct {
	commitSHA         string
	catalog           Catalog
	policies          role.PolicyCatalog
	profiles          map[Name]Profile
	turnConfiguration turnconfig.Configuration
	environment       *repoenvironment.Definition
}

func (loader *Loader) Load(ctx context.Context, credential, owner, repository string) (Snapshot, error) {
	if loader == nil || loader.source == nil {
		return Snapshot{}, ErrMissingSource
	}
	commitSHA, err := loader.source.ResolveDefaultBranchCommit(ctx, credential, owner, repository)
	if err != nil {
		return Snapshot{}, fmt.Errorf("resolve Agent Profile default-branch commit: %w", err)
	}
	if !validObjectID(commitSHA) {
		return Snapshot{}, ErrInvalidCommitSHA
	}
	var environment *repoenvironment.Definition
	rootFiles, err := loader.source.ListRepositoryDirectoryFiles(ctx, credential, owner, repository, ".omnigrex", commitSHA)
	if err != nil {
		return Snapshot{}, fmt.Errorf("list turn configuration directory: %w", err)
	}
	for _, file := range rootFiles {
		if file == repoenvironment.Path {
			content, err := loader.source.FetchRepositoryFile(ctx, credential, owner, repository, file, commitSHA)
			if err != nil {
				return Snapshot{}, fmt.Errorf("fetch repository environment: %w", err)
			}
			definition, err := repoenvironment.Parse(content)
			if err != nil {
				return Snapshot{}, err
			}
			environment = &definition
		}
	}
	turnConfiguration, err := loader.turnConfiguration(ctx, credential, owner, repository, commitSHA, rootFiles)
	if err != nil {
		return Snapshot{}, err
	}

	profiles, err := loader.Profiles(ctx, credential, owner, repository, commitSHA)
	if err != nil {
		return Snapshot{}, err
	}
	identities := make([]Identity, 0, len(profiles))
	for _, profile := range profiles {
		identities = append(identities, Identity{Name: profile.Name(), Role: profile.Role(), Path: profile.Path()})
	}
	// The catalog keeps the repository path order of the discovered files.
	slices.SortFunc(identities, func(left, right Identity) int { return strings.Compare(left.Path, right.Path) })
	catalog, err := NewCatalog(identities)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{commitSHA: commitSHA, catalog: catalog, policies: loader.policies, profiles: profiles, turnConfiguration: turnConfiguration, environment: environment}, nil
}

// TurnConfiguration strictly loads the repository Turn configuration at the
// exact commitSHA, which the caller resolved; a commit without one has the
// empty configuration.
func (loader *Loader) TurnConfiguration(ctx context.Context, credential, owner, repository, commitSHA string) (turnconfig.Configuration, error) {
	if loader == nil || loader.source == nil {
		return turnconfig.Configuration{}, ErrMissingSource
	}
	if !validObjectID(commitSHA) {
		return turnconfig.Configuration{}, ErrInvalidCommitSHA
	}
	rootFiles, err := loader.source.ListRepositoryDirectoryFiles(ctx, credential, owner, repository, ".omnigrex", commitSHA)
	if err != nil {
		return turnconfig.Configuration{}, fmt.Errorf("list turn configuration directory: %w", err)
	}
	return loader.turnConfiguration(ctx, credential, owner, repository, commitSHA, rootFiles)
}

// turnConfiguration parses the Turn configuration among rootFiles, the
// files of .omnigrex at commitSHA.
func (loader *Loader) turnConfiguration(ctx context.Context, credential, owner, repository, commitSHA string, rootFiles []string) (turnconfig.Configuration, error) {
	if !slices.Contains(rootFiles, turnconfig.Path) {
		return turnconfig.Configuration{}, nil
	}
	content, err := loader.source.FetchRepositoryFile(ctx, credential, owner, repository, turnconfig.Path, commitSHA)
	if err != nil {
		return turnconfig.Configuration{}, fmt.Errorf("fetch turn configuration: %w", err)
	}
	return turnconfig.Parse(content, loader.allowed)
}

// Profiles strictly loads every Agent Profile of .omnigrex/team at the exact
// commitSHA, which the caller resolved, so that it can read other repository
// configuration at that same commit. Any invalid Profile or duplicate name
// fails the whole load.
func (loader *Loader) Profiles(ctx context.Context, credential, owner, repository, commitSHA string) (map[Name]Profile, error) {
	if loader == nil || loader.source == nil {
		return nil, ErrMissingSource
	}
	if !validObjectID(commitSHA) {
		return nil, ErrInvalidCommitSHA
	}
	paths, err := loader.source.ListRepositoryDirectoryFiles(ctx, credential, owner, repository, ".omnigrex/team", commitSHA)
	if err != nil {
		return nil, fmt.Errorf("list Agent Profile directory: %w", err)
	}
	sort.Strings(paths)
	profiles := make(map[Name]Profile)
	for _, path := range paths {
		if !strings.HasSuffix(path, ".md") {
			continue
		}
		content, err := loader.source.FetchRepositoryFile(ctx, credential, owner, repository, path, commitSHA)
		if err != nil {
			return nil, fmt.Errorf("fetch Agent Profile %s: %w", path, err)
		}
		profile, err := Parse(path, content, loader.policies)
		if err != nil {
			return nil, fmt.Errorf("parse Agent Profile %s: %w", path, err)
		}
		if _, duplicate := profiles[profile.Name()]; duplicate {
			return nil, fmt.Errorf("%w: duplicate name %q", ErrInvalidCatalog, profile.Name())
		}
		profiles[profile.Name()] = profile
	}
	return profiles, nil
}

func (snapshot Snapshot) Environment() *repoenvironment.Definition {
	if snapshot.environment == nil {
		return nil
	}
	definition := *snapshot.environment
	definition.Requirements = slices.Clone(definition.Requirements)
	return &definition
}

func (snapshot Snapshot) CommitSHA() string { return snapshot.commitSHA }
func (snapshot Snapshot) TurnConfiguration() turnconfig.Configuration {
	return turnconfig.Configuration{
		Directories: maps.Clone(snapshot.turnConfiguration.Directories),
		Environment: maps.Clone(snapshot.turnConfiguration.Environment),
	}
}

func (snapshot Snapshot) Profile(name Name) (Profile, bool) {
	profile, ok := snapshot.profiles[name]
	return profile, ok
}

// Select applies a selection policy to the complete discovered catalog.
func (snapshot Snapshot) Select(selector Selector) (Selection, error) {
	if selector == nil {
		return Selection{}, ErrInvalidSelection
	}
	return selector.Select(snapshot.catalog, snapshot.policies)
}

// SelectRole applies selection only to the Stage being prepared. Optional planning
// configuration must not become a prerequisite for direct development.
func (snapshot Snapshot) SelectRole(selector Selector, roleID role.ID) (Selection, error) {
	if selector == nil {
		return Selection{}, ErrInvalidSelection
	}
	policy, ok := snapshot.policies.Lookup(roleID)
	if !ok {
		return Selection{}, fmt.Errorf("%w: no policy for Role %s", ErrInvalidSelection, roleID)
	}
	identities := []Identity{}
	for _, identity := range snapshot.catalog.Identities() {
		if identity.Role == roleID {
			identities = append(identities, identity)
		}
	}
	if len(identities) == 0 {
		return Selection{}, fmt.Errorf("%w: add a %s Agent Profile under .omnigrex/team/ before invoking this Role", ErrInvalidSelection, roleID)
	}
	catalog, err := NewCatalog(identities)
	if err != nil {
		return Selection{}, err
	}
	policies, err := role.NewPolicyCatalog([]role.ID{roleID}, []role.Policy{policy})
	if err != nil {
		return Selection{}, err
	}
	return selector.Select(catalog, policies)
}

func validObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			lower := character | 0x20
			if lower < 'a' || lower > 'f' {
				return false
			}
		}
	}
	return true
}
