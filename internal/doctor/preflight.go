package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/profilelaunch"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
)

// Database is the read-only PostgreSQL port of the production checks.
type Database interface {
	runtimeprofile.ProtectedBindingSource
	runtimeprofile.ContractSource
	// CheckMigrations verifies that the schema is exactly the embedded migration set.
	CheckMigrations(context.Context) error
	CheckPendingRuntimeProfileCompatibility(context.Context, runtimeprofile.Profile) error
	Close()
}

// Production binds the production checks to the composition root.
type Production struct {
	// OpenDatabase opens the read-only PostgreSQL port.
	OpenDatabase func(ctx context.Context, databaseURL, passwordFile string) (Database, error)
}

type productionState struct {
	settings     config.Config
	repo         Repository
	openDatabase func(context.Context, string, string) (Database, error)

	runtimeProfile             runtimeprofile.Profile
	runtimeProfiles            []runtimeprofile.Profile
	registry                   runtimeprofile.Registry
	database                   Database
	api                        *githubapi.APIClient
	developer                  *githubapi.AppJWTSigner
	reviewer                   *githubapi.AppJWTSigner
	developerToken             string
	reviewerToken              string
	profiles                   agentprofile.Snapshot
	profilesLoaded             bool
	effectiveProfilesLoaded    bool
	operatorInstructions       agentinstructions.Operator
	operatorInstructionsLoaded bool

	// repositoryEnvironment qualifies a Runtime Profile with the
	// repository's environment on the execution backend; nil means
	// composition.CheckConfiguredRepositoryEnvironment with the settings.
	repositoryEnvironment func(context.Context, runtimeprofile.Profile) error
}

// Run runs read-only deployment and repository checks in deterministic order.
// GitHub installation-token creation is the only non-GET external request; it does not mutate repository content.
func (production Production) Run(ctx context.Context, settings config.Config, repository Repository) ([]Result, error) {
	if production.OpenDatabase == nil {
		return nil, errors.New("doctor database port is not configured")
	}
	state := &productionState{settings: settings, repo: repository, openDatabase: production.OpenDatabase}
	defer state.close()
	runner, err := NewRunner(settings.ReadinessTimeout, state.checks())
	if err != nil {
		return nil, err
	}
	return runner.Run(ctx), nil
}

// checks are the checks of doctor in the order in which they run.
func (state *productionState) checks() []Check {
	settings := state.settings
	return []Check{
		{Name: "operator-agent-instructions", Run: state.checkOperatorInstructions},
		{Name: "runtime-profile-contract", Run: state.checkRuntimeProfile},
		{Name: "runtime-profile-compatibility-artifact", Run: state.checkCompatibilityArtifact},
		{Name: "provider-credentials", Run: state.checkProviderCredentials},
		{Name: "github-webhook-secret", Run: func(context.Context) error { return validateNonemptyFile(settings.GitHubWebhookSecretFile) }},
		{Name: "developer-github-app-key", Run: state.checkDeveloperKey},
		{Name: "reviewer-github-app-key", Run: state.checkReviewerKey},
		{Name: "github-app-role-separation", Run: state.checkRoleSeparation},
		{Name: "postgres-connectivity", Run: state.checkDatabase},
		{Name: "postgres-schema", Run: state.checkDatabaseSchema},
		{Name: backendResourcesName(settings), Run: state.checkDockerResources},
		{Name: "runtime-profile-image", Run: state.checkRuntimeImage},
		{Name: "pi-runtime", Run: state.checkAgentRuntime},
		{Name: "protected-runtime-profiles", Run: state.checkProtectedRuntimeProfiles},
		{Name: "pending-runtime-profile-compatibility", Run: state.checkPendingRuntimeCompatibility},
		{Name: "developer-github-installation", Run: state.checkDeveloperInstallation},
		{Name: "reviewer-github-installation", Run: state.checkReviewerInstallation},
		{Name: "agent-profiles", Run: state.checkAgentProfiles},
		{Name: "openai-subscription", Run: state.checkOpenAISubscription},
		{Name: "effective-agent-profiles", Run: state.checkEffectiveProfiles},
		{Name: "effective-agent-runtimes", Run: state.checkEffectiveRuntimes},
		{Name: "mcp-endpoint", Run: state.checkMCPEndpoint},
		{Name: "ui", Run: state.checkUI},
	}
}

