package github

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var ErrInstallationPermissions = errors.New("GitHub App installation permissions do not match the required policy")

// DeveloperAppPermissions returns the exact least-privilege repository permissions required by the Developer App.
func DeveloperAppPermissions() InstallationPermissions {
	return InstallationPermissions{
		"metadata":       "read",
		"checks":         "read",
		"actions":        "read",
		"statuses":       "read",
		"administration": "read",
		"contents":       "write",
		"issues":         "write",
		"pull_requests":  "write",
		"workflows":      "write",
	}
}

// DeveloperAppEvents returns the exact webhook events to which the Developer App subscribes.
func DeveloperAppEvents() []string {
	return []string{"issues", "issue_comment", "pull_request", "pull_request_review", "push", "repository"}
}

// ReviewerAppPermissions returns the exact least-privilege repository permissions required by the Reviewer App.
func ReviewerAppPermissions() InstallationPermissions {
	return InstallationPermissions{
		"metadata":      "read",
		"contents":      "read",
		"pull_requests": "write",
	}
}

// RepositoryInstallationAPI is the narrow GitHub API surface needed to mint repository credentials.
type RepositoryInstallationAPI interface {
	ResolveRepositoryInstallation(context.Context, string, string, string) (int64, error)
	VerifyRepositoryInstallation(context.Context, string, int64, string, string) error
	CreateInstallationToken(context.Context, string, int64, ...int64) (InstallationToken, error)
}

// RepositoryInstallationCredentialProvider resolves a repository's App installation and returns a cached token.
type RepositoryInstallationCredentialProvider struct {
	appJWT AppJWTProvider
	api    RepositoryInstallationAPI
	tokens *InstallationTokenCache
}

// NewRepositoryInstallationCredentialProvider creates a credential provider for one GitHub App identity.
func NewRepositoryInstallationCredentialProvider(appJWT AppJWTProvider, api RepositoryInstallationAPI, requiredPermissions InstallationPermissions, clock Clock) (*RepositoryInstallationCredentialProvider, error) {
	if appJWT == nil {
		return nil, errors.New("repository installation credential App JWT provider is nil")
	}
	if api == nil {
		return nil, errors.New("repository installation credential API is nil")
	}
	return &RepositoryInstallationCredentialProvider{
		appJWT: appJWT,
		api:    api,
		tokens: NewInstallationTokenCache(appJWT, credentialSafeTokenRequester{
			api: api, requiredPermissions: cloneInstallationPermissions(requiredPermissions),
		}, clock),
	}, nil
}

// RepositoryCredential returns a short-lived installation token for the named
// repository. It is limited to the repository with repositoryID, so nothing is
// written to another repository that took the name over after a rename. A caller
// that knows only the name passes 0, and the token then reaches every repository
// of the installation.
func (provider *RepositoryInstallationCredentialProvider) RepositoryCredential(ctx context.Context, owner, repository string, repositoryID int64) (credential string, err error) {
	if provider == nil || provider.appJWT == nil || provider.api == nil || provider.tokens == nil {
		return "", errors.New("repository installation credential provider is not configured")
	}
	appJWT, err := provider.appJWT.AppJWT(ctx)
	if err != nil {
		return "", fmt.Errorf("create GitHub App JWT for repository installation: %w", err)
	}
	defer func() {
		if err != nil {
			err = redactSecret(err, appJWT)
		}
	}()
	installationID, err := provider.api.ResolveRepositoryInstallation(ctx, appJWT, owner, repository)
	if err != nil {
		return "", fmt.Errorf("resolve GitHub repository installation: %w", err)
	}
	credential, err = provider.tokens.RepositoryToken(ctx, installationID, repositoryID)
	if err != nil {
		return "", fmt.Errorf("create GitHub repository installation credential: %w", err)
	}
	return credential, nil
}

// VerifyRepositoryInstallation checks that the current repository identity still belongs to the expected Developer App installation.
// An installation token can read a public repository even after losing access, so this check uses the App identity.
func (provider *RepositoryInstallationCredentialProvider) VerifyRepositoryInstallation(ctx context.Context, installationID int64, owner, repository string) (err error) {
	if provider == nil || provider.appJWT == nil || provider.api == nil || provider.tokens == nil {
		return errors.New("repository installation credential provider is not configured")
	}
	if installationID <= 0 {
		return &ConfigurationError{Cause: ErrInvalidInstallationID}
	}
	appJWT, err := provider.appJWT.AppJWT(ctx)
	if err != nil {
		return fmt.Errorf("create GitHub App JWT for repository verification: %w", err)
	}
	defer func() {
		if err != nil {
			err = redactSecret(err, appJWT)
		}
	}()
	return provider.api.VerifyRepositoryInstallation(ctx, appJWT, installationID, owner, repository)
}

type secretSafeError struct {
	message     string
	metadata    SafeErrorMetadata
	diagnostics FailureDiagnostics
}

func (err secretSafeError) Error() string { return err.message }
func (err secretSafeError) SafeErrorMetadata() SafeErrorMetadata {
	return err.metadata
}
func (err secretSafeError) Transient() bool { return err.metadata.Transient }

// Unwrap returns the diagnostics of the failure alone, whose fields are
// allowlisted (SafeFailureDiagnostics).
func (err secretSafeError) Unwrap() error {
	return &diagnosticError{detail: err.diagnostics, response: true}
}

func redactSecret(err error, secret string) error {
	if secret == "" {
		return err
	}
	message := err.Error()
	message = strings.ReplaceAll(message, secret, "[REDACTED]")
	return secretSafeError{message: message, metadata: ExtractSafeErrorMetadata(err), diagnostics: SafeFailureDiagnostics(err)}
}

type credentialSafeTokenRequester struct {
	api                 RepositoryInstallationAPI
	requiredPermissions InstallationPermissions
}

func (requester credentialSafeTokenRequester) CreateInstallationToken(ctx context.Context, appJWT string, installationID int64, repositoryIDs ...int64) (InstallationToken, error) {
	token, err := requester.api.CreateInstallationToken(ctx, appJWT, installationID, repositoryIDs...)
	if err != nil {
		return InstallationToken{}, redactSecret(err, appJWT)
	}
	if !hasExactInstallationPermissions(token.Permissions, requester.requiredPermissions) {
		return InstallationToken{}, &ConfigurationError{Cause: ErrInstallationPermissions}
	}
	return token, nil
}

func hasExactInstallationPermissions(actual, required InstallationPermissions) bool {
	if len(required) == 0 {
		return true
	}
	if len(actual) != len(required) {
		return false
	}
	for permission, level := range required {
		if actual[permission] != level {
			return false
		}
	}
	return true
}

func cloneInstallationPermissions(permissions InstallationPermissions) InstallationPermissions {
	if permissions == nil {
		return nil
	}
	cloned := make(InstallationPermissions, len(permissions))
	for permission, level := range permissions {
		cloned[permission] = level
	}
	return cloned
}
