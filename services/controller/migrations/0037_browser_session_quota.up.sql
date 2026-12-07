BEGIN;
CREATE TABLE browseai.browser_tenant_limits (
    tenant_id uuid PRIMARY KEY REFERENCES browseai.tenants(id),
    max_profiles integer NOT NULL CHECK(max_profiles BETWEEN 0 AND 256)
);
CREATE TABLE browseai.browser_reservation_audit (
    reservation_id uuid PRIMARY KEY REFERENCES browseai.browser_reservations(id),
    session_id uuid NOT NULL REFERENCES browseai.auth_sessions(id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE browseai.browser_tenant_limits ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_tenant_limits FORCE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_reservation_audit ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_reservation_audit FORCE ROW LEVEL SECURITY;
REVOKE ALL ON browseai.browser_tenant_limits,browseai.browser_reservation_audit FROM PUBLIC;
-- Only the session-bound wrapper may create new holds.
REVOKE EXECUTE ON FUNCTION browseai.reserve_browser_slot(uuid,uuid,uuid,uuid,bigint) FROM browseai_browser_allocator;
CREATE FUNCTION browseai.reserve_authorized_browser_slot(p_digest bytea,p_id uuid,p_tenant uuid,p_node uuid,p_generation bigint)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE actor uuid; sid uuid; deadline timestamptz; quota integer; held bigint;
BEGIN
    IF session_user<>'browseai_browser_allocator' OR p_digest IS NULL OR octet_length(p_digest)<>32 THEN RETURN false; END IF;
    SELECT s.user_id INTO actor FROM browseai.auth_sessions s
      WHERE s.token_digest=p_digest AND s.tenant_id=p_tenant;
    IF NOT FOUND THEN RETURN false; END IF;
    -- Tenant row serializes quota checks across different nodes.
    PERFORM 1 FROM browseai.tenants WHERE id=p_tenant AND enabled FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.users WHERE id=actor AND enabled FOR SHARE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.memberships WHERE tenant_id=p_tenant AND user_id=actor FOR SHARE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT s.id,s.expires_at INTO sid,deadline FROM browseai.auth_sessions s
      WHERE s.token_digest=p_digest AND s.tenant_id=p_tenant AND s.user_id=actor
        AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() FOR SHARE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT max_profiles INTO quota FROM browseai.browser_tenant_limits WHERE tenant_id=p_tenant FOR SHARE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT count(*) INTO held FROM browseai.browser_reservations WHERE tenant_id=p_tenant;
    IF held>=quota THEN RETURN false; END IF;
    BEGIN
        IF NOT browseai.reserve_browser_slot(p_id,p_tenant,actor,p_node,p_generation) THEN RETURN false; END IF;
        INSERT INTO browseai.browser_reservation_audit(reservation_id,session_id) VALUES(p_id,sid);
        IF deadline<=clock_timestamp() THEN RAISE EXCEPTION 'session expired' USING ERRCODE='PBA04'; END IF;
        RETURN true;
    EXCEPTION WHEN SQLSTATE 'PBA04' THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.reserve_authorized_browser_slot(bytea,uuid,uuid,uuid,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.reserve_authorized_browser_slot(bytea,uuid,uuid,uuid,bigint) TO browseai_browser_allocator;
COMMIT;
