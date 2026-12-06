package session

import (
	"context"
	"time"
)

func heartbeatHumanPromptLease(ctx context.Context, lease HumanPromptLease, extension, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := lease.Heartbeat(ctx, extension); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}
