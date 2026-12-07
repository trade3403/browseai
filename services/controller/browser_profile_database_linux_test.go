package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestBrowserProfileDatabaseTLSHold(t *testing.T) {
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
	auth := open("BROWSEAI_TEST_AUTH_DSN")
	allocator := open("BROWSEAI_TEST_BROWSER_ALLOCATOR_DSN")
	profile := open("BROWSEAI_TEST_BROWSER_PROFILE_DSN")
	nodeDB := open("BROWSEAI_TEST_BROWSER_NODE_DSN")
	reader := open("BROWSEAI_TEST_BROWSER_RECORD_READER_DSN")
	writer := open("BROWSEAI_TEST_BROWSER_RECORD_WRITER_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	const tenant = "00000000-0000-4000-8000-000000008720"
	const user = "00000000-0000-4000-8000-000000008721"
	const node = "00000000-0000-4000-8000-000000008722"
	const session = "00000000-0000-4000-8000-000000008723"
	const reservation = "00000000-0000-4000-8000-000000008724"
	const profileID = "00000000-0000-4000-8000-000000008725"
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	nodeDigest, err := browserCredentialDigest(token)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("synthetic profile database TLS session"))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'profile TLS fixture')", tenant)
	exec("INSERT INTO browseai.users(id,login,password_hash) VALUES($1,'browser-profile-tls@example.invalid','fixture')", user)
	exec("INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES($1,$2,'user')", tenant, user)
	exec("INSERT INTO browseai.auth_sessions(id,tenant_id,user_id,token_digest,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 hour')", session, tenant, user, digest[:])
	exec("INSERT INTO browseai.browser_tenant_limits(tenant_id,max_profiles) VALUES($1,1)", tenant)
	exec("INSERT INTO browseai.browser_nodes(id,generation,credential_digest,capacity,received_at,draining) VALUES($1,1,$2,1,clock_timestamp(),false)", node, nodeDigest[:])
	var ok bool
	if err := allocator.QueryRowContext(ctx, "SELECT browseai.reserve_authorized_browser_slot($1,$2,$3,$4,1)", digest[:], reservation, tenant, node).Scan(&ok); err != nil || !ok {
		t.Fatal("reservation rejected", err)
	}
	var fence int64
	if err := profile.QueryRowContext(ctx, "SELECT browseai.claim_browser_profile($1,$2,$3)", digest[:], reservation, profileID).Scan(&fence); err != nil || fence <= 0 {
		t.Fatal("claim rejected", err)
	}

	// Exercise the real auth role and exact reservation binding before
	// the record fixture mutates the claim and its original session.
	viewTarget := browserViewTarget{
		Claim: browserProfileRequest{ID: node, Generation: 1, Reservation: reservation, Fence: fence},
		Grant: browserProfileGrant{Tenant: tenant, Profile: profileID},
	}
	actor := principal{tenantID: tenant, userID: user, role: roleUser}
	authorize := newBrowserOwnerAuthorizer(auth)
	if authorize(ctx, actor, viewTarget, false) != nil {
		t.Fatal("database owner authorization rejected")
	}
	wrongView := viewTarget
	wrongView.Claim.Fence++
	if authorize(ctx, actor, wrongView, false) == nil || authorize(ctx, actor, viewTarget, true) == nil {
		t.Fatal("database policy accepted wrong fence or input")
	}
	if newBrowserOwnerAuthorizer(nodeDB)(ctx, actor, viewTarget, false) == nil {
		t.Fatal("node database role reached view authorization")
	}
	const otherUser = "00000000-0000-4000-8000-000000008726"
	exec("INSERT INTO browseai.users(id,login,password_hash) VALUES($1,'browser-view-other@example.invalid','fixture')", otherUser)
	exec("INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES($1,$2,'user')", tenant, otherUser)
	viewSessions := sessionService{store: sqlSessionStore{auth}}
	ownerToken, err := viewSessions.issueVerified(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	otherActor := principal{tenantID: tenant, userID: otherUser, role: roleUser}
	otherToken, err := viewSessions.issueVerified(ctx, otherActor)
	if err != nil {
		t.Fatal(err)
	}
	var registry browserRuntimeRegistry
	entry, err := registry.register(viewTarget, viewSessions.store, authorize)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newRegisteredBrowserViewHandler(ctx, "https://example.test", &registry, entry, func(context.Context, browserViewTarget) (net.Conn, error) {
		t.Error("non-upgraded request reached backend")
		return nil, errBrowserNode
	})
	if err != nil {
		t.Fatal(err)
	}
	requestView := func(token string) int {
		r := httptest.NewRequest(http.MethodGet, "https://example.test"+browserViewWSPath, nil)
		r.TLS.Version = 0x0304
		r.Header.Set("Origin", "https://example.test")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if requestView(otherToken) != http.StatusForbidden {
		t.Fatal("same-tenant nonowner reached websocket upgrade")
	}
	// Prove positive admission through an actual TLS WebSocket using the
	// database-backed login session, with a synthetic private RFB peer.
	var liveHandler http.Handler
	returned := make(chan struct{}, 1)
	peerDone := make(chan error, 1)
	viewServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		liveHandler.ServeHTTP(w, r)
		returned <- struct{}{}
	}))
	viewOrigin := "https://" + viewServer.Listener.Addr().String()
	liveHandler, err = newRegisteredBrowserViewHandler(ctx, viewOrigin, &registry, entry, func(_ context.Context, got browserViewTarget) (net.Conn, error) {
		if got != viewTarget {
			return nil, errBrowserNode
		}
		back, peer := net.Pipe()
		_ = peer.SetDeadline(time.Now().Add(8 * time.Second))
		go func() {
			defer peer.Close()
			if browserRFBFixtureExchange(peer, []byte(browserRFBVersion), []byte(browserRFBVersion)) != nil ||
				browserRFBFixtureExchange(peer, []byte{1, 1}, []byte{1}) != nil ||
				browserRFBFixtureExchange(peer, []byte{0, 0, 0, 0}, []byte{1}) != nil ||
				browserRFBWrite(peer, browserRFBFixtureInit()) != nil {
				peerDone <- errBrowserNode
				return
			}
			var extra [1]byte
			n, err := peer.Read(extra[:])
			if n != 0 || err != io.EOF {
				peerDone <- errBrowserNode
				return
			}
			peerDone <- nil
		}()
		return back, nil
	})
	if err != nil {
		viewServer.Close()
		t.Fatal(err)
	}
	viewServer.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	viewServer.StartTLS()
	defer viewServer.Close()
	headers := make(http.Header)
	headers.Set("Origin", viewOrigin)
	headers.Set("Cookie", sessionCookie+"="+ownerToken)
	ws, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(viewServer.URL, "https")+browserViewWSPath, &websocket.DialOptions{
		HTTPClient: viewServer.Client(), HTTPHeader: headers, Subprotocols: []string{"binary"},
	})
	if err != nil {
		t.Fatal("database session websocket admission failed", err)
	}
	defer ws.CloseNow()
	client := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	_ = client.SetDeadline(time.Now().Add(8 * time.Second))
	if browserRFBFixtureExchange(client, nil, []byte(browserRFBVersion)) != nil ||
		browserRFBFixtureExchange(client, []byte(browserRFBVersion), []byte{1, 1}) != nil ||
		browserRFBFixtureExchange(client, []byte{1}, []byte{0, 0, 0, 0}) != nil ||
		browserRFBFixtureExchange(client, []byte{1}, browserRFBFixtureInit()) != nil {
		t.Fatal("database-backed RFB handshake failed")
	}
	view, err := entry.gate.open(ctx, ownerToken)
	if err != nil {
		t.Fatal("database-backed viewer denied", err)
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
	if requestView(ownerToken) != http.StatusForbidden || entry.gate.validate(ctx, view, false) == nil {
		t.Fatal("revoked launch session retained view authorization")
	}
	var extra [1]byte
	if n, err := client.Read(extra[:]); n != 0 || err == nil {
		t.Fatal("revoked launch session retained live websocket")
	}
	select {
	case err := <-peerDone:
		if err != nil {
			t.Fatal("private peer did not drain", err)
		}
	case <-ctx.Done():
		t.Fatal("private peer drain timed out")
	}
	select {
	case <-returned:
	case <-ctx.Done():
		t.Fatal("websocket handler drain timed out")
	}
	t.Log("BROWSER_DATABASE_OWNER_TLS_REVOCATION_PASS")
	if entry.gate.finishDrained(view) != nil {
		t.Fatal("revoked viewer did not drain")
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	if registry.stop(entry) != nil || registry.finishStopped(entry) != nil {
		t.Fatal("view registry cleanup failed")
	}
	if viewSessions.logout(ctx, ownerToken) != nil || viewSessions.logout(ctx, otherToken) != nil {
		t.Fatal("view session cleanup failed")
	}

	// Owner-only version publication is deliberately not a runtime endpoint.
	firstDigest := sha256.Sum256([]byte("synthetic first ciphertext"))
	secondDigest := sha256.Sum256([]byte("synthetic second ciphertext"))
	const firstID = "00000000000000000000000000000001"
	const secondID = "00000000000000000000000000000002"
	const publish = "SELECT browseai.advance_browser_profile_record($1,$2,$3,$4,$5)"
	advance := func(expected int64, record string, sum [32]byte, want bool) {
		t.Helper()
		var accepted bool
		if err := owner.QueryRowContext(ctx, publish, tenant, profileID, expected, record, sum[:]).Scan(&accepted); err != nil || accepted != want {
			t.Fatalf("record CAS: accepted=%v want=%v err=%v", accepted, want, err)
		}
	}
	advance(0, firstID, firstDigest, true)
	advance(0, secondID, secondDigest, false)
	advance(1, firstID, firstDigest, false)
	advance(1, secondID, secondDigest, true)
	advance(1, firstID, firstDigest, false)
	var generation int64
	var recordID string
	if err := owner.QueryRowContext(ctx, "SELECT generation,record_id FROM browseai.browser_profile_record_heads WHERE profile_id=$1", profileID).Scan(&generation, &recordID); err != nil || generation != 2 || recordID != secondID {
		t.Fatal("incorrect durable record head", err)
	}
	for _, db := range []*sql.DB{allocator, profile, nodeDB} {
		var accepted bool
		if err := db.QueryRowContext(ctx, publish, tenant, profileID, 2, firstID, firstDigest[:]).Scan(&accepted); err == nil {
			t.Fatal("runtime role reached owner-only publication")
		}
	}

	// A previously committed ID or digest cannot be republished even at
	// the correct current generation.
	advance(2, firstID, firstDigest, false)
	advance(2, "00000000000000000000000000000003", firstDigest, false)
	advance(2, firstID, sha256.Sum256([]byte("different ciphertext")), false)
	thirdDigest := sha256.Sum256([]byte("synthetic third ciphertext"))
	const thirdID = "00000000000000000000000000000003"
	tx, err := owner.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var accepted bool
	if err := tx.QueryRowContext(ctx, publish, tenant, profileID, 2, thirdID, thirdDigest[:]).Scan(&accepted); err != nil || !accepted {
		t.Fatal("transactional publication rejected", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	advance(2, thirdID, thirdDigest, true)
	type result struct {
		ok  bool
		err error
	}
	results := make(chan result, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			id := fmt.Sprintf("%032x", 100+i)
			sum := sha256.Sum256([]byte(id))
			var ok bool
			err := owner.QueryRowContext(ctx, publish, tenant, profileID, 3, id, sum[:]).Scan(&ok)
			results <- result{ok: ok, err: err}
		}(i)
	}
	winners := 0
	for i := 0; i < 8; i++ {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.ok {
			winners++
		}
	}
	var count int
	if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM browseai.browser_profile_record_history WHERE profile_id=$1", profileID).Scan(&count); err != nil || count != 4 || winners != 1 {
		t.Fatalf("history count=%d winners=%d err=%v", count, winners, err)
	}
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)

	const readHead = "SELECT tenant_id,profile_id,generation,record_id,record_digest FROM browseai.read_browser_profile_record($1,$2,$3,$4,$5)"
	var gotTenant, gotProfile, gotID string
	var gotGeneration int64
	var gotDigest []byte
	read := func(f int64) error {
		return reader.QueryRowContext(ctx, readHead, node, 1, nodeDigest[:], reservation, f).Scan(&gotTenant, &gotProfile, &gotGeneration, &gotID, &gotDigest)
	}
	if err := read(fence); err != nil || gotTenant != tenant || gotProfile != profileID || gotGeneration != 4 || len(gotDigest) != 32 {
		t.Fatal("scoped record head rejected", err)
	}
	if err := read(fence + 1); err != sql.ErrNoRows {
		t.Fatal("wrong fence accepted", err)
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
	if err := read(fence); err != sql.ErrNoRows {
		t.Fatal("revoked session accepted", err)
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	if _, err := reader.ExecContext(ctx, "SELECT * FROM browseai.browser_profile_record_heads"); err == nil {
		t.Fatal("reader has direct table access")
	}
	if _, err := reader.ExecContext(ctx, publish, tenant, profileID, 4, firstID, firstDigest[:]); err == nil {
		t.Fatal("reader has owner publication access")
	}
	if _, err := nodeDB.ExecContext(ctx, readHead, node, 1, nodeDigest[:], reservation, fence); err == nil {
		t.Fatal("node role has record reader access")
	}

	const scopedPublish = "SELECT browseai.publish_browser_profile_record($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)"
	fifthDigest := sha256.Sum256([]byte("synthetic fifth ciphertext"))
	const fifthID = "00000000000000000000000000000005"
	publishScoped := func(f, expected int64, target string, want bool) {
		t.Helper()
		var ok bool
		if err := writer.QueryRowContext(ctx, scopedPublish, node, 1, nodeDigest[:], reservation, f, tenant, target, expected, fifthID, fifthDigest[:]).Scan(&ok); err != nil || ok != want {
			t.Fatalf("scoped publish accepted=%v want=%v err=%v", ok, want, err)
		}
	}
	publishScoped(fence+1, 4, profileID, false)
	publishScoped(fence, 4, tenant, false)
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
	publishScoped(fence, 4, profileID, false)
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	publishScoped(fence, 4, profileID, true)
	publishScoped(fence, 4, profileID, false)
	if err := read(fence); err != nil || gotGeneration != 5 || gotID != fifthID {
		t.Fatal("published head not visible", err)
	}
	if _, err := writer.ExecContext(ctx, publish, tenant, profileID, 5, firstID, firstDigest[:]); err == nil {
		t.Fatal("writer reached owner-only primitive")
	}
	if _, err := writer.ExecContext(ctx, "SELECT * FROM browseai.browser_profile_record_history"); err == nil {
		t.Fatal("writer has direct table access")
	}
	for _, db := range []*sql.DB{reader, nodeDB, allocator, profile} {
		if _, err := db.ExecContext(ctx, scopedPublish, node, 1, nodeDigest[:], reservation, fence, tenant, profileID, 5, firstID, firstDigest[:]); err == nil {
			t.Fatal("untrusted role reached writer")
		}
	}
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)

	if err := browserRecordRoleReady(ctx, reader, false); err != nil {
		t.Fatal("reader readiness", err)
	}
	if err := browserRecordRoleReady(ctx, writer, true); err != nil {
		t.Fatal("writer readiness", err)
	}
	if browserRecordRoleReady(ctx, owner, true) == nil || browserRecordRoleReady(ctx, reader, true) == nil || browserRecordRoleReady(ctx, writer, false) == nil {
		t.Fatal("incorrect database role accepted")
	}
	recordRequest := browserProfileRequest{ID: node, Generation: 1, Reservation: reservation, Fence: fence}
	head, err := readBrowserRecordHead(ctx, reader, recordRequest, token)
	if err != nil || head.Generation != 5 || head.ID != fifthID {
		t.Fatal("trusted reference read failed", err)
	}
	recordRoot := t.TempDir()
	if err := os.Chmod(recordRoot, 0700); err != nil {
		t.Fatal(err)
	}
	key := sha256.Sum256([]byte("synthetic record key fixture"))
	staged, err := stageBrowserProfileVersion(recordRoot, key[:], head.Grant, head.Generation, []byte("synthetic record"))
	if err != nil {
		t.Fatal(err)
	}
	bad := staged
	bad.Digest[0] ^= 1
	if publishVerifiedBrowserRecord(ctx, writer, recordRoot, key[:], recordRequest, token, 5, bad) == nil {
		t.Fatal("bad ciphertext reference published")
	}
	if err := publishVerifiedBrowserRecord(ctx, writer, recordRoot, key[:], recordRequest, token, 5, staged); err != nil {
		t.Fatal("verified publication failed", err)
	}
	current, err := readBrowserRecordHead(ctx, reader, recordRequest, token)
	if err != nil || current != staged {
		t.Fatal("new head not visible", err)
	}
	if publishVerifiedBrowserRecord(ctx, writer, recordRoot, key[:], recordRequest, token, 5, staged) == nil {
		t.Fatal("stale publication accepted")
	}
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)

	// Reconciliation never deletes files or advances the head. An ambiguous
	// result can only be retried with the original candidate and CAS.
	resolution, err := reconcileBrowserRecord(ctx, reader, recordRoot, key[:], recordRequest, token, head, staged)
	if err != nil || resolution != browserRecordCurrent {
		t.Fatal("committed candidate not reconciled", err)
	}
	next, err := stageBrowserProfileVersion(recordRoot, key[:], current.Grant, current.Generation, []byte("next synthetic record"))
	if err != nil {
		t.Fatal(err)
	}
	resolution, err = reconcileBrowserRecord(ctx, reader, recordRoot, key[:], recordRequest, token, current, next)
	if err != nil || resolution != browserRecordRetryable {
		t.Fatal("unpublished candidate not retryable", err)
	}
	competing, err := stageBrowserProfileVersion(recordRoot, key[:], current.Grant, current.Generation, []byte("competing synthetic record"))
	if err != nil {
		t.Fatal(err)
	}
	if err := publishVerifiedBrowserRecord(ctx, writer, recordRoot, key[:], recordRequest, token, current.Generation, competing); err != nil {
		t.Fatal(err)
	}
	resolution, err = reconcileBrowserRecord(ctx, reader, recordRoot, key[:], recordRequest, token, current, next)
	if err != nil || resolution != browserRecordConflict {
		t.Fatal("competing head not detected", err)
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
	resolution, err = reconcileBrowserRecord(ctx, reader, recordRoot, key[:], recordRequest, token, current, competing)
	if err == nil || resolution != browserRecordUnknown {
		t.Fatal("revoked reconciliation accepted")
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)

	latest, err := readBrowserRecordHead(ctx, reader, recordRequest, token)
	if err != nil {
		t.Fatal(err)
	}
	journalRoot := t.TempDir()
	if err := os.Chmod(journalRoot, 0700); err != nil {
		t.Fatal(err)
	}
	journalKey := sha256.Sum256([]byte("synthetic independent journal key"))
	candidate, err := stageBrowserProfileVersion(recordRoot, key[:], latest.Grant, latest.Generation, []byte("journaled fixture"))
	if err != nil {
		t.Fatal(err)
	}
	intent := browserRecordIntent{Previous: latest, Candidate: candidate}
	resolution, err = publishJournaledBrowserRecord(ctx, reader, writer, journalRoot, recordRoot, journalKey[:], key[:], recordRequest, token, intent)
	if err != nil || resolution != browserRecordCurrent {
		t.Fatal("journaled publication failed", err)
	}
	intents, err := discoverBrowserRecordIntents(journalRoot, journalKey[:], 8)
	if err != nil || len(intents) != 1 || intents[0] != intent {
		t.Fatal("durable publication intent missing", err)
	}
	resolution, err = recoverBrowserRecordIntent(ctx, reader, journalRoot, recordRoot, candidate.ID, journalKey[:], key[:], recordRequest, token)
	if err != nil || resolution != browserRecordCurrent {
		t.Fatal("journal recovery failed", err)
	}
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)

	// Inspect a durable committed intent and an unpublished candidate
	// without modifying either file or the database head.
	recoveryNext, err := stageBrowserProfileVersion(recordRoot, key[:], candidate.Grant, candidate.Generation, []byte("recovery inspection fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if err := saveBrowserRecordIntent(journalRoot, journalKey[:], browserRecordIntent{Previous: candidate, Candidate: recoveryNext}); err != nil {
		t.Fatal(err)
	}
	report, err := inspectBrowserRecordRecovery(ctx, reader, journalRoot, recordRoot, journalKey[:], key[:], recordRequest, token, 8)
	if err != nil || len(report) != 2 {
		t.Fatal("recovery report failed", err)
	}
	states := make(map[string]browserRecordResolution)
	for _, item := range report {
		states[item.ID] = item.Resolution
	}
	if states[candidate.ID] != browserRecordCurrent || states[recoveryNext.ID] != browserRecordRetryable {
		t.Fatal("incorrect recovery classifications")
	}
	unchanged, err := readBrowserRecordHead(ctx, reader, recordRequest, token)
	if err != nil || unchanged != candidate {
		t.Fatal("inspection modified record head", err)
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
	if report, err := inspectBrowserRecordRecovery(ctx, reader, journalRoot, recordRoot, journalKey[:], key[:], recordRequest, token, 8); err == nil || report != nil {
		t.Fatal("revoked recovery inspection accepted")
	}
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)

	// Recovery admission must retain the same lock as runtime preparation.
	recoveryControl := t.TempDir()
	if err := os.Chmod(recoveryControl, 0700); err != nil {
		t.Fatal(err)
	}
	if hold, err := acquireRecoveredBrowserProfile(ctx, reader, recoveryControl, journalRoot, recordRoot, journalKey[:], key[:], recordRequest, token, 8); err == nil {
		hold.close()
		t.Fatal("unresolved journal admitted")
	}
	cleanJournal := t.TempDir()
	if err := os.Chmod(cleanJournal, 0700); err != nil {
		t.Fatal(err)
	}
	recoveryHold, err := acquireRecoveredBrowserProfile(ctx, reader, recoveryControl, cleanJournal, recordRoot, journalKey[:], key[:], recordRequest, token, 8)
	if err != nil {
		t.Fatal("verified current head admission failed", err)
	}
	if duplicate, err := acquireBrowserProfile(recoveryControl, tenant, profileID); err == nil {
		duplicate.close()
		recoveryHold.close()
		t.Fatal("recovery did not retain exclusive lock")
	}
	if err := recoveryHold.close(); err != nil {
		t.Fatal(err)
	}
	// A failed runtime directory admission must not consume the recovery
	// lock, change the trusted head, or create an unapproved directory.
	if runtime, ref, err := acquireRecoveredBrowserRuntime(ctx, reader, recoveryControl, "", cleanJournal, recordRoot, journalKey[:], key[:], recordRequest, token, 8, nil); err == nil || runtime != nil || ref != (browserProfileRecordRef{}) {
		if runtime != nil {
			_ = runtime.close()
		}
		t.Fatal("unapproved runtime directory admitted")
	}
	afterFailure, err := readBrowserRecordHead(ctx, reader, recordRequest, token)
	if err != nil || afterFailure != candidate {
		t.Fatal("runtime failure changed trusted head", err)
	}
	recoveryHold, err = acquireRecoveredBrowserProfile(ctx, reader, recoveryControl, cleanJournal, recordRoot, journalKey[:], key[:], recordRequest, token, 8)
	if err != nil {
		t.Fatal("runtime failure retained exclusive lock", err)
	}
	if err := recoveryHold.close(); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp() WHERE id=$1", node)
	if err := browserNodeReady(ctx, nodeDB); err != nil {
		t.Fatal("node role not ready", err)
	}
	config, err := newBrowserNodeServer("127.0.0.1:8443", nodeDB)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(config.Handler)
	server.TLS = config.TLSConfig.Clone()
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	check, err := newBrowserProfileClient(server.URL, roots)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: node, Generation: 1, Reservation: reservation, Fence: fence}
	reject := func(request browserProfileRequest, credential string, checker browserProfileChecker) {
		t.Helper()
		if hold, err := acquireAuthorizedBrowserProfile(ctx, root, request, credential, checker); err == nil {
			hold.close()
			t.Fatal("unexpected hold")
		}
	}
	wrong := in
	wrong.Fence++
	reject(wrong, token, check)
	wrong = in
	wrong.Generation++
	reject(wrong, token, check)
	other, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	reject(in, other, check)
	if _, err := os.Stat(filepath.Join(root, tenant)); !os.IsNotExist(err) {
		t.Fatal("unauthorized request touched disk")
	}
	// Revoke the actual session after the first TLS check. The second
	// check must reject it and release the local exclusive hold.
	revoke := func(ctx context.Context, request browserProfileRequest, credential string) (browserProfileGrant, error) {
		grant, err := check(ctx, request, credential)
		if err == nil {
			exec("UPDATE browseai.auth_sessions SET revoked_at=clock_timestamp() WHERE id=$1", session)
		}
		return grant, err
	}
	reject(in, token, revoke)
	reject(in, token, check)
	exec("UPDATE browseai.auth_sessions SET revoked_at=NULL WHERE id=$1", session)
	hold, err := acquireAuthorizedBrowserProfile(ctx, root, in, token, check)
	if err != nil {
		t.Fatal("valid hold rejected", err)
	}
	defer func() {
		if hold.lock != nil {
			hold.close()
		}
	}()
	reject(in, token, check)
	if err := hold.close(); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp()-interval '31 seconds' WHERE id=$1", node)
	reject(in, token, check)
	exec("UPDATE browseai.browser_nodes SET received_at=clock_timestamp(),draining=true WHERE id=$1", node)
	reject(in, token, check)
	exec("UPDATE browseai.browser_nodes SET draining=false WHERE id=$1", node)
	again, err := acquireAuthorizedBrowserProfile(ctx, root, in, token, check)
	if err != nil {
		t.Fatal("hold not reusable", err)
	}
	if err := again.close(); err != nil {
		t.Fatal(err)
	}
}
