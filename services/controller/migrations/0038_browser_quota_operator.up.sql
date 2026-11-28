BEGIN;
GRANT USAGE ON SCHEMA browseai TO browseai_browser_quota_operator;
CREATE TABLE browseai.browser_quota_audit (
    operation_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES browseai.tenants(id),
    previous_limit integer CHECK(previous_limit BETWEEN 0 AND 256),
    new_limit integer NOT NULL CHECK(new_limit BETWEEN 0 AND 256),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE browseai.browser_quota_audit ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_quota_audit FORCE ROW LEVEL SECURITY;
REVOKE ALL ON browseai.browser_quota_audit FROM PUBLIC;
CREATE FUNCTION browseai.set_browser_tenant_quota(p_tenant uuid,p_limit integer,p_operation uuid)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE old_limit integer;
BEGIN
    IF session_user<>'browseai_browser_quota_operator' OR p_tenant IS NULL OR p_operation IS NULL
      OR p_limit IS NULL OR p_limit NOT BETWEEN 0 AND 256 THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.tenants WHERE id=p_tenant FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT max_profiles INTO old_limit FROM browseai.browser_tenant_limits WHERE tenant_id=p_tenant;
    BEGIN
        INSERT INTO browseai.browser_quota_audit(operation_id,tenant_id,previous_limit,new_limit)
          VALUES(p_operation,p_tenant,old_limit,p_limit);
        INSERT INTO browseai.browser_tenant_limits(tenant_id,max_profiles) VALUES(p_tenant,p_limit)
          ON CONFLICT(tenant_id) DO UPDATE SET max_profiles=excluded.max_profiles;
        RETURN true;
    EXCEPTION WHEN unique_violation THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.set_browser_tenant_quota(uuid,integer,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.set_browser_tenant_quota(uuid,integer,uuid) TO browseai_browser_quota_operator;
COMMIT;
