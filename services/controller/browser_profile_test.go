package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"os"
	"testing"
	"time"
)

func TestBrowserProfileExclusiveClaim(t *testing.T) {
	if os.Getenv("BROWSEAI_TEST_OWNER_DSN") == "" {
		t.Skip("requires PostgreSQL integration fixture")
	}
	open := func(key string) *sql.DB {
		t.Helper()
		if os.Getenv(key) == "" {
			t.Fatal("missing database role", key)
		}
		db, err := sql.Open("postgres", os.Getenv(key))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	owner := open("BROWSEAI_TEST_OWNER_DSN")
	allocator := open("BROWSEAI_TEST_BROWSER_ALLOCATOR_DSN")
	profile := open("BROWSEAI_TEST_BROWSER_PROFILE_DSN")
	reconciler := open("BROWSEAI_TEST_BROWSER_RECONCILER_DSN")
	nodeDB := open("BROWSEAI_TEST_BROWSER_NODE_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const tenant = "00000000-0000-4000-8000-000000008500"
	const user = "00000000-0000-4000-8000-000000008501"
	const node = "00000000-0000-4000-8000-000000008502"
	const session = "00000000-0000-4000-8000-000000008503"
	const reservation = "00000000-0000-4000-8000-000000008504"
	const profileID = "00000000-0000-4000-8000-000000008505"
	const operation = "00000000-0000-4000-8000-000000008506"
	digest := sha256.Sum256([]byte("synthetic profile session"))
	wrong := sha256.Sum256([]byte("synthetic wrong profile session"))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'profile fixture')", tenant)
	exec("INSERT INTO browseai.users(id,login,password_hash) VALUES($1,'browser-profile@example.invalid','fixture')", user)
	exec("INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES($1,$2,'user')", tenant, user)
	exec("INSERT INTO browseai.auth_sessions(id,tenant_id,user_id,token_digest,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 hour')", session, tenant, user, digest[:])
	exec("INSERT INTO browseai.browser_tenant_limits(tenant_id,max_profiles) VALUES($1,1)", tenant)
	exec("INSERT INTO browseai.browser_nodes(id,generation,credential_digest,capacity,received_at,draining) VALUES($1,1,$2,1,clock_timestamp(),false)", node, wrong[:])
	var ok bool
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_authorized_browser_slot($1,$2,$3,$4,1)", digest[:], reservation, tenant, node).Scan(&ok); err != nil || !ok {
		t.Fatal("reservation rejected", ok, err)
	}
	var fence sql.NullInt64
	if err := profile.QueryRowContext(ctx, "SELECT browseai.claim_browser_profile($1,$2,$3)", wrong[:], reservation, profileID).Scan(&fence); err != nil || fence.Valid {
		t.Fatal("wrong session accepted", err)
	}
	type result struct {
		fence sql.NullInt64
		err   error
	}
	results := make(chan result, 8)
	for i := 0; i < 8; i++ {
		go func() {
			var f sql.NullInt64
			err := profile.QueryRowContext(ctx, "SELECT browseai.claim_browser_profile($1,$2,$3)", digest[:], reservation, profileID).Scan(&f)
			results <- result{f, err}
		}()
	}
	wins := 0
	for i := 0; i < 8; i++ {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.fence.Valid {
			if r.fence.Int64 <= 0 {
				t.Fatal("invalid fence")
			}
			wins++
			fence = r.fence
		}
	}
	if wins != 1 {
		t.Fatal("exclusive claim mismatch", wins)
	}
	check := func(generation, value int64, credential []byte, want bool) {
		t.Helper()
		var gotTenant, gotProfile string
		err := nodeDB.QueryRowContext(ctx, "SELECT tenant_id,profile_id FROM browseai.check_browser_profile_claim($1,$2,$3,$4,$5)", node, generation, credential, reservation, value).Scan(&gotTenant, &gotProfile)
		if want {
			if err != nil || gotTenant != tenant || gotProfile != profileID {
				t.Fatal("claim check rejected", err)
			}
		} else if err != sql.ErrNoRows {
			t.Fatal("claim check did not reject", err)
		}
	}
	check(1, fence.Int64, wrong[:], true)
	check(2, fence.Int64, wrong[:], false)
	check(1, fence.Int64+1, wrong[:], false)
	check(1, fence.Int64, digest[:], false)
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
	check(1, fence.Int64, wrong[:], false)
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	exec("UPDATE browseai.browser_nodes SET draining=true WHERE id=$1", node)
	check(1, fence.Int64, wrong[:], false)
	if err := reconciler.QueryRowContext(ctx, "SELECT browseai.release_unstarted_browser_slot($1,$2,1,$3,$4)", reservation, node, operation, wrong[:]).Scan(&ok); err != nil || ok {
		t.Fatal("claimed reservation released", ok, err)
	}
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.claim_browser_profile($1,$2,$3)", digest[:], reservation, profileID).Scan(&fence); err == nil {
		t.Fatal("allocator can claim profile")
	}
	var count int
	if err := profile.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_profiles").Scan(&count); err == nil {
		t.Fatal("profile role can read table")
	}
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_profile_claims WHERE profile_id=$1", profileID).Scan(&count); err != nil || count != 1 {
		t.Fatal("profile claim missing", count, err)
	}
}
