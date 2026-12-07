package main

import (
	"context"
	"database/sql"
)

// The caller must establish offline UID isolation before invoking this
// preparation step. Keep the exclusive hold on every post-admission error:
// a restored directory may exist even when publication is ambiguous.
// A nonnil runtime with an error is quarantine ownership, not launch permission.
func prepareRestoredBrowserRuntime(ctx context.Context, reader *sql.DB, controlRoot, runtimeRoot, journalRoot, recordRoot string, journalKey, recordKey []byte, in browserProfileRequest, token string, limit int, identities *browserRuntimeMap) (*authorizedBrowserRuntime, browserProfileRecordRef, error) {
	if ctx == nil || ctx.Err() != nil || reader == nil || identities == nil {
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	runtime, head, err := acquireRecoveredBrowserRuntime(ctx, reader, controlRoot, runtimeRoot, journalRoot, recordRoot, journalKey, recordKey, in, token, limit, identities)
	if err != nil {
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	check := func(ctx context.Context) (browserProfileRecordRef, error) {
		return readBrowserRecordHead(ctx, reader, in, token)
	}
	if err := restoreVerifiedBrowserHead(ctx, runtime, identities, recordRoot, recordKey, head, check); err != nil {
		return runtime, head, errBrowserNode
	}
	return runtime, head, nil
}

// Restore exactly the independently selected ciphertext, under the existing
// hold. An empty database head is not a restorable snapshot. Recheck both
// before and after mutation; a failed final check never authorizes launch.
func restoreVerifiedBrowserHead(ctx context.Context, runtime *authorizedBrowserRuntime, identities *browserRuntimeMap, root string, key []byte, head browserProfileRecordRef, check func(context.Context) (browserProfileRecordRef, error)) error {
	if ctx == nil || ctx.Err() != nil || runtime == nil || runtime.hold == nil ||
		runtime.dir == nil || check == nil || head.Grant != runtime.grant || head.Generation == 0 {
		return errBrowserNode
	}
	current, err := check(ctx)
	if err != nil || current != head || ctx.Err() != nil {
		return errBrowserNode
	}
	raw, err := openBrowserProfileVersion(root, key, runtime.grant, head.Generation, head)
	if err != nil {
		return errBrowserNode
	}
	defer clear(raw)
	if err := restoreBrowserSnapshot(ctx, runtime, identities, raw); err != nil {
		return errBrowserNode
	}
	current, err = check(ctx)
	if err != nil || current != head || ctx.Err() != nil {
		return errBrowserNode
	}
	return nil
}
