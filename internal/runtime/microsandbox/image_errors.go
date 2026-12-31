//go:build microsandbox && cgo

package microsandbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
)

// Only these locally constructed details cross the public error boundary.
// Never wrap a transport/SDK/filesystem error: it can contain URLs, paths,
// credentials or response bodies, even when its outer message looks harmless.
type imageUnavailableReason struct{ step, reason string }

func (err *imageUnavailableReason) Error() string {
	return fmt.Sprintf("%s: %s: %s", errImageUnavailable, err.step, err.reason)
}
func (err *imageUnavailableReason) Unwrap() error { return errImageUnavailable }

func imageUnavailableAt(step string, source error) error {
	var safe *imageUnavailableReason
	var registry *registryFetchError
	reason := "operation failed"
	switch {
	case errors.As(source, &safe):
		return safe
	case errors.As(source, &registry):
		return registry
	case errors.Is(source, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(source, context.Canceled):
		reason = "canceled"
	case errors.Is(source, os.ErrNotExist):
		reason = "not found"
	case errors.Is(source, errImageCorrupt):
		reason = "invalid or oversized document"
	case errors.Is(source, os.ErrPermission):
		reason = "permission denied"
	default:
		var timeout net.Error
		if errors.As(source, &timeout) && timeout.Timeout() {
			reason = "timeout"
		}
	}
	return &imageUnavailableReason{step: step, reason: reason}
}
