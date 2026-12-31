package workspace

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/startuptiming"
	"github.com/jozala/omnigrex/internal/uuidtext"
)

var (
	ErrCredentialInRemote = errors.New("repository remote must not contain credentials")
	ErrInvalidCredential  = errors.New("invalid repository credential")
	ErrInvalidRemote      = errors.New("invalid repository remote")
	ErrInvalidRevision    = errors.New("invalid Git revision")
)

type Checkout struct {
	AssignmentID   string
	RepositoryURL  string
	Credential     string
	Revision       string
	ExecutionEpoch int64
	Fence          WorkspaceFence
}

// Preparation binds trusted checkout acquisition to an exact execution identity.
// Checkout paths remain private to the workspace service.
type Preparation struct {
	Key      execution.Key
	Checkout Checkout
}

func (lifecycle *Lifecycle) Prepare(ctx context.Context, request Preparation) (execution.WorkspaceRef, error) {
	if !validWorkspaceKey(request.Key) || request.Checkout.AssignmentID != request.Key.AssignmentID ||
		request.Checkout.ExecutionEpoch != request.Key.ExecutionEpoch {
		return execution.WorkspaceRef{}, execution.ErrConflict
	}
	ctx = startuptiming.WithLogger(ctx, slog.Default().With("agent_turn_id", request.Key.AgentTurnID, "execution_epoch", request.Key.ExecutionEpoch))
	if _, err := lifecycle.PrepareWorkspace(ctx, request.Checkout); err != nil {
		return execution.WorkspaceRef{}, err
	}
	seed, err := normalizeObjectID(request.Checkout.Revision)
	if err != nil {
		return execution.WorkspaceRef{}, err
	}
	return execution.WorkspaceRef{Key: request.Key, Seed: seed}, nil
}

func validWorkspaceKey(key execution.Key) bool {
	return uuidtext.Valid(key.AssignmentID) && uuidtext.Valid(key.AgentSessionID) && uuidtext.Valid(key.AgentTurnID) &&
		key.ExecutionEpoch > 0 && key.RuntimeProfileName != "" && key.RuntimeProfileVersion != ""
}

func (lifecycle *Lifecycle) PrepareWorkspace(ctx context.Context, checkout Checkout) (result Paths, err error) {
	steps := startuptiming.New(ctx, startuptiming.Logger(ctx), "workspace")
	defer func() { steps.Finish(&err) }()
	steps.Next("storage_writer")
	err = lifecycle.withStorageWriter(ctx, checkout.AssignmentID, func(ctx context.Context) error {
		steps.Next("prepare")
		var inner error
		result, inner = lifecycle.rawPrepareWorkspace(ctx, checkout)
		return inner
	})
	return result, err
}

