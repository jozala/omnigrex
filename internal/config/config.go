package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"

	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnconfig"
)

// githubLogin matches the login of a GitHub user or organization. That of a
// managed user has an underscore.
var githubLogin = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

const (
	defaultDatabaseURL                 = "postgres://omnigrex@postgres:5432/omnigrex?sslmode=disable"
	defaultDatabasePasswordSecretFile  = "/run/secrets/omnigrex-database-password"
	defaultDockerAgentNetwork          = "omnigrex-agent"
	defaultWorkspaceVolume             = "omnigrex-workspaces"
	defaultRuntimeStateVolume          = "omnigrex-runtime-state"
	defaultMiseVolume                  = "omnigrex-mise"
	defaultWorkspaceRoot               = "/var/lib/omnigrex/workspaces"
	defaultWorkspaceCaptureRoot        = "/var/lib/omnigrex/runtime-state/workspace-captures"
	defaultRuntimeStateRoot            = "/var/lib/omnigrex/runtime-state"
	defaultMiseRoot                    = "/var/lib/omnigrex/mise"
	defaultMCPAddr                     = "omnigrex-mcp:8081"
	defaultMCPEndpointURL              = "http://omnigrex-mcp:8081/mcp"
	defaultMCPMutationOperationTimeout = 2 * time.Hour
	defaultGitHubAPIURL                = "https://api.github.com"
	defaultGitRemoteBaseURL            = gitremote.DefaultBaseURL
	defaultHTTPAddr                    = ":8080"
	defaultReadinessTimeout            = 15 * time.Second
	defaultShutdownTimeout             = 10 * time.Second
	defaultWebhookLeaseDuration        = 30 * time.Second
	defaultWebhookPollInterval         = 250 * time.Millisecond
	defaultPreparationLeaseDuration    = 30 * time.Second
	defaultPreparationHeartbeat        = 10 * time.Second
	defaultPreparationPollInterval     = 250 * time.Millisecond
	defaultPreparationRetryDelay       = 5 * time.Second
	defaultExecutionLeaseDuration      = 30 * time.Second
	defaultExecutionHeartbeat          = 10 * time.Second
	defaultExecutionPollInterval       = 250 * time.Millisecond
	defaultExecutionTurnTimeout        = 2 * time.Hour
	defaultPiStartupTimeout            = 10 * time.Minute
	defaultExecutionCleanupTimeout     = 10 * time.Second
	defaultWorkflowEffectLeaseDuration = 30 * time.Second
	defaultWorkflowEffectHeartbeat     = 10 * time.Second
	defaultWorkflowEffectPollInterval  = 250 * time.Millisecond
	defaultWorkflowEffectRetryDelay    = 5 * time.Second
	defaultAgentTurnConcurrencyLimit   = 2
	defaultAgentTurnMemoryMiB          = 512
	defaultToolCacheWarningMiB         = 1024
	defaultToolCachePollInterval       = 5 * time.Minute
	// defaultInfrastructureRetryLimit is the legacy coordinator's one retry
	// of a Turn that failed for an infrastructure cause.
	defaultInfrastructureRetryLimit = 1
	maximumInfrastructureRetryLimit = 10
	// defaultParticipantRetention is how long the Participants of an ended
	// Work Item are retained before their collection.
	defaultParticipantRetention = 30 * 24 * time.Hour
	minimumWebhookLeaseDuration = 5 * time.Second
	maximumWorkerDuration       = 365 * 24 * time.Hour
)

