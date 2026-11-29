package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBrowserReservationCapacity(t *testing.T) {
	if os.Getenv("BROWSEAI_TEST_OWNER_DSN") == "" {
		t.Skip("requires PostgreSQL integration fixture")
	}
	open := func(key string) *sql.DB {
		t.Helper()
		if os.Getenv(key) == "" {
			t.Fatal("missing integration role", key)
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
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	node := id(8200)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO browseai.browser_nodes(id,generation,credential_digest,capacity,occupied,received_at) VALUES($1,1,decode(repeat('ab',32),'hex'),2,1,clock_timestamp())", node)
	for i := 0; i < 8; i++ {
		tenant, user := id(8210+i), id(8220+i)
		exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'browser fixture')", tenant)
		exec("INSERT INTO browseai.users(id,login,password_hash) VALUES($1,$2,'fixture')", user, fmt.Sprintf("browser-capacity-%d@example.invalid", i))
		exec("INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES($1,$2,'user')", tenant, user)
		exec("INSERT INTO browseai.browser_tenant_limits(tenant_id,max_profiles) VALUES($1,1)", tenant)
		digest := sha256.Sum256([]byte(user))
		exec("INSERT INTO browseai.auth_sessions(id,tenant_id,user_id,token_digest,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 hour')", id(8250+i), tenant, user, digest[:])
	}
	reserve := func(i int, tenant, user string) (bool, error) {
		var ok bool
		digest := sha256.Sum256([]byte(user))
		err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_authorized_browser_slot($1,$2,$3,$4,1)", digest[:], id(8230+i), tenant, node).Scan(&ok)
		return ok, err
	}
	if ok, err := reserve(0, id(8210), id(8220)); err != nil || ok {
		t.Fatal("draining node admitted reservation", ok, err)
	}
	var ok bool
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.set_browser_node_drain($1,1,false)", node).Scan(&ok); err != nil || !ok {
		t.Fatal("node admission failed", ok, err)
	}
	if ok, err := reserve(0, id(8210), id(8221)); err != nil || ok {
		t.Fatal("cross-tenant membership admitted", ok, err)
	}
	type result struct {
		ok  bool
		err error
	}
	results := make(chan result, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ok, err := reserve(i, id(8210+i), id(8220+i))
			results <- result{ok, err}
		}(i)
	}
	wg.Wait()
	close(results)
	wins := 0
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatal("node overbooked or unused", wins)
	}
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_browser_slot($1,$2,$3,$4,1)", id(8241), id(8210), id(8220), node).Scan(&ok); err == nil {
		t.Fatal("legacy unbound reservation accessible")
	}
	var count int
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_reservation_audit a JOIN browseai.browser_reservations r ON r.id=a.reservation_id WHERE r.node_id=$1", node).Scan(&count); err != nil || count != 1 {
		t.Fatal("reservation audit missing", count, err)
	}
	if err := allocator.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_reservations").Scan(&count); err == nil {
		t.Fatal("allocator can read reservation table")
	}
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_reservations WHERE node_id=$1", node).Scan(&count); err != nil || count != 1 {
		t.Fatal("durable reservation mismatch", count, err)
	}
	exec("UPDATE browseai.browser_nodes SET generation=2,received_at=clock_timestamp(),draining=false WHERE id=$1", node)
	digest := sha256.Sum256([]byte(id(8220)))
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_authorized_browser_slot($1,$2,$3,$4,2)", digest[:], id(8240), id(8210), node).Scan(&ok); err != nil || ok {
		t.Fatal("rotation released existing capacity hold", ok, err)
	}
}

func TestBrowserQuotaAcrossNodes(t *testing.T) {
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
	quota := open("BROWSEAI_TEST_BROWSER_QUOTA_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if browserQuotaReady(ctx, quota) != nil || browserQuotaReady(ctx, allocator) == nil || browserQuotaReady(ctx, owner) == nil || browserQuotaReady(ctx, nil) == nil {
		t.Fatal("quota role validation mismatch")
	}
	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	tenant := id(8300)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'quota fixture')", tenant)
	for i := 0; i < 4; i++ {
		user := id(8310 + i)
		exec("INSERT INTO browseai.users(id,login,password_hash) VALUES($1,$2,'fixture')", user, fmt.Sprintf("browser-quota-%d@example.invalid", i))
		exec("INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES($1,$2,'user')", tenant, user)
		digest := sha256.Sum256([]byte(user))
		exec("INSERT INTO browseai.auth_sessions(id,tenant_id,user_id,token_digest,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 hour')", id(8320+i), tenant, user, digest[:])
		exec("INSERT INTO browseai.browser_nodes(id,generation,credential_digest,capacity,received_at,draining) VALUES($1,1,$2,4,clock_timestamp(),false)", id(8330+i), digest[:])
	}
	reserve := func(i int) (bool, error) {
		var ok bool
		digest := sha256.Sum256([]byte(id(8310 + i)))
		err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_authorized_browser_slot($1,$2,$3,$4,1)", digest[:], id(8340+i), tenant, id(8330+i)).Scan(&ok)
		return ok, err
	}
	if ok, err := reserve(0); err != nil || ok {
		t.Fatal("missing quota admitted", ok, err)
	}
	setQuota := func(limit, operation int, want bool) {
		t.Helper()
		args := []string{"set", tenant, strconv.Itoa(limit), id(operation)}
		err := browserQuotaCommand(ctx, quota, args, strings.NewReader("APPROVE "+strings.Join(args, " ")))
		if (err == nil) != want {
			t.Fatal("quota operation mismatch", err)
		}
	}
	setQuota(1, 8350, true)
	setQuota(4, 8350, false)
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", id(8323))
	if ok, err := reserve(3); err != nil || ok {
		t.Fatal("revoked session admitted", ok, err)
	}
	type outcome struct {
		ok  bool
		err error
	}
	results := make(chan outcome, 3)
	for i := 0; i < 3; i++ {
		go func(i int) {
			ok, err := reserve(i)
			results <- outcome{ok, err}
		}(i)
	}
	wins := 0
	for i := 0; i < 3; i++ {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatal("cross-node quota exceeded", wins)
	}
	setQuota(0, 8351, true)
	var count int
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_reservations WHERE tenant_id=$1", tenant).Scan(&count); err != nil || count != 1 {
		t.Fatal("quota reduction removed durable hold", count, err)
	}
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_quota_audit WHERE tenant_id=$1", tenant).Scan(&count); err != nil || count != 2 {
		t.Fatal("quota audit mismatch", count, err)
	}
	var ok bool
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.set_browser_tenant_quota($1,4,$2)", tenant, id(8352)).Scan(&ok); err == nil {
		t.Fatal("allocator can change quota")
	}
	if err := quota.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_tenant_limits").Scan(&count); err == nil {
		t.Fatal("quota operator can read table")
	}
}