func (state *productionState) checkProviderCredentials(ctx context.Context) error {
	if state.settings.OpenAIAuthMode != "subscription" {
		return validateJSONObjectFile(state.settings.ProviderCredentialsFile)
	}
	bundle, err := providerauth.SubscriptionBundle(state.settings.ProviderCredentialsFile)
	clear(bundle)
	if err != nil {
		return err
	}
	return nil
}

func (state *productionState) checkOpenAISubscription(ctx context.Context) error {
	if state.settings.OpenAIAuthMode != "subscription" {
		return nil
	}
	if !state.profilesLoaded {
		return errors.New("Agent Profile check did not pass")
	}
	if !slices.ContainsFunc(state.profiles.Profiles(), agentprofile.Profile.ProviderAuthEntitled) {
		return nil
	}
	status, err := providerauth.NewAdminClient(state.settings.ProviderAuthRoot).Status(ctx)
	if err != nil {
		return err
	}
	if !status.StorageAvailable {
		return providerauth.ErrStorage
	}
	if !status.SignedIn || status.AuthBlocked {
		return providerauth.ErrAuthentication
	}
	if status.QuotaBlocked {
		return providerauth.ErrQuota
	}
	return nil
}

func backendResourcesName(settings config.Config) string {
	if settings.ExecutionBackend == "microsandbox" {
		return "microsandbox-kvm-resources"
	}
	return "docker-resources"
}

func (state *productionState) close() {
	if state.database != nil {
		state.database.Close()
	}
	state.developerToken = ""
	state.reviewerToken = ""
}

func (state *productionState) checkRuntimeProfile(context.Context) error {
	profiles, err := state.settings.RuntimeProfiles()
	if err != nil {
		return err
	}
	registry, err := runtimeprofile.NewRegistry(profiles...)
	if err != nil {
		return err
	}
	state.runtimeProfile = profiles[0]
	state.runtimeProfiles = profiles
	state.registry = registry
	return nil
}

// checkUI gives a notice of what the settings lack for people to use Omnigrex
// (UI-Q20, Q43). It cannot see whether a proxy sets the headers.
func (state *productionState) checkUI(context.Context) error {
	settings := state.settings
	switch {
	case settings.UIAddr == "" && settings.GitHubCollaborationOff:
		return Notice("nobody can use Omnigrex: OMNIGREX_UI_ADDR is empty, so there is no UI, and OMNIGREX_GITHUB_COLLABORATION is off; set one of them")
	case settings.UIAddr == "" && settings.UIURL != "":
		return Notice("OMNIGREX_UI_URL is set while OMNIGREX_UI_ADDR is empty, so there is no UI, and the links to it on GitHub lead nowhere")
	case settings.UIAddr == "" || settings.UIURL != "":
		return nil
	}
	notice := "OMNIGREX_UI_URL, the address at which people open the UI, is not set, so nothing that Omnigrex writes on GitHub links to it"
	if settings.UISingleUser == "" {
		notice += fmt.Sprintf("; Omnigrex knows a person by the header %s, which an authentication proxy has to set, or by OMNIGREX_UI_SINGLE_USER", settings.UIUserHeader)
	}
	return Notice(notice)
}

func (state *productionState) checkOperatorInstructions(context.Context) error {
	operator, err := agentinstructions.Load(state.settings.AgentInstructionsDir, role.BuiltinPolicyCatalog())
	if err != nil {
		return err
	}
	state.operatorInstructions, state.operatorInstructionsLoaded = operator, true
	return nil
}

func (state *productionState) checkDeveloperKey(context.Context) error {
	signer, err := readSigner(state.settings.GitHubDeveloperAppID, state.settings.GitHubDeveloperPrivateKeyFile)
	state.developer = signer
	return err
}

func (state *productionState) checkReviewerKey(context.Context) error {
	signer, err := readSigner(state.settings.GitHubReviewerAppID, state.settings.GitHubReviewerPrivateKeyFile)
	state.reviewer = signer
	return err
}

