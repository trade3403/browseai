package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// Enumerate a bounded operator-only journal. A malformed published intent
// blocks discovery rather than silently dropping a possible transaction.
// Pending files are not published intents and require separate reconciliation.
func discoverBrowserRecordIntents(root string, key []byte, limit int) ([]browserRecordIntent, error) {
	if len(key) != 32 || limit < 1 || limit > 4096 {
		return nil, errBrowserNode
	}
	fd, err := openPrivateProfileRoot(root)
	if err != nil {
		return nil, errBrowserNode
	}
	f := os.NewFile(uintptr(fd), "intent-directory")
	defer f.Close()
	if !browserRuntimeNoACL(fd) {
		return nil, errBrowserNode
	}
	names, err := f.Readdirnames(limit + 1)
	if (err != nil && err != io.EOF) || len(names) > limit {
		return nil, errBrowserNode
	}
	sort.Strings(names)
	out := make([]browserRecordIntent, 0)
	for _, name := range names {
		if !strings.HasPrefix(name, "intent-") {
			continue
		}
		v, err := loadBrowserRecordIntent(root, strings.TrimPrefix(name, "intent-"), key)
		if err != nil {
			return nil, errBrowserNode
		}
		out = append(out, v)
	}
	return out, nil
}

// Require a durable intent before attempting the database CAS. An existing
// journal must match exactly. Never regenerate a candidate after an ambiguous
// database response. The caller retains both journal and ciphertext.
func publishJournaledBrowserRecord(ctx context.Context, reader, writer *sql.DB, journalRoot, recordRoot string, journalKey, recordKey []byte, in browserProfileRequest, token string, v browserRecordIntent) (browserRecordResolution, error) {
	if len(journalKey) != 32 || len(recordKey) != 32 || bytes.Equal(journalKey, recordKey) || !validBrowserRecordIntent(v) {
		return browserRecordUnknown, errBrowserNode
	}
	resolution, err := reconcileBrowserRecord(ctx, reader, recordRoot, recordKey, in, token, v.Previous, v.Candidate)
	if err != nil {
		return browserRecordUnknown, errBrowserNode
	}
	if resolution != browserRecordRetryable {
		return resolution, nil
	}
	if err := saveBrowserRecordIntent(journalRoot, journalKey, v); err != nil {
		existing, loadErr := loadBrowserRecordIntent(journalRoot, v.Candidate.ID, journalKey)
		if loadErr != nil || existing != v {
			return browserRecordUnknown, errBrowserNode
		}
	}
	// Re-sync the directory even for an existing intent whose earlier
	// publication may have returned an uncertain durability result.
	fd, err := openPrivateProfileRoot(journalRoot)
	if err != nil {
		return browserRecordUnknown, errBrowserNode
	}
	syncErr := unix.Fsync(fd)
	unix.Close(fd)
	if syncErr != nil {
		return browserRecordUnknown, errBrowserNode
	}
	if err := publishVerifiedBrowserRecord(ctx, writer, recordRoot, recordKey, in, token, v.Previous.Generation, v.Candidate); err != nil {
		return browserRecordUnknown, errBrowserNode
	}
	return reconcileBrowserRecord(ctx, reader, recordRoot, recordKey, in, token, v.Previous, v.Candidate)
}
