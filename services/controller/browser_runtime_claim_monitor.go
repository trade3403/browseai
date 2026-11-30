package main

import (
	"context"
	"time"
)

// Monitor a fixed claim until cancellation or the first failed check.
// The caller must stop its runtime and retain its control lock until the
// process is confirmed stopped. This function neither launches nor stops it.
func monitorBrowserRuntimeClaim(ctx context.Context, in browserProfileRequest, token string, grant browserProfileGrant, check browserProfileChecker, interval time.Duration) error {
	if check == nil || !validBrowserProfileRequest(in) || !validBrowserProfileGrant(grant) ||
		interval <= 0 || interval > 5*time.Second {
		return errBrowserNode
	}
	if _, err := browserCredentialDigest(token); err != nil {
		return errBrowserNode
	}
	for {
		if ctx.Err() != nil {
			return errBrowserNode
		}
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		current, err := check(probe, in, token)
		probeErr := probe.Err()
		cancel()
		if err != nil || probeErr != nil || ctx.Err() != nil || current != grant {
			return errBrowserNode
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errBrowserNode
		case <-timer.C:
		}
	}
}
