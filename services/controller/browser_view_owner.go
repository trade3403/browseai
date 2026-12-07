package main

import (
	"context"
	"database/sql"
)

// The auth pool may check only the current owner of an exact runtime claim.
// No platform administrator bypass, arbitrary backend address or implicit
// manual-control approval is provided by this read-only policy.
func newBrowserOwnerAuthorizer(db *sql.DB) browserViewAuthorizer {
	return browserOwnerAuthorizer(func(ctx context.Context, p principal, target browserViewTarget) (bool, error) {
		if db == nil {
			return false, errBrowserNode
		}
		var allowed bool
		err := db.QueryRowContext(ctx, "SELECT browseai.authorize_browser_owner($1,$2,$3,$4,$5,$6,$7)", p.userID, target.Grant.Tenant, target.Grant.Profile, target.Claim.ID, target.Claim.Generation, target.Claim.Reservation, target.Claim.Fence).Scan(&allowed)
		return allowed, err
	})
}

type browserOwnerCheck func(context.Context, principal, browserViewTarget) (bool, error)

func browserOwnerAuthorizer(check browserOwnerCheck) browserViewAuthorizer {
	return func(ctx context.Context, p principal, target browserViewTarget, control bool) error {
		if ctx == nil || ctx.Err() != nil || check == nil || control ||
			!validSessionPrincipal(p) || !resourceUUID.MatchString(p.userID) ||
			p.tenantID != target.Grant.Tenant || !validBrowserProfileGrant(target.Grant) ||
			!validBrowserProfileRequest(target.Claim) {
			return errBrowserNode
		}
		allowed, err := check(ctx, p, target)
		if err != nil || !allowed || ctx.Err() != nil {
			return errBrowserNode
		}
		return nil
	}
}