func (lifecycle *Lifecycle) rawPrepareWorkspace(ctx context.Context, checkout Checkout) (paths Paths, err error) {
	steps := startuptiming.New(ctx, startuptiming.Logger(ctx), "workspace_prepare")
	defer func() { steps.Finish(&err) }()
	steps.Next("directories")
	paths, err = lifecycle.Paths(checkout.AssignmentID)
	if err != nil {
		return Paths{}, err
	}
	if err := validateRemote(checkout.RepositoryURL); err != nil {
		return Paths{}, err
	}
	if err := validateCredential(checkout.Credential); err != nil {
		return Paths{}, err
	}
	revision, err := normalizeObjectID(checkout.Revision)
	if err != nil {
		return Paths{}, err
	}
	if err := ensureAssignmentDirectory(lifecycle.workspaceRoot, filepath.Dir(paths.Workspace)); err != nil {
		return Paths{}, fmt.Errorf("create assignment workspace parent: %w", err)
	}
	if err := cleanupOldEpochDirectories(ctx, filepath.Dir(paths.Workspace), "workspace-staged-", checkout.ExecutionEpoch); err != nil {
		return Paths{}, fmt.Errorf("remove abandoned staged workspaces: %w", err)
	}
	staged, err := os.MkdirTemp(filepath.Dir(paths.Workspace), "workspace-staged-"+strconv.FormatInt(checkout.ExecutionEpoch, 10)+"-")
	if err != nil {
		return Paths{}, fmt.Errorf("create staged assignment workspace: %w", err)
	}
	defer func() {
		steps.Finish(&err)
		if staged != "" {
			if cleanupErr := cleanupDetachedWorkspace(ctx, staged); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("remove incomplete staged workspace: %w", cleanupErr))
			}
		}
	}()

	steps.Next("clone")
	if err = lifecycle.git(ctx, "clone repository", "", checkout.Credential,
		"clone", "--no-checkout", "--origin=origin", "--config", "core.hooksPath=/dev/null", "--", checkout.RepositoryURL, staged); err != nil {
		return Paths{}, err
	}
	steps.Next("configure_git")
	if err = lifecycle.git(ctx, "set credential-free remote", staged, "",
		"remote", "set-url", "origin", checkout.RepositoryURL); err != nil {
		return Paths{}, err
	}
	if err = lifecycle.git(ctx, "disable repository hooks", staged, "",
		"config", "--local", "core.hooksPath", "/dev/null"); err != nil {
		return Paths{}, err
	}
	for _, identity := range []struct{ key, value string }{
		{"user.name", "Omnigrex"}, {"user.email", "agent@omnigrex.invalid"},
	} {
		if err = lifecycle.git(ctx, "configure workspace commit identity", staged, "",
			"config", "--local", identity.key, identity.value); err != nil {
			return Paths{}, err
		}
	}
	steps.Next("fetch")
	if err = lifecycle.git(ctx, "fetch exact revision", staged, checkout.Credential,
		"fetch", "--force", "--no-tags", "origin", revision); err != nil {
		return Paths{}, err
	}
	steps.Next("checkout")
	if err = lifecycle.git(ctx, "check out exact revision", staged, "",
		"checkout", "--detach", "--force", revision); err != nil {
		return Paths{}, err
	}
	if err = lifecycle.git(ctx, "reset exact revision", staged, "",
		"reset", "--hard", revision); err != nil {
		return Paths{}, err
	}
	if err = lifecycle.git(ctx, "clean workspace", staged, "",
		"clean", "-ffdx"); err != nil {
		return Paths{}, err
	}
	if _, err = inspectOwnedDirectory(staged); err != nil {
		return Paths{}, err
	}
	steps.Next("promote")
	var detached string
	promote := func(fenceCtx context.Context) error {
		detached, err = swapAssignmentWorkspace(fenceCtx, paths.Workspace, staged, checkout.ExecutionEpoch)
		if err == nil {
			staged = ""
		}
		return err
	}
	if checkout.Fence != nil {
		err = checkout.Fence(ctx, promote)
	} else {
		err = promote(ctx)
	}
	if err != nil {
		return Paths{}, fmt.Errorf("promote staged assignment workspace: %w", err)
	}
	if staged != "" {
		return Paths{}, errors.New("promote staged assignment workspace: fence did not run promotion")
	}
	steps.Next("remove_retired")
	if detached != "" {
		if err := removeOwnedWorkspaceTree(ctx, detached); err != nil {
			return Paths{}, fmt.Errorf("remove detached previous workspace: %w", err)
		}
	}
	if err := cleanupOldEpochDirectories(ctx, filepath.Dir(paths.Workspace), "workspace-retired-", checkout.ExecutionEpoch); err != nil {
		return Paths{}, fmt.Errorf("remove older detached workspaces: %w", err)
	}
	return paths, nil
}

func (lifecycle *Lifecycle) git(ctx context.Context, operation, directory, credential string, arguments ...string) error {
	_, err := lifecycle.gitOutput(ctx, operation, directory, credential, nil, arguments...)
	return err
}