func (state *productionState) checkRoleSeparation(context.Context) error {
	if state.developer == nil || state.reviewer == nil {
		return errors.New("GitHub App key checks did not pass")
	}
	if state.developer.PublicKeyFingerprint() == state.reviewer.PublicKeyFingerprint() {
		return errors.New("Developer and Reviewer GitHub Apps use the same private key")
	}
	return nil
}

func (state *productionState) checkDatabase(ctx context.Context) error {
	database, err := state.openDatabase(ctx, state.settings.DatabaseURL, state.settings.DatabasePasswordSecretFile)
	if err != nil {
		return err
	}
	state.database = database
	return nil
}

func (state *productionState) checkDatabaseSchema(ctx context.Context) error {
	if state.database == nil {
		return errors.New("PostgreSQL connectivity check did not pass")
	}
	return state.database.CheckMigrations(ctx)
}

func (state *productionState) checkDockerResources(ctx context.Context) error {
	probe, err := composition.NewResourceProbe(composition.Resources{
		AgentNetwork: state.settings.DockerAgentNetwork, WorkspaceVolume: state.settings.WorkspaceVolume,
		RuntimeStateVolume: state.settings.RuntimeStateVolume, MiseVolume: state.settings.MiseVolume,
		AgentImage: state.runtimeProfile.Contract().Image,
	}, state.settings)
	if err != nil {
		return err
	}
	defer probe.Close()
	return probe.Inspect(ctx)
}

func (state *productionState) checkRuntimeImage(ctx context.Context) error {
	if state.runtimeProfile.Contract().Name == "" {
		return errors.New("Runtime Profile contract check did not pass")
	}
	availability, err := composition.NewImageAvailability(state.settings)
	if err != nil {
		return err
	}
	defer availability.Close()
	for _, profile := range state.runtimeProfiles {
		contract := profile.Contract()
		if err := availability.Available(ctx, contract.Image, contract.Platform); err != nil {
			return err
		}
		if err := state.qualifyRepositoryEnvironment(ctx, profile); err != nil {
			return err
		}
	}
	return nil
}

func (state *productionState) qualifyRepositoryEnvironment(ctx context.Context, profile runtimeprofile.Profile) error {
	if state.repositoryEnvironment != nil {
		return state.repositoryEnvironment(ctx, profile)
	}
	return composition.CheckConfiguredRepositoryEnvironment(ctx, profile, state.settings)
}

func (state *productionState) checkAgentRuntime(ctx context.Context) error {
	if len(state.runtimeProfiles) == 0 {
		return errors.New("Runtime Profile contract check did not pass")
	}
	endpoint, err := url.Parse(state.settings.MCPEndpointURL)
	if err != nil || endpoint.Hostname() == "" {
		return errors.New("configured MCP endpoint does not have a host")
	}
	options := piProbeOptions{
		Settings:    state.settings,
		Network:     state.settings.DockerAgentNetwork,
		MCPHost:     endpoint.Hostname(),
		MemoryBytes: state.settings.AgentTurnMemoryBytes,
	}
	for _, profile := range state.runtimeProfiles {
		if err := checkPi(ctx, profile, options); err != nil {
			return err
		}
	}
	return nil
}

func (state *productionState) checkProtectedRuntimeProfiles(ctx context.Context) error {
	if state.database == nil {
		return errors.New("PostgreSQL connectivity check did not pass")
	}
	if state.runtimeProfile.Contract().Name == "" {
		return errors.New("Runtime Profile contract check did not pass")
	}
	availability, err := composition.NewImageAvailability(state.settings)
	if err != nil {
		return err
	}
	defer availability.Close()
	checker, err := runtimeprofile.NewAvailabilityChecker(state.database, runtimeprofile.Resolver{Catalog: state.registry.Catalog, Source: state.database}, availability)
	if err != nil {
		return err
	}
	return checker.Check(ctx)
}

func (state *productionState) checkCompatibilityArtifact(context.Context) error {
	if state.runtimeProfile.Contract().Name == "" {
		return errors.New("Runtime Profile contract check did not pass")
	}
	return validateCompatibilityFile(state.settings.RuntimeProfileCompatibilityResultsFile, composition.StateBinding(state.settings).Family, state.runtimeProfiles...)
}

