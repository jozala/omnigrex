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
	ErrMissingSource    = errors.New("the repository content of the Agent Profiles is required")
)

// Content is one repository's content as its integration provider serves
// it, read with the provider's own credential: the commit of the default
// branch, the files of a directory at a commit, and a file at a commit. A
// directory that the commit does not hold is an empty listing, not an
// error.
type Content interface {
	DefaultBranchCommit(ctx context.Context) (string, error)
	ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error)
	FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error)
}

// Loader loads the Agent Profiles and the repository Turn configuration of
// a repository's content.
type Loader struct {
	policies role.PolicyCatalog
	allowed  []string
}

// NewLoader returns a Loader that validates Agent Profiles against policies
// and lets a repository Turn configuration bind the allowed path
// environment variables.
func NewLoader(policies role.PolicyCatalog, allowed ...string) *Loader {
	return &Loader{policies: policies, allowed: append([]string(nil), allowed...)}
}

type Snapshot struct {
	commitSHA         string
	catalog           Catalog
	profiles          map[Name]Profile
	turnConfiguration turnconfig.Configuration
	environment       *repoenvironment.Definition
}

func (loader *Loader) Load(ctx context.Context, content Content) (Snapshot, error) {
	if loader == nil || content == nil {
		return Snapshot{}, ErrMissingSource
	}
	commitSHA, err := content.DefaultBranchCommit(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("resolve Agent Profile default-branch commit: %w", err)
	}
	if !validObjectID(commitSHA) {
		return Snapshot{}, ErrInvalidCommitSHA
	}
	rootFiles, err := content.ListDirectoryFiles(ctx, ".omnigrex", commitSHA)
	if err != nil {
		return Snapshot{}, fmt.Errorf("list turn configuration directory: %w", err)
	}
	environment, err := repositoryEnvironment(ctx, content, commitSHA, rootFiles)
	if err != nil {
		return Snapshot{}, err
	}
	turnConfiguration, err := loader.turnConfiguration(ctx, content, commitSHA, rootFiles)
	if err != nil {
		return Snapshot{}, err
	}

	profiles, err := loader.Profiles(ctx, content, commitSHA)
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
	return Snapshot{commitSHA: commitSHA, catalog: catalog, profiles: profiles, turnConfiguration: turnConfiguration, environment: environment}, nil
}

// TurnConfiguration strictly loads the repository Turn configuration at the
// exact commitSHA, which the caller resolved; a commit without one has the
// empty configuration.
func (loader *Loader) TurnConfiguration(ctx context.Context, content Content, commitSHA string) (turnconfig.Configuration, error) {
	if loader == nil || content == nil {
		return turnconfig.Configuration{}, ErrMissingSource
	}
	if !validObjectID(commitSHA) {
		return turnconfig.Configuration{}, ErrInvalidCommitSHA
	}
	rootFiles, err := content.ListDirectoryFiles(ctx, ".omnigrex", commitSHA)
	if err != nil {
		return turnconfig.Configuration{}, fmt.Errorf("list turn configuration directory: %w", err)
	}
	return loader.turnConfiguration(ctx, content, commitSHA, rootFiles)
}

// Environment strictly loads the repository environment
// (.omnigrex/environment.yaml) at the exact commitSHA, which the caller
// resolved; a commit without one has none, nil. An invalid environment is
// repoenvironment.ErrInvalid.
func (loader *Loader) Environment(ctx context.Context, content Content, commitSHA string) (*repoenvironment.Definition, error) {
	if loader == nil || content == nil {
		return nil, ErrMissingSource
	}
	if !validObjectID(commitSHA) {
		return nil, ErrInvalidCommitSHA
	}
	rootFiles, err := content.ListDirectoryFiles(ctx, ".omnigrex", commitSHA)
	if err != nil {
		return nil, fmt.Errorf("list turn configuration directory: %w", err)
	}
	return repositoryEnvironment(ctx, content, commitSHA, rootFiles)
}

// repositoryEnvironment parses the repository environment among
// rootFiles, the files of .omnigrex at commitSHA.
func repositoryEnvironment(ctx context.Context, content Content, commitSHA string, rootFiles []string) (*repoenvironment.Definition, error) {
	if !slices.Contains(rootFiles, repoenvironment.Path) {
		return nil, nil
	}
	file, err := content.FetchFile(ctx, repoenvironment.Path, commitSHA)
	if err != nil {
		return nil, fmt.Errorf("fetch repository environment: %w", err)
	}
	definition, err := repoenvironment.Parse(file)
	if err != nil {
		return nil, err
	}
	return &definition, nil
}

// turnConfiguration parses the Turn configuration among rootFiles, the
// files of .omnigrex at commitSHA.
func (loader *Loader) turnConfiguration(ctx context.Context, content Content, commitSHA string, rootFiles []string) (turnconfig.Configuration, error) {
	if !slices.Contains(rootFiles, turnconfig.Path) {
		return turnconfig.Configuration{}, nil
	}
	file, err := content.FetchFile(ctx, turnconfig.Path, commitSHA)
	if err != nil {
		return turnconfig.Configuration{}, fmt.Errorf("fetch turn configuration: %w", err)
	}
	return turnconfig.Parse(file, loader.allowed)
}

// Profiles strictly loads every Agent Profile of .omnigrex/team at the exact
// commitSHA, which the caller resolved, so that it can read other repository
// configuration at that same commit. Any invalid Profile or duplicate name
// fails the whole load.
func (loader *Loader) Profiles(ctx context.Context, content Content, commitSHA string) (map[Name]Profile, error) {
	if loader == nil || content == nil {
		return nil, ErrMissingSource
	}
	if !validObjectID(commitSHA) {
		return nil, ErrInvalidCommitSHA
	}
	paths, err := content.ListDirectoryFiles(ctx, ".omnigrex/team", commitSHA)
	if err != nil {
		return nil, fmt.Errorf("list Agent Profile directory: %w", err)
	}
	sort.Strings(paths)
	profiles := make(map[Name]Profile)
	for _, path := range paths {
		if !strings.HasSuffix(path, ".md") {
			continue
		}
		file, err := content.FetchFile(ctx, path, commitSHA)
		if err != nil {
			return nil, fmt.Errorf("fetch Agent Profile %s: %w", path, err)
		}
		profile, err := Parse(path, file, loader.policies)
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

// Profiles returns every Agent Profile of the snapshot in repository path
// order.
func (snapshot Snapshot) Profiles() []Profile {
	identities := snapshot.catalog.Identities()
	profiles := make([]Profile, 0, len(identities))
	for _, identity := range identities {
		profiles = append(profiles, snapshot.profiles[identity.Name])
	}
	return profiles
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
