BEGIN;
DROP FUNCTION browseai.set_browser_tenant_quota(uuid,integer,uuid);
DROP TABLE browseai.browser_quota_audit;
REVOKE USAGE ON SCHEMA browseai FROM browseai_browser_quota_operator;
COMMIT;