func (state *productionState) checkPendingRuntimeCompatibility(ctx context.Context) error {
	if state.database == nil {
		return errors.New("PostgreSQL connectivity check did not pass")
	}
	if state.runtimeProfile.Contract().Name == "" {
		return errors.New("Runtime Profile contract check did not pass")
	}
	for _, profile := range state.runtimeProfiles {
		if err := state.database.CheckPendingRuntimeProfileCompatibility(ctx, profile); err != nil {
			return err
		}
	}
	return nil
}

func (state *productionState) githubAPI() (*githubapi.APIClient, error) {
	if state.api != nil {
		return state.api, nil
	}
	api, err := githubapi.NewAPIClient(&http.Client{Timeout: state.settings.ReadinessTimeout}, state.settings.GitHubAPIURL)
	if err != nil {
		return nil, err
	}
	state.api = api
	return api, nil
}

func (state *productionState) checkDeveloperInstallation(ctx context.Context) error {
	if !githubapi.Accounts(state.settings.GitHubAccounts).Allow(state.repo.Owner) {
		return fmt.Errorf("OMNIGREX_GITHUB_ACCOUNTS does not name %s, so Omnigrex ignores its repositories", state.repo.Owner)
	}
	if err := state.checkAppConfiguration(ctx, state.developer, state.settings.GitHubDeveloperAppID,
		githubapi.DeveloperAppPermissions(), []string{"issues", "issue_comment", "pull_request", "pull_request_review", "push", "repository"}); err != nil {
		return err
	}
	if err := state.checkDeveloperWebhook(ctx); err != nil {
		return err
	}
	credential, err := state.repositoryCredential(ctx, state.developer, githubapi.DeveloperAppPermissions())
	if err == nil {
		state.developerToken = credential
	}
	return err
}

func (state *productionState) checkDeveloperWebhook(ctx context.Context) error {
	api, err := state.githubAPI()
	if err != nil {
		return err
	}
	appJWT, err := state.developer.AppJWT(ctx)
	if err != nil {
		return err
	}
	configuration, err := api.GetAppWebhookConfig(ctx, appJWT)
	if err != nil {
		return err
	}
	if err := validateDeveloperWebhookURL(configuration.URL); err != nil {
		return err
	}
	if configuration.Secret == "" {
		return errors.New("Developer GitHub App webhook secret is not configured")
	}
	if !strings.EqualFold(configuration.ContentType, "json") {
		return errors.New("Developer GitHub App webhook content type must be json")
	}
	if !configuration.VerifiesTLS() {
		return errors.New("Developer GitHub App webhook must verify TLS certificates")
	}
	return nil
}

func validateDeveloperWebhookURL(rawURL string) error {
	webhookURL, err := url.Parse(rawURL)
	if err != nil || webhookURL.Scheme != "https" || webhookURL.Host == "" || webhookURL.User != nil ||
		webhookURL.Path != "/webhooks/github" || webhookURL.RawQuery != "" || webhookURL.Fragment != "" {
		return errors.New("Developer GitHub App webhook must use a public HTTPS /webhooks/github URL")
	}
	host := webhookURL.Hostname()
	address := net.ParseIP(host)
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") ||
		strings.HasSuffix(strings.ToLower(host), ".local") || address != nil &&
		(address.IsLoopback() || address.IsPrivate() || address.IsUnspecified() || address.IsLinkLocalUnicast()) {
		return errors.New("Developer GitHub App webhook must use a public HTTPS /webhooks/github URL")
	}
	return nil
}

func (state *productionState) checkReviewerInstallation(ctx context.Context) error {
	if err := state.checkAppConfiguration(ctx, state.reviewer, state.settings.GitHubReviewerAppID,
		githubapi.ReviewerAppPermissions(), []string{}); err != nil {
		return err
	}
	if err := state.checkReviewerWebhook(ctx); err != nil {
		return err
	}
	credential, err := state.repositoryCredential(ctx, state.reviewer, githubapi.ReviewerAppPermissions())
	if err == nil {
		state.reviewerToken = credential
	}
	return err
}

func (state *productionState) checkReviewerWebhook(ctx context.Context) error {
	api, err := state.githubAPI()
	if err != nil {
		return err
	}
	appJWT, err := state.reviewer.AppJWT(ctx)
	if err != nil {
		return err
	}
	configuration, err := api.GetAppWebhookConfig(ctx, appJWT)
	return validateReviewerWebhookConfiguration(configuration, err)
}

