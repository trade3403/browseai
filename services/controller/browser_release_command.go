package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
)

// This operation is valid only for reservations that have never authorized
// a browser launch. The digest binds an operator inspection, not a stop proof.
func browserReleaseCommand(ctx context.Context, db *sql.DB, args []string, input io.Reader) error {
	if len(args) != 6 || args[0] != "unstarted" || input == nil ||
		!resourceUUID.MatchString(args[1]) || !resourceUUID.MatchString(args[2]) ||
		!resourceUUID.MatchString(args[4]) {
		return errBrowserNode
	}
	generation, err := strconv.ParseInt(args[3], 10, 64)
	if err != nil || generation <= 0 || strconv.FormatInt(generation, 10) != args[3] {
		return errBrowserNode
	}
	digest, err := hex.DecodeString(args[5])
	if err != nil || len(digest) != 32 || hex.EncodeToString(digest) != args[5] {
		return errBrowserNode
	}
	raw, err := io.ReadAll(io.LimitReader(input, 1025))
	if err != nil || len(raw) > 1024 || strings.TrimSuffix(string(raw), "\n") != "APPROVE "+strings.Join(args, " ") {
		return errBrowserNode
	}
	if browserReconcilerReady(ctx, db) != nil {
		return errBrowserNode
	}
	var ok bool
	if err := db.QueryRowContext(ctx, "SELECT browseai.release_unstarted_browser_slot($1,$2,$3,$4,$5)", args[1], args[2], generation, args[4], digest).Scan(&ok); err != nil || !ok {
		return errBrowserNode
	}
	return nil
}
