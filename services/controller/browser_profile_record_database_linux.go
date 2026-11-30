package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"math"
)

const browserRecordReadSignature = "browseai.read_browser_profile_record(uuid,bigint,bytea,uuid,bigint)"
const browserRecordWriteSignature = "browseai.publish_browser_profile_record(uuid,bigint,bytea,uuid,bigint,uuid,uuid,bigint,text,bytea)"

func browserRecordRoleReady(ctx context.Context, db *sql.DB, writer bool) error {
	if db == nil {
		return errBrowserNode
	}
	role, signature := "browseai_browser_record_reader", browserRecordReadSignature
	if writer {
		role, signature = "browseai_browser_record_writer", browserRecordWriteSignature
	}
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT current_user::text=$1 AND session_user=current_user
AND NOT r.rolsuper AND NOT r.rolbypassrls AND NOT r.rolcreaterole AND NOT r.rolcreatedb AND NOT r.rolreplication
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_auth_members WHERE member=r.oid)
AND has_schema_privilege(current_user,'browseai','USAGE')
AND NOT has_schema_privilege(current_user,'browseai','CREATE')
AND has_function_privilege(current_user,$2,'EXECUTE')
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
WHERE n.nspname='browseai' AND p.oid<>$2::regprocedure AND has_function_privilege(current_user,p.oid,'EXECUTE'))
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='browseai' AND c.relkind IN ('r','p','v','m','f')
AND (has_table_privilege(current_user,c.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
OR has_any_column_privilege(current_user,c.oid,'SELECT,INSERT,UPDATE,REFERENCES')))
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='browseai' AND c.relkind='S' AND has_sequence_privilege(current_user,c.oid,'USAGE,SELECT,UPDATE'))
FROM pg_catalog.pg_roles r WHERE r.rolname=current_user`, role, signature).Scan(&ok)
	if err != nil || !ok {
		return errBrowserNode
	}
	return nil
}

// Read a reference from the independent database authority. An authorized
// empty profile is distinct from an unauthorized request.
func readBrowserRecordHead(ctx context.Context, db *sql.DB, in browserProfileRequest, token string) (browserProfileRecordRef, error) {
	var ref browserProfileRecordRef
	digest, err := browserCredentialDigest(token)
	if err != nil || !validBrowserProfileRequest(in) || browserRecordRoleReady(ctx, db, false) != nil {
		return ref, errBrowserNode
	}
	var generation sql.NullInt64
	var id sql.NullString
	var sum []byte
	err = db.QueryRowContext(ctx, "SELECT tenant_id,profile_id,generation,record_id,record_digest FROM browseai.read_browser_profile_record($1,$2,$3,$4,$5)", in.ID, in.Generation, digest[:], in.Reservation, in.Fence).Scan(&ref.Grant.Tenant, &ref.Grant.Profile, &generation, &id, &sum)
	if err != nil || !validBrowserProfileGrant(ref.Grant) {
		return browserProfileRecordRef{}, errBrowserNode
	}
	if !generation.Valid && !id.Valid && sum == nil {
		return ref, nil
	}
	if !generation.Valid || generation.Int64 <= 0 || !id.Valid || len(sum) != 32 || !validBrowserRecordID(id.String) {
		return browserProfileRecordRef{}, errBrowserNode
	}
	ref.Generation, ref.ID = uint64(generation.Int64), id.String
	copy(ref.Digest[:], sum)
	if ref.Digest == ([32]byte{}) {
		return browserProfileRecordRef{}, errBrowserNode
	}
	return ref, nil
}

func validBrowserRecordID(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == 16 && hex.EncodeToString(raw) == id
}

// Publish only after authenticating the exact staged ciphertext. On any
// ambiguous database error retain the staged file for reconciliation.
func publishVerifiedBrowserRecord(ctx context.Context, db *sql.DB, root string, key []byte, in browserProfileRequest, token string, expected uint64, ref browserProfileRecordRef) error {
	digest, err := browserCredentialDigest(token)
	if err != nil || !validBrowserProfileRequest(in) || expected >= math.MaxInt64 ||
		ref.Generation != expected+1 || browserRecordRoleReady(ctx, db, true) != nil {
		return errBrowserNode
	}
	plain, err := openBrowserProfileVersion(root, key, ref.Grant, expected+1, ref)
	if err != nil {
		return errBrowserNode
	}
	clear(plain)
	var accepted bool
	err = db.QueryRowContext(ctx, "SELECT browseai.publish_browser_profile_record($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)", in.ID, in.Generation, digest[:], in.Reservation, in.Fence, ref.Grant.Tenant, ref.Grant.Profile, int64(expected), ref.ID, ref.Digest[:]).Scan(&accepted)
	if err != nil || !accepted {
		return errBrowserNode
	}
	return nil
}