func validateReviewerWebhookConfiguration(configuration githubapi.AppWebhookConfig, requestErr error) error {
	if requestErr != nil {
		var apiError *githubapi.APIError
		if errors.As(requestErr, &apiError) && apiError.StatusCode == http.StatusNotFound {
			return nil
		}
		return requestErr
	}
	if configuration.URL != "" || configuration.Secret != "" {
		return errors.New("Reviewer GitHub App webhook must be disabled")
	}
	return nil
}

func (state *productionState) checkAppConfiguration(ctx context.Context, signer *githubapi.AppJWTSigner, appID int64, permissions githubapi.InstallationPermissions, events []string) error {
	if signer == nil {
		return errors.New("GitHub App key check did not pass")
	}
	api, err := state.githubAPI()
	if err != nil {
		return err
	}
	appJWT, err := signer.AppJWT(ctx)
	if err != nil {
		return err
	}
	app, err := api.GetAuthenticatedApp(ctx, appJWT)
	if err != nil {
		return err
	}
	if app.ID != appID {
		return fmt.Errorf("authenticated GitHub App ID is %d, want %d", app.ID, appID)
	}
	if !sameStringMap(app.Permissions, permissions) {
		return errors.New("GitHub App permissions do not match the required policy")
	}
	if !sameStringSet(app.Events, events) {
		return errors.New("GitHub App event subscriptions do not match the required policy")
	}
	return nil
}

func (state *productionState) repositoryCredential(ctx context.Context, signer *githubapi.AppJWTSigner, permissions githubapi.InstallationPermissions) (string, error) {
	if signer == nil {
		return "", errors.New("GitHub App key check did not pass")
	}
	api, err := state.githubAPI()
	if err != nil {
		return "", err
	}
	provider, err := githubapi.NewRepositoryInstallationCredentialProvider(signer, api, permissions, nil)
	if err != nil {
		return "", err
	}
	return provider.RepositoryCredential(ctx, state.repo.Owner, state.repo.Name, 0)
}

// checkAgentProfiles loads every Workflow Definition of .omnigrex/workflows
// and every Agent Profile of .omnigrex/team at the default-branch commit,
// reading a missing directory as empty, as the coordinator does. Agent
// Stages bind Profiles by name, so a Role may have several Profiles
// (decision 0081); the Definition loader reports an invalid Definition, or a
// Stage whose Profile the commit does not hold, with its own error. Every
// Profile is validated whether or not a Definition names it. A repository
// without Definitions passes with a Notice, since its binding labels will be
// rejected; without Agent Profiles as well, it has nothing else to check. A
// repository that still holds the removed GitHub settings file passes with
// a Notice that the file is ignored (removedSettingsNotice).
func (state *productionState) checkAgentProfiles(ctx context.Context) error {
	if state.developerToken == "" {
		return errors.New("Developer GitHub installation check did not pass")
	}
	api, err := state.githubAPI()
	if err != nil {
		return err
	}
	content := githubprovider.RepositoryContent(api, state.developerToken, state.repo.Owner, state.repo.Name)
	// The validation of the repository configuration that binding applies
	// (definition.Loader.Load).
	loader := definition.NewLoader(role.BuiltinPolicyCatalog(), githubprovider.Provider())
	definitions, err := loader.Load(ctx, content)
	if err != nil {
		return err
	}
	var notices []string
	if len(definitions.Names()) == 0 {
		notices = append(notices, "the repository has no Workflow Definitions in "+definition.Directory+", so its binding labels will be rejected")
	}
	leftover, err := removedSettingsNotice(ctx, content, definitions.CommitSHA())
	if err != nil {
		return err
	}
	notices = append(notices, leftover...)
	notices = append(notices, state.mergeBypassNotices(ctx, api, definitions)...)
	if state.settings.GitHubCollaborationOff {
		notices = append(notices, withoutEffectNotices(definitions)...)
	}
	profileLoader := agentprofile.NewLoader(role.BuiltinPolicyCatalog(), state.settings.AgentPathEnvironmentAllowlist...)
	if len(definitions.Names()) == 0 {
		profiles, err := profileLoader.Profiles(ctx, content, definitions.CommitSHA())
		if err != nil {
			return err
		}
		if len(profiles) == 0 {
			state.profilesLoaded = true
			return noticeOf(notices)
		}
	}
	snapshot, err := profileLoader.Load(ctx, content)
	if err != nil {
		return err
	}
	if snapshot.CommitSHA() != definitions.CommitSHA() {
		return fmt.Errorf("the default branch moved from %s to %s during the check; run doctor again", definitions.CommitSHA(), snapshot.CommitSHA())
	}
	state.profiles = snapshot
	qualified := map[string]bool{}
	for _, p := range snapshot.Profiles() {
		if qualified[p.Runtime()] {
			continue
		}
		qualified[p.Runtime()] = true
		selected, err := state.repositoryRuntime(p)
		if err != nil {
			return fmt.Errorf("Agent Profile %s: %w", p.Name(), err)
		}
		if err := state.qualifyRepositoryEnvironment(ctx, selected); err != nil {
			return fmt.Errorf("Agent Profile %s: %w", p.Name(), err)
		}
	}
	state.profilesLoaded = true
	return noticeOf(notices)
}

