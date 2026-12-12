package turnexecution

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/telemetry"
)

const maximumWorkerDuration = 365 * 24 * time.Hour

func finishOperation(ctx context.Context, operation *telemetry.Operation, err *error) {
	if errors.Is(*err, execution.ErrAuthorityLost) {
		telemetry.SetOutcome(ctx, telemetry.Cancelled, "fence_lost")
	} else if errors.Is(*err, ErrRuntimeOOMKilled) {
		telemetry.SetOutcome(ctx, telemetry.Failure, "runtime_oom_killed")
	} else if errors.Is(*err, context.DeadlineExceeded) {
		telemetry.SetOutcome(ctx, telemetry.Timeout, "deadline_exceeded")
	} else if errors.Is(*err, context.Canceled) {
		telemetry.SetOutcome(ctx, telemetry.Cancelled, "cancelled")
	}
	operation.Finish(err)
}

func nilDependency(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

func waitForPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func collectStringSecrets(value any, secrets *[]string) {
	switch typed := value.(type) {
	case string:
		*secrets = append(*secrets, typed)
	case []any:
		for _, item := range typed {
			collectStringSecrets(item, secrets)
		}
	case map[string]any:
		for _, item := range typed {
			collectStringSecrets(item, secrets)
		}
	}
}

func providerCredentialSecrets(raw json.RawMessage) []string {
	secrets := []string{string(raw)}
	var decoded any
	if json.Unmarshal(raw, &decoded) == nil {
		collectStringSecrets(decoded, &secrets)
	}
	return secrets
}

type safeLaunchError struct {
	message string
	cause   error
}

func (err safeLaunchError) Error() string        { return err.message }
func (err safeLaunchError) Is(target error) bool { return errors.Is(err.cause, target) }

func sanitizeLaunchError(err error, secrets []string) error {
	return safeLaunchError{message: redactSecrets(err.Error(), secrets), cause: err}
}

func redactSecrets(message string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[REDACTED]")
		}
	}
	return message
}

func zeroBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

// AgentTextRedactor returns the coordinator's redactor of agent text
// (coordinator.Config.Redact, LL3): it leaves out the model provider
// credential bundle that every agent holds, as CredentialRedactor does,
// and, when subscription is not nil, the subscription credentials that
// subscription.Redact leaves out.
func AgentTextRedactor(providerCredential json.RawMessage, subscription *providerauth.Manager) func(string) string {
	redactCredential := CredentialRedactor(providerCredential)
	return func(text string) string {
		text = redactCredential(text)
		if subscription != nil {
			text = subscription.Redact(text)
		}
		return text
	}
}

// minRedactedValue is the shortest value of a credential bundle that
// CredentialRedactor leaves out of text: a shorter one, such as a region,
// is no secret, and removing it would garble the text.
const minRedactedValue = 8

// CredentialRedactor returns the redactor of the model provider credential
// bundle raw, which an agent holds (LL3): it replaces the bundle and each
// of its string values in text, but the values of its type members, which
// name a kind of credential and are no secret, and values shorter than
// minRedactedValue. The redactor keeps its own copies of the values, so the
// caller may zero raw.
func CredentialRedactor(raw json.RawMessage) func(string) string {
	var secrets []string
	if document := strings.TrimSpace(string(raw)); document != "" {
		secrets = append(secrets, document)
	}
	var decoded any
	if json.Unmarshal(raw, &decoded) == nil {
		collectCredentialValues(decoded, &secrets)
	}
	// A longer secret goes first, so none is left half replaced.
	slices.SortStableFunc(secrets, func(left, right string) int { return len(right) - len(left) })
	return func(text string) string { return redactSecrets(text, secrets) }
}

// collectCredentialValues appends the string values of a decoded credential
// bundle that CredentialRedactor leaves out of text.
func collectCredentialValues(value any, secrets *[]string) {
	switch typed := value.(type) {
	case string:
		if len(typed) >= minRedactedValue {
			*secrets = append(*secrets, typed)
		}
	case []any:
		for _, item := range typed {
			collectCredentialValues(item, secrets)
		}
	case map[string]any:
		for name, item := range typed {
			if name != "type" {
				collectCredentialValues(item, secrets)
			}
		}
	}
}
