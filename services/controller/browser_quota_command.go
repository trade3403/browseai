package main

import (
	"context"
	"database/sql"
	"io"
	"strconv"
	"strings"
)

func browserQuotaCommand(ctx context.Context, db *sql.DB, args []string, input io.Reader) error {
	if len(args) != 4 || args[0] != "set" || input == nil ||
		!resourceUUID.MatchString(args[1]) || !resourceUUID.MatchString(args[3]) {
		return errBrowserNode
	}
	limit, err := strconv.Atoi(args[2])
	if err != nil || limit < 0 || limit > 256 || strconv.Itoa(limit) != args[2] {
		return errBrowserNode
	}
	raw, err := io.ReadAll(io.LimitReader(input, 1025))
	if err != nil || len(raw) > 1024 || strings.TrimSuffix(string(raw), "\n") != "APPROVE "+strings.Join(args, " ") {
		return errBrowserNode
	}
	if browserQuotaReady(ctx, db) != nil {
		return errBrowserNode
	}
	var ok bool
	if err := db.QueryRowContext(ctx, "SELECT browseai.set_browser_tenant_quota($1,$2,$3)", args[1], limit, args[3]).Scan(&ok); err != nil || !ok {
		return errBrowserNode
	}
	return nil
}