// removedSettings is the GitHub settings file that Omnigrex read before the
// Definitions declared their state indicators (plan section 3.11, Q31).
const removedSettings = ".omnigrex/github.yaml"

// removedSettingsNotice returns the Notice that the repository still holds
// the removed GitHub settings file at commit, which nothing reads any more,
// or none.
func removedSettingsNotice(ctx context.Context, content definition.Content, commit string) ([]string, error) {
	files, err := content.ListDirectoryFiles(ctx, path.Dir(removedSettings), commit)
	if err != nil {
		return nil, fmt.Errorf("list %s at %s: %w", path.Dir(removedSettings), commit, err)
	}
	if !slices.Contains(files, removedSettings) {
		return nil, nil
	}
	return []string{removedSettings + " is ignored: a Workflow Definition declares the labels of its states as indicators (states and Stage status), so the file can be deleted"}, nil
}

// withoutEffectNotices returns the Notice that names each Workflow Definition
// with the kinds in it that have no effect while GitHub collaboration is
// off, or none (UI-Q14). Such a Definition is valid.
func withoutEffectNotices(definitions definition.Set) []string {
	var affected []string
	for _, name := range definitions.Names() {
		loaded, _ := definitions.Definition(name)
		if kinds := githubprovider.CollaborationKinds(loaded); len(kinds) != 0 {
			affected = append(affected, name+" ("+strings.Join(kinds, ", ")+")")
		}
	}
	if len(affected) == 0 {
		return nil
	}
	return []string{"OMNIGREX_GITHUB_COLLABORATION is off, so these kinds in the Workflow Definitions have no effect: " + strings.Join(affected, ", ")}
}

