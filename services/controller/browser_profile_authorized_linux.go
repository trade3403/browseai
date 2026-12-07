package main

import "context"

// Check before touching disk and again while holding the exclusive lock.
// This is not a launch ticket: a successful check can become stale immediately.
func acquireAuthorizedBrowserProfile(ctx context.Context, root string, in browserProfileRequest, token string, check browserProfileChecker) (*browserProfileHold, error) {
	if check == nil || !validBrowserProfileRequest(in) || ctx.Err() != nil {
		return nil, errBrowserNode
	}
	if _, err := browserCredentialDigest(token); err != nil {
		return nil, errBrowserNode
	}
	first, err := check(ctx, in, token)
	if err != nil || !validBrowserProfileGrant(first) || ctx.Err() != nil {
		return nil, errBrowserNode
	}
	hold, err := acquireBrowserProfile(root, first.Tenant, first.Profile)
	if err != nil {
		return nil, errBrowserNode
	}
	second, err := check(ctx, in, token)
	if err != nil || second != first || ctx.Err() != nil {
		_ = hold.close()
		return nil, errBrowserNode
	}
	return hold, nil
}
