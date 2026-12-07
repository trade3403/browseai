package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBrowserReleaseReconciliation(t *testing.T) {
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
	reconciler := open("BROWSEAI_TEST_BROWSER_RECONCILER_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if browserReconcilerReady(ctx, reconciler) != nil || browserReconcilerReady(ctx, allocator) == nil || browserReconcilerReady(ctx, owner) == nil || browserReconcilerReady(ctx, nil) == nil {
		t.Fatal("reconciler role validation mismatch")
	}
	const tenant = "00000000-0000-4000-8000-000000008400"
	const user = "00000000-0000-4000-8000-000000008401"
	const node = "00000000-0000-4000-8000-000000008402"
	const session = "00000000-0000-4000-8000-000000008403"
	const first = "00000000-0000-4000-8000-000000008404"
	const second = "00000000-0000-4000-8000-000000008405"
	const op1 = "00000000-0000-4000-8000-000000008406"
	const op2 = "00000000-0000-4000-8000-000000008407"
	digest := sha256.Sum256([]byte("synthetic release session"))
	evidence := sha256.Sum256([]byte("synthetic unstarted inspection"))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'release fixture')", tenant)
	exec("INSERT INTO browseai.users(id,login,password_hash) VALUES($1,'browser-release@example.invalid','fixture')", user)
	exec("INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES($1,$2,'user')", tenant, user)
	exec("INSERT INTO browseai.auth_sessions(id,tenant_id,user_id,token_digest,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 hour')", session, tenant, user, digest[:])
	exec("INSERT INTO browseai.browser_tenant_limits(tenant_id,max_profiles) VALUES($1,1)", tenant)
	exec("INSERT INTO browseai.browser_nodes(id,generation,credential_digest,capacity,received_at,draining) VALUES($1,1,$2,1,clock_timestamp(),false)", node, evidence[:])
	reserve := func(id string, want bool) {
		t.Helper()
		var ok bool
		err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_authorized_browser_slot($1,$2,$3,$4,1)", digest[:], id, tenant, node).Scan(&ok)
		if err != nil || ok != want {
			t.Fatal("reservation mismatch", ok, err)
		}
	}
	release := func(id, operation string, generation int, want bool) {
		t.Helper()
		args := []string{"unstarted", id, node, strconv.Itoa(generation), operation, hex.EncodeToString(evidence[:])}
		err := browserReleaseCommand(ctx, reconciler, args, strings.NewReader("APPROVE "+strings.Join(args, " ")))
		if (err == nil) != want {
			t.Fatal("release mismatch", err)
		}
	}
	reserve(first, true)
	release(first, op1, 1, false)
	exec("UPDATE browseai.browser_nodes SET draining=true,received_at=clock_timestamp()-interval '31 seconds' WHERE id=$1", node)
	release(first, op1, 1, false)
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp(),occupied=1 WHERE id=$1", node)
	release(first, op1, 1, false)
	exec("UPDATE browseai.browser_nodes SET occupied=0 WHERE id=$1", node)
	release(first, op1, 2, false)
	// Concurrent direct database calls distinguish an expected rejection
	// from a database transport error; precisely one release may commit.
	type outcome struct {
		ok  bool
		err error
	}
	results := make(chan outcome, 8)
	for i := 0; i < 8; i++ {
		go func() {
			var ok bool
			err := reconciler.QueryRowContext(ctx, "SELECT browseai.release_unstarted_browser_slot($1,$2,1,$3,$4)", first, node, op1, evidence[:]).Scan(&ok)
			results <- outcome{ok, err}
		}()
	}
	wins := 0
	for i := 0; i < 8; i++ {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatal("concurrent release mismatch", wins)
	}
	release(first, op2, 1, false)
	exec("UPDATE browseai.browser_nodes SET draining=false,received_at=clock_timestamp() WHERE id=$1", node)
	reserve(first, false)
	reserve(second, true)
	exec("UPDATE browseai.browser_nodes SET draining=true WHERE id=$1", node)
	release(second, op1, 1, false)
	var ok bool
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.release_unstarted_browser_slot($1,$2,1,$3,$4)", second, node, op2, evidence[:]).Scan(&ok); err == nil {
		t.Fatal("allocator can release")
	}
	var count int
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_reservations WHERE tenant_id=$1 AND released_at IS NULL", tenant).Scan(&count); err != nil || count != 1 {
		t.Fatal("live hold mismatch", count, err)
	}
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_release_audit WHERE node_id=$1", node).Scan(&count); err != nil || count != 1 {
		t.Fatal("release audit mismatch", count, err)
	}
	release(second, op2, 1, true)
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_reservations WHERE tenant_id=$1 AND released_at IS NULL", tenant).Scan(&count); err != nil || count != 0 {
		t.Fatal("CLI release did not clear live hold", count, err)
	}
}
