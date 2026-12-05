package main

import (
	"context"
	"database/sql"
	"math"
)

type browserRecordResolution uint8

const (
	browserRecordUnknown browserRecordResolution = iota
	browserRecordCurrent
	browserRecordRetryable
	browserRecordConflict
)

// Resolve a previously staged candidate against a fresh authorized head.
// Retryable means the old head is still current, not proof that an earlier
// in-flight transaction has finished. All retries must use the same CAS.
func reconcileBrowserRecord(ctx context.Context, reader *sql.DB, root string, key []byte, in browserProfileRequest, token string, previous, candidate browserProfileRecordRef) (browserRecordResolution, error) {
	if !validBrowserProfileGrant(previous.Grant) || previous.Grant != candidate.Grant ||
		previous.Generation >= math.MaxInt64 || candidate.Generation != previous.Generation+1 ||
		!validBrowserRecordID(candidate.ID) || candidate.Digest == ([32]byte{}) {
		return browserRecordUnknown, errBrowserNode
	}
	if previous.Generation == 0 {
		if previous.ID != "" || previous.Digest != ([32]byte{}) {
			return browserRecordUnknown, errBrowserNode
		}
	} else if !validBrowserRecordID(previous.ID) || previous.Digest == ([32]byte{}) {
		return browserRecordUnknown, errBrowserNode
	}
	head, err := readBrowserRecordHead(ctx, reader, in, token)
	if err != nil || head.Grant != candidate.Grant || head.Generation < previous.Generation {
		return browserRecordUnknown, errBrowserNode
	}
	if head != candidate && head != previous {
		return browserRecordConflict, nil
	}
	plain, err := openBrowserProfileVersion(root, key, candidate.Grant, candidate.Generation, candidate)
	if err != nil {
		return browserRecordUnknown, errBrowserNode
	}
	clear(plain)
	if head == candidate {
		return browserRecordCurrent, nil
	}
	return browserRecordRetryable, nil
}
