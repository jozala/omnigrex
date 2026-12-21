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

// Content is one repository's content as its integration provider serves
// it, the Agent Profile loader's (agentprofile.Content): the provider holds
// the credential and the repository it reads with, and a directory that the
// commit does not hold is an empty listing, not an error.
type Content = agentprofile.Content

// Loader loads every Definition of a repository's default branch, following
// the Agent Profile loader (Q7, plan section 6.6).
type Loader struct {
	profiles *agentprofile.Loader
	provider Provider
}

// NewLoader returns a Loader that validates Agent Profiles against policies
// and every Definition for provider, the provider of the Work Items whose
// Definitions it loads (Q29, Q33).
func NewLoader(policies role.PolicyCatalog, provider Provider) *Loader {
	return &Loader{profiles: agentprofile.NewLoader(policies), provider: provider}
}

// Set is every Definition of one exact default-branch commit, with the Agent
// Profiles of that commit that their Stages bind.
type Set struct {
	commitSHA   string
	definitions map[string]Definition
	profiles    map[agentprofile.Name]agentprofile.Profile
}

// Load resolves the default branch once and reads every Definition and Agent
// Profile at that exact commit. Any invalid file, a Definition with no Stage that
// workflow.started activates, which could never start (Q11), a Stage with
// an outcome kind whose evidence the Loader's provider cannot verify, a
// started_by that names a Workflow the commit does not define (M7-Q49), a
// from: started trigger of an event that no Workflow it may start sends
// with to: source (M7-Q67), a
// Stage whose Agent Profile the commit does not hold, a Stage whose
// Profile's Role may not declare one of its outcome kinds, which could
// never complete fails the whole load with ErrInvalidDefinition: no
// Definition of the commit is usable then (Q7, Q18, Q19, Q33).
// Other failures are reads that a later attempt may get past. Load is the
// validation of the repository configuration that binding and omnigrex
// doctor share: the providers' rules of a Definition, such as the GitHub
// provider's label and indicator rules, are part of Parse (RegisterRule).
func (loader *Loader) Load(ctx context.Context, content Content) (Set, error) {
	if loader == nil || content == nil {
		return Set{}, ErrMissingSource
	}
	commitSHA, err := content.DefaultBranchCommit(ctx)
	if err != nil {
		return Set{}, fmt.Errorf("resolve the Workflow Definition default-branch commit: %w", err)
	}
	if !validCommitSHA(commitSHA) {
		return Set{}, ErrInvalidCommitSHA
	}
	paths, err := content.ListDirectoryFiles(ctx, Directory, commitSHA)
	if err != nil {
		return Set{}, fmt.Errorf("list the Workflow Definition directory: %w", err)
	}
	set := Set{commitSHA: commitSHA, definitions: map[string]Definition{}, profiles: map[agentprofile.Name]agentprofile.Profile{}}
	if len(paths) == 0 {
		return set, nil
	}
	files := map[string]string{}
	for _, path := range slices.Sorted(slices.Values(paths)) {
		file, err := content.FetchFile(ctx, path, commitSHA)
		if err != nil {
			return Set{}, fmt.Errorf("fetch the Workflow Definition %s: %w", path, err)
		}
		definition, err := Parse(path, file)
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
	for _, name := range set.Names() {
		for _, source := range set.definitions[name].StartedBy() {
			if _, found := set.definitions[source]; !found {
				return Set{}, fmt.Errorf("%w %s: started_by names the Workflow `%s`, which the default branch at %s does not define under %s", ErrInvalidDefinition, files[name], source, commitSHA, Directory)
			}
		}
	}
	for _, name := range set.Names() {
		if err := set.validateStartedSubscriptions(name); err != nil {
			return Set{}, fmt.Errorf("%w %s: %w", ErrInvalidDefinition, files[name], err)
		}
	}
	profiles, err := loader.profiles.Profiles(ctx, content, commitSHA)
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

// validateStartedSubscriptions checks every from: started trigger of the
// Workflow name across the Set's Definitions (M7-Q67): a Workflow whose
// started_by admits name sends its event with to: source, unless Omnigrex
// itself sends it, such as work_item.closed (M7-Q78). An event that a
// Workflow sends needs no subscriber, since an unsubscribed event is only
// logged (M7-Q24).
func (set Set) validateStartedSubscriptions(name string) error {
	subscriber := set.definitions[name]
	for _, stageName := range subscriber.StageNames() {
		for _, trigger := range subscriber.stages[stageName].triggers {
			if !trigger.startedEvent() || builtinStartedEvents[trigger.value] {
				continue
			}
			if !slices.ContainsFunc(set.Names(), func(sender string) bool {
				_, admitted := set.definitions[sender].MaxPerSource(name)
				return admitted && set.definitions[sender].sends(trigger.value)
			}) {
				return fmt.Errorf("Stage %s subscribes with %s: %s to the event %s, which no Workflow whose started_by admits `%s` sends with %s: %s",
					stageName, memberFrom, FromStarted, trigger.value, name, memberTo, ToSource)
			}
		}
	}
	return nil
}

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
