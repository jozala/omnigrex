package memorytarget

import "context"

// Queued reads from the platform which Turn requests wait to be claimed.
func (requests admittingRequests) Queued(ctx context.Context, requestIDs []string) (map[string]bool, error) {
	return requests.target.platform.Queued(ctx, requestIDs)
}
