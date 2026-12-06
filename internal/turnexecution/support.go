package turnexecution

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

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
