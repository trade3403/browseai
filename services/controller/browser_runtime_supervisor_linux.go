package main

import (
	"context"
	"io"
	"time"
)

type browserRuntimeOutcome struct {
	Reason string
	Err    error
}

const (
	browserRuntimeClaimLost  = "claim_lost"
	browserRuntimeLeaderExit = "leader_exit"
	browserRuntimeCancelled  = "cancelled"
)

// Start exactly one supervisor for the successfully launched scope. The
// monitor is bound to its original admission, not a replacement credential.
// The result is delivered only after the stop attempt completes. On a stop
// error the owner must retain the scope and retry cleanup, never relaunch.
func (s *browserRuntimeScope) beginSupervision(ctx context.Context) (<-chan browserRuntimeOutcome, error) {
	if s == nil || ctx == nil {
		return nil, errBrowserNode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.supervised || s.stopConfirmed || s.done == nil || s.monitor == nil ||
		s.runtime == nil || s.runtime.hold == nil || s.dir == nil || s.parent == nil {
		return nil, errBrowserNode
	}
	s.supervised = true
	monitor, done := s.monitor, s.done
	s.monitor = nil
	result := make(chan browserRuntimeOutcome, 1)
	go func() {
		defer close(result)
		reason := waitBrowserRuntimeTrigger(ctx, done, monitor)
		// A cancelled request must not cancel process-tree cleanup.
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		result <- browserRuntimeOutcome{Reason: reason, Err: s.stop(cleanup)}
	}()
	return result, nil
}

func waitBrowserRuntimeTrigger(ctx context.Context, done <-chan struct{}, monitor func(context.Context) error) string {
	probe, cancel := context.WithCancel(ctx)
	defer cancel()
	failed := make(chan struct{})
	go func() {
		defer close(failed)
		_ = monitor(probe)
	}()
	select {
	case <-ctx.Done():
		return browserRuntimeCancelled
	case <-done:
		return browserRuntimeLeaderExit
	case <-failed:
		if ctx.Err() != nil {
			return browserRuntimeCancelled
		}
		return browserRuntimeClaimLost
	}
}

// Managed synthetic desktop entry point. The caller retains ownership of the
// scope on any error, including failure to launch or start supervision.
func (s *browserRuntimeScope) startManagedDesktopPreview(ctx context.Context, in browserProfileRequest, token string, check browserProfileChecker, identities *browserRuntimeMap, runtimeRoot string, diagnostics io.Writer) (<-chan browserRuntimeOutcome, error) {
	if err := s.startDesktopPreview(ctx, in, token, check, identities, runtimeRoot, diagnostics); err != nil {
		return nil, err
	}
	return s.beginSupervision(ctx)
}