// mergeBypassNotices returns the Notices that the Workflow Definitions with
// a github_merge Stage, or a repository_publish Stage with merge, merge into
// the default branch while it requires approving reviews that the Developer
// App cannot bypass, so that their merges hand off, one for each such rule,
// or that doctor could not read whether it can (M7-Q74, Q79). Any bypass is
// accepted: doctor recommends the narrow setup and enforces none of it, so
// the Notices never fail the check. A repository_publish Stage without merge
// merges nothing, since a human merges its Side Pull Request.
func (state *productionState) mergeBypassNotices(ctx context.Context, api *githubapi.APIClient, definitions definition.Set) []string {
	var merging []string
	for _, name := range definitions.Names() {
		loaded, _ := definitions.Definition(name)
		for _, stageName := range loaded.StageNames() {
			stage, _ := loaded.Stage(stageName)
			if stage.Kind() == githubprovider.StageKindMerge || stage.Kind() == githubprovider.StageKindPublish && githubprovider.Publish(stage).Merge != nil {
				merging = append(merging, name)
				break
			}
		}
	}
	if len(merging) == 0 {
		return nil
	}
	workflows := "Workflow " + strings.Join(merging, ", ")
	if len(merging) > 1 {
		workflows = "Workflows " + strings.Join(merging, ", ")
	}
	branch, err := api.ResolveDefaultBranch(ctx, state.developerToken, state.repo.Owner, state.repo.Name)
	if err != nil {
		return []string{fmt.Sprintf("%s merge with github_merge or repository_publish, but doctor could not read the default branch to confirm that the Developer App may bypass the approving reviews it requires: %v", workflows, err)}
	}
	identity, err := api.GetRepository(ctx, state.developerToken, state.repo.Owner, state.repo.Name)
	if err != nil {
		return []string{fmt.Sprintf("%s merge with github_merge or repository_publish, but doctor could not read the repository's ID to confirm that the Developer App may bypass the approving reviews it requires: %v", workflows, err)}
	}
	rules, err := api.BranchApprovalRules(ctx, state.developerToken, state.repo.Owner, state.repo.Name, identity.ID, branch.Name, state.settings.GitHubDeveloperAppID)
	if err != nil {
		return []string{fmt.Sprintf("%s merge with github_merge or repository_publish into %s, but doctor could not confirm that the Developer App may bypass the approving reviews it requires: %v", workflows, branch.Name, err)}
	}
	var notices []string
	for _, rule := range rules {
		if rule.Bypass {
			continue
		}
		source, remedy := "classic branch protection", "add the Developer App to the apps allowed to bypass required pull requests"
		if rule.RulesetID != 0 {
			source, remedy = fmt.Sprintf("ruleset %q (%d)", rule.Ruleset, rule.RulesetID), "add the Developer App to the bypass list of that ruleset"
		}
		reviews := "an approving review"
		if rule.Approvals > 1 {
			reviews = fmt.Sprintf("%d approving reviews", rule.Approvals)
		}
		switch {
		case rule.CodeOwners && rule.Approvals > 1:
			reviews += ", one of them from a code owner"
		case rule.CodeOwners:
			reviews += " from a code owner"
		}
		notices = append(notices, fmt.Sprintf("%s merge with github_merge or repository_publish into %s, whose %s requires %s that the Developer App cannot bypass, so those merges will hand off: %s; "+
			"the recommended setup keeps the approval requirement in a ruleset of its own whose bypass list holds the Developer App with bypass mode pull requests only",
			workflows, branch.Name, source, reviews, remedy))
	}
	return notices
}

// noticeOf returns the passing Notice of notices, or nil for none.
func noticeOf(notices []string) error {
	if len(notices) == 0 {
		return nil
	}
	return Notice(strings.Join(notices, "; "))
}

func (state *productionState) repositoryRuntime(p agentprofile.Profile) (runtimeprofile.Profile, error) {
	name, version, _ := strings.Cut(p.Runtime(), "/")
	selected, err := state.registry.Resolve(name, version)
	if err != nil {
		return runtimeprofile.Profile{}, err
	}
	if definition := state.profiles.Environment(); definition != nil {
		os, arch, _ := strings.Cut(definition.Platform, "/")
		var requirements []string
		for _, requirement := range definition.Requirements {
			requirements = append(requirements, string(requirement))
		}
		return selected.WithEnvironment(definition.Image, runtimeprofile.Platform{OS: os, Arch: arch}, requirements)
	}
	return selected, nil
}

func (state *productionState) checkEffectiveProfiles(context.Context) error {
	if !state.profilesLoaded {
		return errors.New("Agent Profile check did not pass")
	}
	if !state.operatorInstructionsLoaded {
		return errors.New("operator agent instructions check did not pass")
	}
	var credentials []byte
	var err error
	if state.settings.OpenAIAuthMode == "subscription" {
		credentials, err = providerauth.SubscriptionBundle(state.settings.ProviderCredentialsFile)
	} else {
		credentials, err = os.ReadFile(state.settings.ProviderCredentialsFile)
	}
	if err != nil {
		return errors.New("provider credentials are unavailable")
	}
	defer zero(credentials)
	for _, profile := range state.profiles.Profiles() {
		if err := validateEffectiveProfile(state.registry, profile.Role(), profile, state.operatorInstructions, credentials); err != nil {
			return fmt.Errorf("Agent Profile %s of Role %s: %w", profile.Name(), profile.Role(), err)
		}
	}
	state.effectiveProfilesLoaded = true
	return nil
}