// Config is the validated orchestrator configuration.
type Config struct {
	ExecutionBackend                       string
	MicrosandboxExecutable                 string
	MicrosandboxFirmware                   string
	MicrosandboxHome                       string
	MicrosandboxNamespace                  string
	MicrosandboxCPUs                       int
	MicrosandboxRootDiskMiB                int64
	DatabaseURL                            string
	DatabasePasswordSecretFile             string
	DockerAgentNetwork                     string
	WorkspaceVolume                        string
	RuntimeStateVolume                     string
	MiseVolume                             string
	WorkspaceRoot                          string
	WorkspaceCaptureRoot                   string
	RuntimeStateRoot                       string
	MiseRoot                               string
	MCPAddr                                string
	MCPEndpointURL                         string
	MCPMutationOperationTimeout            time.Duration
	PiImage                                string
	PiPlatform                             profile.Platform
	PiStartupTimeout                       time.Duration
	RuntimeProfileCompatibilityResultsFile string
	GitHubAPIURL                           string
	GitRemoteBaseURL                       string
	// UIURL is the address at which people open the Omnigrex UI, which what is
	// mirrored to GitHub links to, or "" for no link (UI-Q43).
	UIURL string
	// UIAddr is the address of the listener of the UI and its API, or "" to
	// serve neither (OMNIGREX_UI_ADDR, UI-Q20).
	UIAddr string
	// UISingleUser is the fixed person of the single-user mode, or "" to take
	// the person from the headers of the authentication proxy
	// (OMNIGREX_UI_SINGLE_USER, UI-Q19).
	UISingleUser string
	// UIUserHeader, UINameHeader, and UIEmailHeader are the names of those
	// headers (OMNIGREX_UI_USER_HEADER, OMNIGREX_UI_NAME_HEADER,
	// OMNIGREX_UI_EMAIL_HEADER).
	UIUserHeader, UINameHeader, UIEmailHeader string
	// GitHubCollaborationOff turns GitHub collaboration off for the whole
	// deployment: every Work Item is treated as one without a Linked Issue.
	GitHubCollaborationOff bool
	// GitHubAccounts are the logins of the GitHub accounts that Omnigrex works
	// for, or empty for every account that the Apps are installed on
	// (OMNIGREX_GITHUB_ACCOUNTS).
	GitHubAccounts                        []string
	GitHubDeveloperAppID                  int64
	GitHubReviewerAppID                   int64
	GitHubDeveloperPrivateKeyFile         string
	GitHubReviewerPrivateKeyFile          string
	GitHubWebhookSecretFile               string
	ProviderCredentialsFile               string
	OpenAIAuthMode                        string
	ProviderAuthRoot                      string
	WebhookLeaseDuration                  time.Duration
	WebhookPollInterval                   time.Duration
	AgentTurnPreparationLeaseDuration     time.Duration
	AgentTurnPreparationHeartbeatInterval time.Duration
	AgentTurnPreparationPollInterval      time.Duration
	AgentTurnPreparationRetryDelay        time.Duration
	AgentTurnExecutionLeaseDuration       time.Duration
	AgentTurnExecutionHeartbeatInterval   time.Duration
	AgentTurnExecutionPollInterval        time.Duration
	AgentTurnExecutionTurnTimeout         time.Duration
	AgentTurnExecutionCleanupTimeout      time.Duration
	WorkflowEffectLeaseDuration           time.Duration
	WorkflowEffectHeartbeatInterval       time.Duration
	WorkflowEffectPollInterval            time.Duration
	WorkflowEffectRetryDelay              time.Duration
	AgentTurnConcurrencyLimit             int
	// InfrastructureRetryLimit is how many times the coordinator retries a
	// Turn that failed for an infrastructure cause before it hands the Work
	// Item to a human (Q11); 0 retries nothing.
	InfrastructureRetryLimit int
	// ParticipantRetentionDuration is how long the Participants of a Work
	// Item whose Issue was closed are retained before their collection.
	ParticipantRetentionDuration    time.Duration
	AgentTurnMemoryBytes            int64
	AssignmentToolCacheWarningBytes int64
	AssignmentToolCachePollInterval time.Duration
	AgentPathEnvironmentAllowlist   []string
	AgentInstructionsDir            string
	// AgentMaxSteps is the step budget of a Turn whose Agent Profile omits
	// max_steps; its zero value is unlimited.
	AgentMaxSteps    stepbudget.Limit
	HTTPAddr         string
	ReadinessTimeout time.Duration
	ShutdownTimeout  time.Duration
}

// ValidationError contains every independently detectable configuration problem in validation order.
type ValidationError struct {
	problems []error
}

func (err *ValidationError) Error() string {
	if err == nil || len(err.problems) == 0 {
		return "invalid configuration"
	}
	return err.problems[0].Error()
}

func (err *ValidationError) Unwrap() []error {
	return err.Problems()
}

func (err *ValidationError) Problems() []error {
	if err == nil {
		return nil
	}
	return append([]error(nil), err.problems...)
}

