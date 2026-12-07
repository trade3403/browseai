BEGIN;
-- This dedicated trusted service role is not a node or an end-user role.
-- It may read the current reference only for an authenticated live claim.
GRANT USAGE ON SCHEMA browseai TO browseai_browser_record_reader;
CREATE FUNCTION browseai.read_browser_profile_record(p_node uuid,p_generation bigint,p_digest bytea,p_reservation uuid,p_fence bigint)
RETURNS TABLE(tenant_id uuid,profile_id uuid,generation bigint,record_id text,record_digest bytea)
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF session_user<>'browseai_browser_record_reader' OR p_digest IS NULL OR octet_length(p_digest)<>32
      OR p_generation IS NULL OR p_generation<=0 OR p_fence IS NULL OR p_fence<=0 THEN RETURN; END IF;
    RETURN QUERY
    SELECT r.tenant_id,c.profile_id,h.generation,h.record_id,h.record_digest
    FROM browseai.browser_profile_claims c
    JOIN browseai.browser_reservations r ON r.id=c.reservation_id
    JOIN browseai.browser_profiles p ON p.id=c.profile_id AND p.tenant_id=r.tenant_id AND p.user_id=r.user_id
    JOIN browseai.browser_nodes n ON n.id=r.node_id AND n.generation=r.generation
    JOIN browseai.browser_reservation_audit a ON a.reservation_id=r.id
    JOIN browseai.auth_sessions s ON s.id=a.session_id AND s.tenant_id=r.tenant_id AND s.user_id=r.user_id
    JOIN browseai.tenants t ON t.id=r.tenant_id
    JOIN browseai.users u ON u.id=r.user_id
    JOIN browseai.memberships m ON m.tenant_id=r.tenant_id AND m.user_id=r.user_id
    LEFT JOIN browseai.browser_profile_record_heads h ON h.profile_id=c.profile_id
    WHERE r.id=p_reservation AND c.fence=p_fence AND r.released_at IS NULL
      AND n.id=p_node AND n.generation=p_generation AND n.credential_digest=p_digest
      AND n.revoked_at IS NULL AND NOT n.draining
      AND n.received_at>clock_timestamp()-interval '30 seconds' AND n.received_at<=clock_timestamp()
      AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND t.enabled AND u.enabled;
END $$;
REVOKE ALL ON FUNCTION browseai.read_browser_profile_record(uuid,bigint,bytea,uuid,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.read_browser_profile_record(uuid,bigint,bytea,uuid,bigint) TO browseai_browser_record_reader;
COMMIT;
