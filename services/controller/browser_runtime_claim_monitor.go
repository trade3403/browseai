package main

import (
	"context"
	"time"
)

// Monitor a fixed claim until cancellation or the first failed check.
// The caller must stop its runtime and retain its control lock until the
// process is confirmed stopped. This function neither launches nor stops it.
func monitorBrowserRuntimeClaim(ctx context.Context, in browserProfileRequest, token string, grant browserProfileGrant, check browserProfileChecker, interval time.Duration) error {
	if ctx == nil || check == nil || !validBrowserProfileRequest(in) || !validBrowserProfileGrant(grant) ||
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
		valid := boundedBrowserRuntimeCheck(probe, in, token, grant, check)
		cancel()
		if !valid || ctx.Err() != nil {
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

// A checker must honor its context. Even if a faulty checker does not,
// the monitor fails closed at the deadline; no further checks are started.
func boundedBrowserRuntimeCheck(ctx context.Context, in browserProfileRequest, token string, grant browserProfileGrant, check browserProfileChecker) bool {
	if ctx.Err() != nil {
		return false
	}
	result := make(chan bool, 1)
	go func() {
		current, err := check(ctx, in, token)
		result <- err == nil && current == grant
	}()
	select {
	case valid := <-result:
		return valid && ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