// Load accepts an optional presence lookup because Getenv alone cannot
// distinguish an unset fallback from an explicitly invalid empty value.
func Load(getenv func(string) string, lookup ...func(string) (string, bool)) (Config, error) {
	config := Config{
		ExecutionBackend:                       valueOrDefault(getenv("OMNIGREX_EXECUTION_BACKEND"), "docker"),
		MicrosandboxExecutable:                 valueOrDefault(getenv("OMNIGREX_MICROSANDBOX_EXECUTABLE"), "/usr/local/bin/msb"),
		MicrosandboxFirmware:                   valueOrDefault(getenv("OMNIGREX_MICROSANDBOX_FIRMWARE"), "/usr/local/lib/libkrunfw.so.5.6.1"),
		MicrosandboxHome:                       valueOrDefault(getenv("OMNIGREX_MICROSANDBOX_HOME"), "/var/lib/omnigrex/msb"),
		MicrosandboxNamespace:                  valueOrDefault(getenv("OMNIGREX_MICROSANDBOX_NAMESPACE"), "omnigrex"),
		MicrosandboxCPUs:                       2,
		MicrosandboxRootDiskMiB:                20480,
		AgentInstructionsDir:                   getenv("OMNIGREX_AGENT_INSTRUCTIONS_DIR"),
		DatabaseURL:                            valueOrDefault(getenv("OMNIGREX_DATABASE_URL"), defaultDatabaseURL),
		DatabasePasswordSecretFile:             valueOrDefault(getenv("OMNIGREX_DATABASE_PASSWORD_SECRET_FILE"), defaultDatabasePasswordSecretFile),
		DockerAgentNetwork:                     valueOrDefault(getenv("OMNIGREX_DOCKER_AGENT_NETWORK"), defaultDockerAgentNetwork),
		WorkspaceVolume:                        valueOrDefault(getenv("OMNIGREX_WORKSPACE_VOLUME"), defaultWorkspaceVolume),
		RuntimeStateVolume:                     valueOrDefault(getenv("OMNIGREX_RUNTIME_STATE_VOLUME"), defaultRuntimeStateVolume),
		MiseVolume:                             valueOrDefault(getenv("OMNIGREX_MISE_VOLUME"), defaultMiseVolume),
		WorkspaceRoot:                          valueOrDefault(getenv("OMNIGREX_WORKSPACE_ROOT"), defaultWorkspaceRoot),
		WorkspaceCaptureRoot:                   valueOrDefault(getenv("OMNIGREX_WORKSPACE_CAPTURE_ROOT"), defaultWorkspaceCaptureRoot),
		RuntimeStateRoot:                       valueOrDefault(getenv("OMNIGREX_RUNTIME_STATE_ROOT"), defaultRuntimeStateRoot),
		MiseRoot:                               valueOrDefault(getenv("OMNIGREX_MISE_ROOT"), defaultMiseRoot),
		MCPAddr:                                valueOrDefault(getenv("OMNIGREX_MCP_ADDR"), defaultMCPAddr),
		MCPEndpointURL:                         valueOrDefault(getenv("OMNIGREX_MCP_ENDPOINT_URL"), defaultMCPEndpointURL),
		MCPMutationOperationTimeout:            defaultMCPMutationOperationTimeout,
		PiImage:                                getenv("OMNIGREX_PI_IMAGE"),
		PiStartupTimeout:                       defaultPiStartupTimeout,
		RuntimeProfileCompatibilityResultsFile: getenv("OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE"),
		GitHubAPIURL:                           valueOrDefault(getenv("OMNIGREX_GITHUB_API_URL"), defaultGitHubAPIURL),
		GitRemoteBaseURL:                       valueOrDefault(getenv("OMNIGREX_GIT_REMOTE_BASE_URL"), defaultGitRemoteBaseURL),
		UIURL:                                  getenv("OMNIGREX_UI_URL"),
		UIAddr:                                 getenv("OMNIGREX_UI_ADDR"),
		UISingleUser:                           getenv("OMNIGREX_UI_SINGLE_USER"),
		UIUserHeader:                           valueOrDefault(getenv("OMNIGREX_UI_USER_HEADER"), "Remote-User"),
		UINameHeader:                           valueOrDefault(getenv("OMNIGREX_UI_NAME_HEADER"), "Remote-Name"),
		UIEmailHeader:                          valueOrDefault(getenv("OMNIGREX_UI_EMAIL_HEADER"), "Remote-Email"),
		GitHubDeveloperPrivateKeyFile:          getenv("OMNIGREX_GITHUB_DEVELOPER_PRIVATE_KEY_FILE"),
		GitHubReviewerPrivateKeyFile:           getenv("OMNIGREX_GITHUB_REVIEWER_PRIVATE_KEY_FILE"),
		GitHubWebhookSecretFile:                getenv("OMNIGREX_GITHUB_WEBHOOK_SECRET_FILE"),
		ProviderCredentialsFile:                getenv("OMNIGREX_PROVIDER_CREDENTIALS_FILE"),
		WebhookLeaseDuration:                   defaultWebhookLeaseDuration,
		WebhookPollInterval:                    defaultWebhookPollInterval,
		AgentTurnPreparationLeaseDuration:      defaultPreparationLeaseDuration,
		AgentTurnPreparationHeartbeatInterval:  defaultPreparationHeartbeat,
		AgentTurnPreparationPollInterval:       defaultPreparationPollInterval,
		AgentTurnPreparationRetryDelay:         defaultPreparationRetryDelay,
		AgentTurnExecutionLeaseDuration:        defaultExecutionLeaseDuration,
		AgentTurnExecutionHeartbeatInterval:    defaultExecutionHeartbeat,
		AgentTurnExecutionPollInterval:         defaultExecutionPollInterval,
		AgentTurnExecutionTurnTimeout:          defaultExecutionTurnTimeout,
		AgentTurnExecutionCleanupTimeout:       defaultExecutionCleanupTimeout,
		WorkflowEffectLeaseDuration:            defaultWorkflowEffectLeaseDuration,
		WorkflowEffectHeartbeatInterval:        defaultWorkflowEffectHeartbeat,
		WorkflowEffectPollInterval:             defaultWorkflowEffectPollInterval,
		WorkflowEffectRetryDelay:               defaultWorkflowEffectRetryDelay,
		AgentTurnConcurrencyLimit:              defaultAgentTurnConcurrencyLimit,
		InfrastructureRetryLimit:               defaultInfrastructureRetryLimit,
		ParticipantRetentionDuration:           defaultParticipantRetention,
		AgentTurnMemoryBytes:                   defaultAgentTurnMemoryMiB << 20,
		AssignmentToolCacheWarningBytes:        defaultToolCacheWarningMiB << 20,
		AssignmentToolCachePollInterval:        defaultToolCachePollInterval,
		HTTPAddr:                               valueOrDefault(getenv("OMNIGREX_HTTP_ADDR"), defaultHTTPAddr),
		ReadinessTimeout:                       defaultReadinessTimeout,
		ShutdownTimeout:                        defaultShutdownTimeout,
	}

	var problems []error
	value := getenv("OMNIGREX_AGENT_MAX_STEPS")
	present := value != ""
	if len(lookup) > 0 {
		value, present = lookup[0]("OMNIGREX_AGENT_MAX_STEPS")
	}
	if present {
		limit, err := stepbudget.Parse(value)
		if err != nil {
			problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_MAX_STEPS: %w", err))
		} else {
			config.AgentMaxSteps = limit
		}
	}
	mode, authRoot, authErr := LoadProviderAuth(getenv)
	if authErr != nil {
		problems = append(problems, authErr)
	} else {
		config.OpenAIAuthMode, config.ProviderAuthRoot = mode, authRoot
		for _, root := range []string{config.RuntimeStateRoot, config.WorkspaceRoot, config.MiseRoot} {
			if authRoot == root || strings.HasPrefix(authRoot, root+string(filepath.Separator)) || strings.HasPrefix(root, authRoot+string(filepath.Separator)) {
				problems = append(problems, errors.New("OMNIGREX_PROVIDER_AUTH_ROOT must be separate from workspace, runtime state, and mise roots"))
			}
		}
	}
	if config.ExecutionBackend != "docker" && config.ExecutionBackend != "microsandbox" {
		problems = append(problems, fmt.Errorf("OMNIGREX_EXECUTION_BACKEND must be docker or microsandbox"))
	}
	if config.ExecutionBackend == "microsandbox" {
		for _, setting := range []struct{ name, value string }{
			{"OMNIGREX_MICROSANDBOX_EXECUTABLE", config.MicrosandboxExecutable},
			{"OMNIGREX_MICROSANDBOX_FIRMWARE", config.MicrosandboxFirmware},
			{"OMNIGREX_MICROSANDBOX_HOME", config.MicrosandboxHome},
		} {
			if !filepath.IsAbs(setting.value) || filepath.Clean(setting.value) != setting.value || strings.ContainsAny(setting.value, ":\x00\n") {
				problems = append(problems, fmt.Errorf("%s must be a clean absolute path", setting.name))
			}
		}
		if len(config.MicrosandboxHome) > 40 {
			problems = append(problems, fmt.Errorf("OMNIGREX_MICROSANDBOX_HOME must not exceed 40 bytes (Unix socket path budget)"))
		}
		if strings.TrimSpace(config.MicrosandboxNamespace) == "" || strings.ContainsAny(config.MicrosandboxNamespace, "\x00\n=") {
			problems = append(problems, fmt.Errorf("OMNIGREX_MICROSANDBOX_NAMESPACE must be a nonempty label value"))
		}
		if value := getenv("OMNIGREX_MICROSANDBOX_CPUS"); value != "" {
			number, err := positiveInt64(value)
			if err != nil || number > 64 {
				problems = append(problems, fmt.Errorf("OMNIGREX_MICROSANDBOX_CPUS must be between 1 and 64"))
			} else {
				config.MicrosandboxCPUs = int(number)
			}
		}
		if value := getenv("OMNIGREX_MICROSANDBOX_ROOT_DISK_MIB"); value != "" {
			number, err := positiveInt64(value)
			if err != nil || number < 1024 || number > 1<<20 {
				problems = append(problems, fmt.Errorf("OMNIGREX_MICROSANDBOX_ROOT_DISK_MIB must be between 1024 and 1048576"))
			} else {
				config.MicrosandboxRootDiskMiB = number
			}
		}
	}
	if config.AgentInstructionsDir != "" && (!filepath.IsAbs(config.AgentInstructionsDir) || filepath.Clean(config.AgentInstructionsDir) != config.AgentInstructionsDir) {
		problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_INSTRUCTIONS_DIR must be a clean absolute path"))
	}
	databaseURL, err := url.Parse(config.DatabaseURL)
	if err != nil || (databaseURL.Scheme != "postgres" && databaseURL.Scheme != "postgresql") {
		problems = append(problems, fmt.Errorf("OMNIGREX_DATABASE_URL must be a PostgreSQL URL"))
	}
	if !filepath.IsAbs(config.DatabasePasswordSecretFile) {
		problems = append(problems, fmt.Errorf("OMNIGREX_DATABASE_PASSWORD_SECRET_FILE must be an absolute path"))
	}
	for _, root := range []struct {
		name  string
		value string
	}{
		{name: "OMNIGREX_WORKSPACE_ROOT", value: config.WorkspaceRoot},
		{name: "OMNIGREX_WORKSPACE_CAPTURE_ROOT", value: config.WorkspaceCaptureRoot},
		{name: "OMNIGREX_RUNTIME_STATE_ROOT", value: config.RuntimeStateRoot},
		{name: "OMNIGREX_MISE_ROOT", value: config.MiseRoot},
	} {
		if !filepath.IsAbs(root.value) || filepath.Clean(root.value) != root.value {
			problems = append(problems, fmt.Errorf("%s must be a clean absolute path", root.name))
		}
	}
	mcpEndpoint, err := url.Parse(config.MCPEndpointURL)
	if err != nil || (mcpEndpoint.Scheme != "http" && mcpEndpoint.Scheme != "https") || mcpEndpoint.Host == "" ||
		mcpEndpoint.User != nil || mcpEndpoint.RawQuery != "" || mcpEndpoint.Fragment != "" || mcpEndpoint.Path != "/mcp" {
		problems = append(problems, fmt.Errorf("OMNIGREX_MCP_ENDPOINT_URL must be an HTTP URL ending at /mcp without credentials, query, or fragment"))
	}
	if strings.TrimSpace(config.MCPAddr) == "" {
		problems = append(problems, fmt.Errorf("OMNIGREX_MCP_ADDR must not be blank"))
	}
	if !profile.IsExactRegistryImage(config.PiImage) {
		problems = append(problems, fmt.Errorf("OMNIGREX_PI_IMAGE must be a registry name with an exact sha256 digest"))
	}
	platformOS, platformArch, found := strings.Cut(getenv("OMNIGREX_PI_PLATFORM"), "/")
	config.PiPlatform = profile.Platform{OS: platformOS, Arch: platformArch}
	if !found || !profile.IsSupportedPlatform(config.PiPlatform) {
		problems = append(problems, fmt.Errorf("OMNIGREX_PI_PLATFORM must be a supported linux platform"))
	}
	if value := getenv("OMNIGREX_PI_STARTUP_TIMEOUT"); value != "" {
		duration, err := time.ParseDuration(value)
		if err != nil || duration < time.Microsecond || duration > maximumWorkerDuration {
			problems = append(problems, fmt.Errorf("OMNIGREX_PI_STARTUP_TIMEOUT must be between one microsecond and %s", maximumWorkerDuration))
		} else {
			config.PiStartupTimeout = duration
		}
	}
	if config.RuntimeProfileCompatibilityResultsFile != "" &&
		(!filepath.IsAbs(config.RuntimeProfileCompatibilityResultsFile) || filepath.Clean(config.RuntimeProfileCompatibilityResultsFile) != config.RuntimeProfileCompatibilityResultsFile) {
		problems = append(problems, fmt.Errorf("OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE must be a clean absolute path"))
	}
	githubAPIURL, err := url.Parse(config.GitHubAPIURL)
	if err != nil || githubAPIURL.Scheme != "https" || githubAPIURL.Host == "" || githubAPIURL.RawQuery != "" || githubAPIURL.Fragment != "" {
		problems = append(problems, fmt.Errorf("OMNIGREX_GITHUB_API_URL must be an HTTPS URL without query or fragment"))
	}
	if config.UIURL != "" {
		// Mirrored comments hold the address in a Markdown link.
		uiURL, err := url.Parse(config.UIURL)
		if err != nil || (uiURL.Scheme != "http" && uiURL.Scheme != "https") || uiURL.Host == "" || uiURL.User != nil ||
			strings.ContainsAny(config.UIURL, "?#()<>[] ") {
			problems = append(problems, fmt.Errorf("OMNIGREX_UI_URL must be an HTTP or HTTPS URL without credentials, query, fragment, spaces, or brackets"))
		}
	}
	for _, header := range []struct{ setting, name string }{
		{"OMNIGREX_UI_USER_HEADER", config.UIUserHeader}, {"OMNIGREX_UI_NAME_HEADER", config.UINameHeader}, {"OMNIGREX_UI_EMAIL_HEADER", config.UIEmailHeader},
	} {
		if !httpguts.ValidHeaderFieldName(header.name) {
			problems = append(problems, fmt.Errorf("%s must be the name of an HTTP header", header.setting))
		}
	}
	switch getenv("OMNIGREX_GITHUB_COLLABORATION") {
	case "", "on":
	case "off":
		config.GitHubCollaborationOff = true
	default:
		problems = append(problems, fmt.Errorf("OMNIGREX_GITHUB_COLLABORATION must be on or off"))
	}
	if value := getenv("OMNIGREX_GITHUB_ACCOUNTS"); strings.TrimSpace(value) != "" {
		for account := range strings.SplitSeq(value, ",") {
			account = strings.TrimSpace(account)
			if !githubLogin.MatchString(account) {
				problems = append(problems, fmt.Errorf("OMNIGREX_GITHUB_ACCOUNTS must be GitHub account names separated by commas"))
				break
			}
			config.GitHubAccounts = append(config.GitHubAccounts, account)
		}
	}
	gitRemoteBaseURL, err := gitremote.ParseBaseURL(config.GitRemoteBaseURL)
	if err != nil {
		problems = append(problems, fmt.Errorf("OMNIGREX_GIT_REMOTE_BASE_URL must be a clean HTTPS base URL without credentials, query, or fragment"))
	} else {
		config.GitRemoteBaseURL = gitRemoteBaseURL.String()
	}
	developerAppID, developerAppIDErr := positiveInt64(getenv("OMNIGREX_GITHUB_DEVELOPER_APP_ID"))
	if developerAppIDErr != nil {
		problems = append(problems, fmt.Errorf("OMNIGREX_GITHUB_DEVELOPER_APP_ID must be a positive integer"))
	} else {
		config.GitHubDeveloperAppID = developerAppID
	}
	reviewerAppID, reviewerAppIDErr := positiveInt64(getenv("OMNIGREX_GITHUB_REVIEWER_APP_ID"))
	if reviewerAppIDErr != nil {
		problems = append(problems, fmt.Errorf("OMNIGREX_GITHUB_REVIEWER_APP_ID must be a positive integer"))
	} else {
		config.GitHubReviewerAppID = reviewerAppID
	}
	if developerAppIDErr == nil && reviewerAppIDErr == nil && config.GitHubDeveloperAppID == config.GitHubReviewerAppID {
		problems = append(problems, fmt.Errorf("Developer and Reviewer GitHub App IDs must be distinct"))
	}
	for _, path := range []struct {
		name  string
		value string
	}{
		{name: "OMNIGREX_GITHUB_DEVELOPER_PRIVATE_KEY_FILE", value: config.GitHubDeveloperPrivateKeyFile},
		{name: "OMNIGREX_GITHUB_REVIEWER_PRIVATE_KEY_FILE", value: config.GitHubReviewerPrivateKeyFile},
		{name: "OMNIGREX_GITHUB_WEBHOOK_SECRET_FILE", value: config.GitHubWebhookSecretFile},
		{name: "OMNIGREX_PROVIDER_CREDENTIALS_FILE", value: config.ProviderCredentialsFile},
	} {
		if path.name == "OMNIGREX_PROVIDER_CREDENTIALS_FILE" && config.OpenAIAuthMode == "subscription" && path.value == "" {
			continue
		}
		if !filepath.IsAbs(path.value) {
			problems = append(problems, fmt.Errorf("%s must be an absolute path", path.name))
		}
	}
	for _, setting := range []struct {
		name  string
		value string
	}{
		{name: "OMNIGREX_DOCKER_AGENT_NETWORK", value: config.DockerAgentNetwork},
		{name: "OMNIGREX_WORKSPACE_VOLUME", value: config.WorkspaceVolume},
		{name: "OMNIGREX_RUNTIME_STATE_VOLUME", value: config.RuntimeStateVolume},
		{name: "OMNIGREX_MISE_VOLUME", value: config.MiseVolume},
	} {
		if strings.TrimSpace(setting.value) == "" {
			problems = append(problems, fmt.Errorf("%s must not be blank", setting.name))
		}
	}

	if timeout, err := LoadReadinessTimeout(getenv("OMNIGREX_READINESS_TIMEOUT")); err != nil {
		problems = append(problems, err)
	} else {
		config.ReadinessTimeout = timeout
	}

	if value := getenv("OMNIGREX_SHUTDOWN_TIMEOUT"); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil {
			problems = append(problems, fmt.Errorf("OMNIGREX_SHUTDOWN_TIMEOUT must be a valid duration"))
		} else if timeout <= 0 {
			problems = append(problems, fmt.Errorf("OMNIGREX_SHUTDOWN_TIMEOUT must be positive"))
		} else {
			config.ShutdownTimeout = timeout
		}
	}

	if value := getenv("OMNIGREX_WEBHOOK_LEASE_DURATION"); value != "" {
		duration, err := time.ParseDuration(value)
		if err != nil {
			problems = append(problems, fmt.Errorf("OMNIGREX_WEBHOOK_LEASE_DURATION must be a valid duration"))
		} else if duration < minimumWebhookLeaseDuration {
			problems = append(problems, fmt.Errorf("OMNIGREX_WEBHOOK_LEASE_DURATION must be at least %s", minimumWebhookLeaseDuration))
		} else {
			config.WebhookLeaseDuration = duration
		}
	}

	if value := getenv("OMNIGREX_WEBHOOK_POLL_INTERVAL"); value != "" {
		duration, err := time.ParseDuration(value)
		if err != nil {
			problems = append(problems, fmt.Errorf("OMNIGREX_WEBHOOK_POLL_INTERVAL must be a valid duration"))
		} else if duration <= 0 {
			problems = append(problems, fmt.Errorf("OMNIGREX_WEBHOOK_POLL_INTERVAL must be positive"))
		} else {
			config.WebhookPollInterval = duration
		}
	}

	durationSettings := []struct {
		name        string
		destination *time.Duration
	}{
		{name: "OMNIGREX_MCP_MUTATION_OPERATION_TIMEOUT", destination: &config.MCPMutationOperationTimeout},
		{name: "OMNIGREX_AGENT_TURN_PREPARATION_LEASE_DURATION", destination: &config.AgentTurnPreparationLeaseDuration},
		{name: "OMNIGREX_AGENT_TURN_PREPARATION_HEARTBEAT_INTERVAL", destination: &config.AgentTurnPreparationHeartbeatInterval},
		{name: "OMNIGREX_AGENT_TURN_PREPARATION_POLL_INTERVAL", destination: &config.AgentTurnPreparationPollInterval},
		{name: "OMNIGREX_AGENT_TURN_PREPARATION_RETRY_DELAY", destination: &config.AgentTurnPreparationRetryDelay},
		{name: "OMNIGREX_AGENT_TURN_EXECUTION_LEASE_DURATION", destination: &config.AgentTurnExecutionLeaseDuration},
		{name: "OMNIGREX_AGENT_TURN_EXECUTION_HEARTBEAT_INTERVAL", destination: &config.AgentTurnExecutionHeartbeatInterval},
		{name: "OMNIGREX_AGENT_TURN_EXECUTION_POLL_INTERVAL", destination: &config.AgentTurnExecutionPollInterval},
		{name: "OMNIGREX_AGENT_TURN_EXECUTION_TURN_TIMEOUT", destination: &config.AgentTurnExecutionTurnTimeout},
		{name: "OMNIGREX_AGENT_TURN_EXECUTION_CLEANUP_TIMEOUT", destination: &config.AgentTurnExecutionCleanupTimeout},
		{name: "OMNIGREX_WORKFLOW_EFFECT_LEASE_DURATION", destination: &config.WorkflowEffectLeaseDuration},
		{name: "OMNIGREX_WORKFLOW_EFFECT_HEARTBEAT_INTERVAL", destination: &config.WorkflowEffectHeartbeatInterval},
		{name: "OMNIGREX_WORKFLOW_EFFECT_POLL_INTERVAL", destination: &config.WorkflowEffectPollInterval},
		{name: "OMNIGREX_WORKFLOW_EFFECT_RETRY_DELAY", destination: &config.WorkflowEffectRetryDelay},
		{name: "OMNIGREX_PARTICIPANT_RETENTION_DURATION", destination: &config.ParticipantRetentionDuration},
	}
	validDuration := make(map[string]bool, len(durationSettings))
	for _, setting := range durationSettings {
		validDuration[setting.name] = true
		value := getenv(setting.name)
		if value == "" {
			continue
		}
		duration, err := time.ParseDuration(value)
		if err != nil {
			validDuration[setting.name] = false
			problems = append(problems, fmt.Errorf("%s must be a valid duration", setting.name))
			continue
		}
		if duration < time.Microsecond || duration > maximumWorkerDuration {
			validDuration[setting.name] = false
			problems = append(problems, fmt.Errorf("%s must be between one microsecond and %s", setting.name, maximumWorkerDuration))
			continue
		}
		*setting.destination = duration
	}
	if validDuration["OMNIGREX_AGENT_TURN_PREPARATION_HEARTBEAT_INTERVAL"] && validDuration["OMNIGREX_AGENT_TURN_PREPARATION_LEASE_DURATION"] &&
		config.AgentTurnPreparationHeartbeatInterval >= config.AgentTurnPreparationLeaseDuration {
		problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_TURN_PREPARATION_HEARTBEAT_INTERVAL must be shorter than OMNIGREX_AGENT_TURN_PREPARATION_LEASE_DURATION"))
	}
	if validDuration["OMNIGREX_AGENT_TURN_EXECUTION_HEARTBEAT_INTERVAL"] && validDuration["OMNIGREX_AGENT_TURN_EXECUTION_LEASE_DURATION"] &&
		config.AgentTurnExecutionHeartbeatInterval >= config.AgentTurnExecutionLeaseDuration {
		problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_TURN_EXECUTION_HEARTBEAT_INTERVAL must be shorter than OMNIGREX_AGENT_TURN_EXECUTION_LEASE_DURATION"))
	}
	if validDuration["OMNIGREX_WORKFLOW_EFFECT_HEARTBEAT_INTERVAL"] && validDuration["OMNIGREX_WORKFLOW_EFFECT_LEASE_DURATION"] &&
		config.WorkflowEffectHeartbeatInterval >= config.WorkflowEffectLeaseDuration {
		problems = append(problems, fmt.Errorf("OMNIGREX_WORKFLOW_EFFECT_HEARTBEAT_INTERVAL must be shorter than OMNIGREX_WORKFLOW_EFFECT_LEASE_DURATION"))
	}

	if value := getenv("OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT"); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil || limit <= 0 || strconv.Itoa(limit) != value {
			problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT must be a positive integer"))
		} else {
			config.AgentTurnConcurrencyLimit = limit
		}
	}
	if value := getenv("OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT"); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > maximumInfrastructureRetryLimit || strconv.Itoa(limit) != value {
			problems = append(problems, fmt.Errorf("OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT must be an integer from 0 to %d", maximumInfrastructureRetryLimit))
		} else {
			config.InfrastructureRetryLimit = limit
		}
	}
	if value := getenv("OMNIGREX_AGENT_TURN_MEMORY_MIB"); value != "" {
		mib, err := positiveInt64(value)
		if err != nil || mib > math.MaxInt64/(1<<20) {
			problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_TURN_MEMORY_MIB must be a positive integer of MiB that fits in int64 bytes"))
		} else {
			config.AgentTurnMemoryBytes = mib << 20
		}
	}
	if value := getenv("OMNIGREX_ASSIGNMENT_TOOL_CACHE_WARNING_MIB"); value != "" {
		mib, err := positiveInt64(value)
		if err != nil || mib > math.MaxInt64/(1<<20) {
			problems = append(problems, fmt.Errorf("OMNIGREX_ASSIGNMENT_TOOL_CACHE_WARNING_MIB must be a positive integer of MiB that fits in int64 bytes"))
		} else {
			config.AssignmentToolCacheWarningBytes = mib << 20
		}
	}
	if value := getenv("OMNIGREX_ASSIGNMENT_TOOL_CACHE_POLL_INTERVAL"); value != "" {
		interval, err := time.ParseDuration(value)
		if err != nil {
			problems = append(problems, fmt.Errorf("OMNIGREX_ASSIGNMENT_TOOL_CACHE_POLL_INTERVAL must be a valid duration"))
		} else if interval < time.Microsecond || interval > maximumWorkerDuration {
			problems = append(problems, fmt.Errorf("OMNIGREX_ASSIGNMENT_TOOL_CACHE_POLL_INTERVAL must be between one microsecond and %s", maximumWorkerDuration))
		} else {
			config.AssignmentToolCachePollInterval = interval
		}
	}
	config.AgentPathEnvironmentAllowlist, err = turnconfig.Allowlist(getenv("OMNIGREX_AGENT_PATH_ENV_ALLOWLIST"))
	if err != nil {
		problems = append(problems, fmt.Errorf("OMNIGREX_AGENT_PATH_ENV_ALLOWLIST: %w", err))
	}

	if len(problems) != 0 {
		return Config{}, &ValidationError{problems: problems}
	}
	return config, nil
}

func positiveInt64(value string) (int64, error) {
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number <= 0 || strconv.FormatInt(number, 10) != value {
		return 0, fmt.Errorf("not a canonical positive integer")
	}
	return number, nil
}

func valueOrDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
