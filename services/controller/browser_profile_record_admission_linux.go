package main

import (
	"context"
	"database/sql"
)

// Acquire the same exclusive control lock used by runtime preparation.
// Recovery is read-only; unresolved candidates block admission. The caller
// owns the returned hold and must retain it until all runtime users stop.
// All trusted publishers must cooperate with this same lock.
func acquireRecoveredBrowserProfile(ctx context.Context, reader *sql.DB, controlRoot, journalRoot, recordRoot string, journalKey, recordKey []byte, in browserProfileRequest, token string, limit int) (*browserProfileHold, error) {
	hold, _, err := acquireRecoveredBrowserProfileHead(ctx, reader, controlRoot, journalRoot, recordRoot, journalKey, recordKey, in, token, limit)
	return hold, err
}

// Return the exact authenticated version held under the exclusive lock.
func acquireRecoveredBrowserProfileHead(ctx context.Context, reader *sql.DB, controlRoot, journalRoot, recordRoot string, journalKey, recordKey []byte, in browserProfileRequest, token string, limit int) (*browserProfileHold, browserProfileRecordRef, error) {
	var initial browserProfileRecordRef
	check := func(ctx context.Context, request browserProfileRequest, credential string) (browserProfileGrant, error) {
		head, err := readBrowserRecordHead(ctx, reader, request, credential)
		if err != nil {
			return browserProfileGrant{}, errBrowserNode
		}
		if initial.Grant == (browserProfileGrant{}) {
			initial = head
		} else if head != initial {
			return browserProfileGrant{}, errBrowserNode
		}
		return head.Grant, nil
	}
	hold, err := acquireAuthorizedBrowserProfile(ctx, controlRoot, in, token, check)
	if err != nil {
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	ready := false
	defer func() {
		if !ready {
			_ = hold.close()
		}
	}()
	report, err := inspectBrowserRecordRecovery(ctx, reader, journalRoot, recordRoot, journalKey, recordKey, in, token, limit)
	if err != nil {
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	for _, item := range report {
		if item.Resolution != browserRecordCurrent {
			return nil, browserProfileRecordRef{}, errBrowserNode
		}
	}
	if initial.Generation != 0 {
		plain, err := openBrowserProfileVersion(recordRoot, recordKey, initial.Grant, initial.Generation, initial)
		if err != nil {
			return nil, browserProfileRecordRef{}, errBrowserNode
		}
		clear(plain)
	}
	if _, err := check(ctx, in, token); err != nil || ctx.Err() != nil {
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	ready = true
	return hold, initial, nil
}

// Join recovery admission and runtime directory preparation under one control
// lock. No process is launched and no plaintext is materialized here.
func acquireRecoveredBrowserRuntime(ctx context.Context, reader *sql.DB, controlRoot, runtimeRoot, journalRoot, recordRoot string, journalKey, recordKey []byte, in browserProfileRequest, token string, limit int, identities *browserRuntimeMap) (*authorizedBrowserRuntime, browserProfileRecordRef, error) {
	hold, head, err := acquireRecoveredBrowserProfileHead(ctx, reader, controlRoot, journalRoot, recordRoot, journalKey, recordKey, in, token, limit)
	if err != nil {
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	dir, err := openBrowserRuntimeDir(runtimeRoot, head.Grant, identities)
	if err != nil {
		_ = hold.close()
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	runtime := &authorizedBrowserRuntime{hold: hold, dir: dir, grant: head.Grant}
	final, err := readBrowserRecordHead(ctx, reader, in, token)
	if err != nil || final != head || ctx.Err() != nil {
		_ = runtime.close()
		return nil, browserProfileRecordRef{}, errBrowserNode
	}
	return runtime, head, nil
}
