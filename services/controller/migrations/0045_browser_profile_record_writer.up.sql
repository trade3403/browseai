BEGIN;
-- The trusted writer must verify durable ciphertext before publication.
-- A node credential alone does not grant access to this separate role.
GRANT USAGE ON SCHEMA browseai TO browseai_browser_record_writer;
CREATE FUNCTION browseai.publish_browser_profile_record(p_node uuid,p_generation bigint,p_digest bytea,p_reservation uuid,p_fence bigint,p_tenant uuid,p_profile uuid,p_expected bigint,p_record text,p_record_digest bytea)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE r browseai.browser_reservations%ROWTYPE; deadline timestamptz;
BEGIN
    IF session_user<>'browseai_browser_record_writer' OR p_digest IS NULL OR octet_length(p_digest)<>32
      OR p_generation IS NULL OR p_generation<=0 OR p_fence IS NULL OR p_fence<=0
      OR p_tenant IS NULL OR p_profile IS NULL THEN RETURN false; END IF;
    SELECT * INTO r FROM browseai.browser_reservations WHERE id=p_reservation AND tenant_id=p_tenant;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.tenants WHERE id=r.tenant_id AND enabled FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.users WHERE id=r.user_id AND enabled FOR SHARE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.memberships WHERE tenant_id=r.tenant_id AND user_id=r.user_id FOR SHARE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT s.expires_at INTO deadline FROM browseai.auth_sessions s
      JOIN browseai.browser_reservation_audit a ON a.session_id=s.id
      WHERE a.reservation_id=p_reservation AND s.tenant_id=r.tenant_id AND s.user_id=r.user_id
        AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() FOR SHARE OF s;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.browser_nodes WHERE id=p_node AND generation=p_generation
      AND credential_digest=p_digest AND revoked_at IS NULL AND NOT draining
      AND received_at>clock_timestamp()-interval '30 seconds' AND received_at<=clock_timestamp() FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.browser_reservations WHERE id=p_reservation AND node_id=p_node
      AND generation=p_generation AND released_at IS NULL AND tenant_id=p_tenant AND user_id=r.user_id FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.browser_profile_claims c JOIN browseai.browser_profiles p ON p.id=c.profile_id
      WHERE c.reservation_id=p_reservation AND c.fence=p_fence AND p.id=p_profile
        AND p.tenant_id=p_tenant AND p.user_id=r.user_id FOR UPDATE OF c,p;
    IF NOT FOUND THEN RETURN false; END IF;
    BEGIN
        IF NOT browseai.advance_browser_profile_record(p_tenant,p_profile,p_expected,p_record,p_record_digest) THEN RETURN false; END IF;
        IF deadline<=clock_timestamp() OR NOT EXISTS(SELECT 1 FROM browseai.browser_nodes WHERE id=p_node
          AND received_at>clock_timestamp()-interval '30 seconds' AND received_at<=clock_timestamp()) THEN
            RAISE EXCEPTION 'claim expired' USING ERRCODE='PBA04';
        END IF;
        RETURN true;
    EXCEPTION WHEN SQLSTATE 'PBA04' THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.publish_browser_profile_record(uuid,bigint,bytea,uuid,bigint,uuid,uuid,bigint,text,bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.publish_browser_profile_record(uuid,bigint,bytea,uuid,bigint,uuid,uuid,bigint,text,bytea) TO browseai_browser_record_writer;
COMMIT;
