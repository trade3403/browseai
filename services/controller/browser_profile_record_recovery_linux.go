package main

import (
	"bytes"
	"context"
	"database/sql"
)

type browserRecordRecoveryItem struct {
	ID         string
	Resolution browserRecordResolution
}

// Inspect journal entries for one live claim. Run while publication is
// quiesced and the caller holds the exclusive profile lock. This is a
// read-only recovery report, never permission to delete or retry a record.
func inspectBrowserRecordRecovery(ctx context.Context, reader *sql.DB, journalRoot, recordRoot string, journalKey, recordKey []byte, in browserProfileRequest, token string, limit int) ([]browserRecordRecoveryItem, error) {
	if len(journalKey) != 32 || len(recordKey) != 32 || bytes.Equal(journalKey, recordKey) {
		return nil, errBrowserNode
	}
	head, err := readBrowserRecordHead(ctx, reader, in, token)
	if err != nil {
		return nil, errBrowserNode
	}
	intents, err := discoverBrowserRecordIntents(journalRoot, journalKey, limit)
	if err != nil {
		return nil, errBrowserNode
	}
	out := make([]browserRecordRecoveryItem, 0)
	for _, v := range intents {
		if ctx.Err() != nil {
			return nil, errBrowserNode
		}
		if v.Candidate.Grant != head.Grant {
			continue
		}
		resolution, err := reconcileBrowserRecord(ctx, reader, recordRoot, recordKey, in, token, v.Previous, v.Candidate)
		if err != nil {
			resolution = browserRecordUnknown
		}
		out = append(out, browserRecordRecoveryItem{ID: v.Candidate.ID, Resolution: resolution})
	}
	final, err := readBrowserRecordHead(ctx, reader, in, token)
	if err != nil || final != head || ctx.Err() != nil {
		return nil, errBrowserNode
	}
	return out, nil
}
