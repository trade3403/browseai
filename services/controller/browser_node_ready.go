package main

import (
	"context"
	"database/sql"
)

func browserNodeReady(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errBrowserNode
	}
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT current_user='browseai_browser_node' AND session_user=current_user
AND NOT r.rolsuper AND NOT r.rolbypassrls AND NOT r.rolcreaterole AND NOT r.rolcreatedb AND NOT r.rolreplication
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_auth_members WHERE member=r.oid)
AND has_function_privilege(current_user,'browseai.record_browser_heartbeat(uuid,bigint,bytea,bigint,integer,integer)','EXECUTE')
AND has_function_privilege(current_user,'browseai.check_browser_profile_claim(uuid,bigint,bytea,uuid,bigint)','EXECUTE')
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
WHERE n.nspname='browseai' AND p.oid NOT IN ('browseai.record_browser_heartbeat(uuid,bigint,bytea,bigint,integer,integer)'::regprocedure,'browseai.check_browser_profile_claim(uuid,bigint,bytea,uuid,bigint)'::regprocedure)
AND has_function_privilege(current_user,p.oid,'EXECUTE'))
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='browseai' AND c.relkind IN ('r','p','v','m','f')
AND (has_table_privilege(current_user,c.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
OR has_any_column_privilege(current_user,c.oid,'SELECT,INSERT,UPDATE,REFERENCES')))
FROM pg_catalog.pg_roles r WHERE r.rolname=current_user`).Scan(&ok)
	if err != nil || !ok {
		return errBrowserNode
	}
	return nil
}