func (state *productionState) checkEffectiveRuntimes(ctx context.Context) error {
	if !state.effectiveProfilesLoaded {
		return errors.New("effective Agent Profile check did not pass")
	}
	endpoint, err := url.Parse(state.settings.MCPEndpointURL)
	if err != nil || endpoint.Hostname() == "" {
		return errors.New("configured MCP endpoint does not have a host")
	}
	for _, p := range state.profiles.Profiles() {
		selected, err := state.repositoryRuntime(p)
		if err != nil {
			return fmt.Errorf("Agent Profile %s: %w", p.Name(), err)
		}
		if err := checkPi(ctx, selected, piProbeOptions{Settings: state.settings, Network: state.settings.DockerAgentNetwork, MCPHost: endpoint.Hostname(), MemoryBytes: state.settings.AgentTurnMemoryBytes}, agent.ModelSelection{Model: p.Model(), Thinking: p.Thinking()}); err != nil {
			return fmt.Errorf("Agent Profile %s of Role %s: %w", p.Name(), p.Role(), err)
		}
	}
	return nil
}

func (state *productionState) checkMCPEndpoint(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, state.settings.MCPEndpointURL, nil)
	if err != nil {
		return err
	}
	response, err := (&http.Client{Timeout: state.settings.ReadinessTimeout}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("unauthenticated MCP request returned HTTP %d, want 401", response.StatusCode)
	}
	return nil
}

func readSigner(appID int64, path string) (*githubapi.AppJWTSigner, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	defer zero(contents)
	return githubapi.NewAppJWTSigner(appID, contents, nil)
}

func validateNonemptyFile(path string) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	defer zero(contents)
	if strings.TrimSpace(string(contents)) == "" {
		return errors.New("file is empty")
	}
	return nil
}

func validateJSONObjectFile(path string) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	defer zero(contents)
	var object map[string]json.RawMessage
	defer func() {
		for name, value := range object {
			zero(value)
			delete(object, name)
		}
	}()
	if json.Unmarshal(contents, &object) != nil || len(object) == 0 {
		return errors.New("file must contain a nonempty JSON object")
	}
	return nil
}

func validateCompatibilityFile(path, backend string, targets ...runtimeprofile.Profile) error {
	if path == "" {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	results, err := runtimeprofile.DecodeCompatibilityResultsFile(file)
	if err != nil {
		return err
	}
	return results.ValidateDeployment(backend, 1, targets...)
}

// validateEffectiveProfile checks what holds for a selected Agent Profile
// independently of any coordinator Stage: its Runtime Profile resolves, it
// serves its Role under the Role Policy, and its composed launch inputs with
// the Role Policy's tool grant render as Pi configuration with the provider
// credentials.
func validateEffectiveProfile(registry runtimeprofile.Registry, roleID role.ID, profile agentprofile.Profile, operator agentinstructions.Operator, credentials ...[]byte) error {
	name, version, found := strings.Cut(profile.Runtime(), "/")
	if !found || name == "" || version == "" || strings.Contains(version, "/") {
		return errors.New("invalid Runtime Profile reference")
	}
	resolved, err := registry.Resolve(name, version)
	if err != nil {
		return err
	}
	contract := resolved.Contract()
	if contract.Name != name || contract.Version != version {
		return errors.New("resolved Runtime Profile does not match the requested reference")
	}
	policy, _ := role.BuiltinPolicyCatalog().Lookup(roleID)
	var auth []byte
	if len(credentials) > 0 {
		auth = credentials[0]
	}
	inputs, err := profilelaunch.ProfileInputs(profile, policy, operator, agentinstructions.Stage{Role: roleID})
	if err != nil {
		return err
	}
	inputs.MCPTools = slices.Clone(policy.MCPTools)
	return composition.ValidatePiLaunchInputs(inputs, agent.MCPEndpoint{Name: "omnigrex", URL: "http://diagnostic.invalid/mcp", Headers: []agent.Header{{Name: "Authorization", Value: "Bearer fixture-only"}}}, auth)
}

func zero(contents []byte) {
	for index := range contents {
		contents[index] = 0
	}
}

func sameStringMap(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	wanted := make(map[string]struct{}, len(right))
	for _, value := range right {
		wanted[value] = struct{}{}
	}
	if len(wanted) != len(right) {
		return false
	}
	for _, value := range left {
		if _, ok := wanted[value]; !ok {
			return false
		}
		delete(wanted, value)
	}
	return len(wanted) == 0
}