func (lifecycle *Lifecycle) gitOutput(ctx context.Context, operation, directory, credential string, extraEnvironment map[string]string, arguments ...string) (string, error) {
	command := exec.CommandContext(ctx, lifecycle.gitExecutable, arguments...)
	if scope, ok := ctx.Value(storageFenceKey{}).(*storageFenceScope); ok && scope.lifecycle == lifecycle && scope.active.Load() {
		command.ExtraFiles = []*os.File{scope.file}
	}
	command.Dir = directory
	command.Env = commandEnvironment(credential, "")
	for name, value := range extraEnvironment {
		command.Env = append(command.Env, name+"="+value)
	}
	output, err := command.CombinedOutput()
	if err == nil {
		if strings.IndexByte(string(output), 0) >= 0 {
			return string(output), nil
		}
		return strings.TrimSpace(string(output)), nil
	}
	detail := strings.TrimSpace(redact(string(output), credential))
	if detail == "" {
		detail = redact(err.Error(), credential)
	}
	return "", fmt.Errorf("%s: %s", operation, detail)
}

func commandEnvironment(credential, miseDataDir string) []string {
	allowed := []string{
		"ALL_PROXY", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "PATH", "SSL_CERT_DIR", "SSL_CERT_FILE", "TMP", "TEMP", "TMPDIR",
		"all_proxy", "https_proxy", "http_proxy", "no_proxy",
	}
	environment := make([]string, 0, len(allowed)+12)
	for _, name := range allowed {
		if value, ok := os.LookupEnv(name); ok {
			environment = append(environment, name+"="+value)
		}
	}
	environment = append(environment,
		"HOME=",
		"LANG=C",
		"LC_ALL=C",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0="+os.DevNull,
		"GIT_CONFIG_KEY_1=credential.helper",
		"GIT_CONFIG_VALUE_1=",
		"GIT_CONFIG_KEY_2=core.fsmonitor",
		"GIT_CONFIG_VALUE_2=false",
	)
	configCount := 3
	if credential != "" {
		environment = append(environment,
			"GIT_CONFIG_KEY_3=http.extraHeader",
			"GIT_CONFIG_VALUE_3="+gitAuthorizationHeader(credential),
		)
		configCount++
	}
	environment = append(environment, fmt.Sprintf("GIT_CONFIG_COUNT=%d", configCount))
	if miseDataDir != "" {
		environment = append(environment, "MISE_DATA_DIR="+miseDataDir)
	}
	return environment
}

func gitAuthorizationHeader(credential string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + credential))
	return "Authorization: Basic " + encoded
}

func validateRemote(value string) error {
	if value == "" || strings.TrimSpace(value) != value || strings.ContainsRune(value, '\x00') {
		return ErrInvalidRemote
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return ErrInvalidRemote
	}
	if parsed.User != nil {
		return ErrCredentialInRemote
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return ErrInvalidRemote
	}
	if parsed.Scheme == "" {
		if !filepath.IsAbs(value) || filepath.Clean(value) != value {
			return ErrInvalidRemote
		}
		return nil
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" && parsed.Scheme != "file" {
		return ErrInvalidRemote
	}
	if parsed.Scheme != "file" && parsed.Host == "" {
		return ErrInvalidRemote
	}
	return nil
}

func validateCredential(value string) error {
	for _, character := range value {
		if character > unicode.MaxASCII || unicode.IsSpace(character) || unicode.IsControl(character) {
			return ErrInvalidCredential
		}
	}
	return nil
}

func normalizeObjectID(value string) (string, error) {
	if len(value) != 40 && len(value) != 64 {
		return "", ErrInvalidRevision
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			lower := character | 0x20
			if lower < 'a' || lower > 'f' {
				return "", ErrInvalidRevision
			}
		}
	}
	return strings.ToLower(value), nil
}

func redact(value, secret string) string {
	if secret == "" {
		return value
	}
	value = strings.ReplaceAll(value, secret, "[REDACTED]")
	encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + secret))
	return strings.ReplaceAll(value, encoded, "[REDACTED]")
}
