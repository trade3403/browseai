BEGIN;
-- Keep historical reservation IDs and audit records; only live holds count.
ALTER TABLE browseai.browser_reservations ADD COLUMN released_at timestamptz;
ALTER TABLE browseai.browser_reservations DROP CONSTRAINT browser_reservations_tenant_id_user_id_key;
CREATE UNIQUE INDEX browser_reservations_live_user_idx ON browseai.browser_reservations(tenant_id,user_id) WHERE released_at IS NULL;
CREATE TABLE browseai.browser_release_audit (
    operation_id uuid PRIMARY KEY,
    reservation_id uuid NOT NULL UNIQUE REFERENCES browseai.browser_reservations(id),
    node_id uuid NOT NULL REFERENCES browseai.browser_nodes(id),
    generation bigint NOT NULL CHECK(generation>0),
    evidence_digest bytea NOT NULL CHECK(octet_length(evidence_digest)=32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE browseai.browser_release_audit ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_release_audit FORCE ROW LEVEL SECURITY;
REVOKE ALL ON browseai.browser_release_audit FROM PUBLIC;
GRANT USAGE ON SCHEMA browseai TO browseai_browser_reconciler;
CREATE OR REPLACE FUNCTION browseai.reserve_browser_slot(p_id uuid,p_tenant uuid,p_user uuid,p_node uuid,p_generation bigint)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE n browseai.browser_nodes%ROWTYPE; held bigint;
BEGIN
    IF session_user<>'browseai_browser_allocator' OR p_id IS NULL OR p_tenant IS NULL OR p_user IS NULL THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.tenants t JOIN browseai.memberships m ON m.tenant_id=t.id
      JOIN browseai.users u ON u.id=m.user_id
      WHERE t.id=p_tenant AND u.id=p_user AND t.enabled AND u.enabled FOR SHARE OF t,m,u;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT * INTO n FROM browseai.browser_nodes WHERE id=p_node AND generation=p_generation FOR UPDATE;
    IF NOT FOUND OR n.draining OR n.revoked_at IS NOT NULL OR n.received_at IS NULL
      OR n.received_at<=clock_timestamp()-interval '30 seconds' OR n.received_at>clock_timestamp() THEN RETURN false; END IF;
    SELECT count(*) INTO held FROM browseai.browser_reservations WHERE node_id=p_node AND released_at IS NULL;
    -- Conservative accounting: reported occupied plus all durable holds.
    IF held+n.occupied>=n.capacity THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.browser_reservations(id,tenant_id,user_id,node_id,generation)
          VALUES(p_id,p_tenant,p_user,p_node,p_generation);
        RETURN true;
    EXCEPTION WHEN unique_violation THEN RETURN false;
    END;
END $$;
CREATE OR REPLACE FUNCTION browseai.reserve_authorized_browser_slot(p_digest bytea,p_id uuid,p_tenant uuid,p_node uuid,p_generation bigint)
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
    SELECT count(*) INTO held FROM browseai.browser_reservations WHERE tenant_id=p_tenant AND released_at IS NULL;
    IF held>=quota THEN RETURN false; END IF;
    BEGIN
        IF NOT browseai.reserve_browser_slot(p_id,p_tenant,actor,p_node,p_generation) THEN RETURN false; END IF;
        INSERT INTO browseai.browser_reservation_audit(reservation_id,session_id) VALUES(p_id,sid);
        IF deadline<=clock_timestamp() THEN RAISE EXCEPTION 'session expired' USING ERRCODE='PBA04'; END IF;
        RETURN true;
    EXCEPTION WHEN SQLSTATE 'PBA04' THEN RETURN false;
    END;
END $$;

-- Operator attestation only for the pre-launch reservation model.
-- Drain and zero occupancy are necessary, not proof of process termination.
-- Future launch support must replace this with verified stop/fencing evidence.
CREATE FUNCTION browseai.release_unstarted_browser_slot(p_id uuid,p_node uuid,p_generation bigint,p_operation uuid,p_evidence bytea)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE tenant uuid; r browseai.browser_reservations%ROWTYPE; n browseai.browser_nodes%ROWTYPE;
BEGIN
    IF session_user<>'browseai_browser_reconciler' OR p_operation IS NULL OR p_evidence IS NULL
      OR octet_length(p_evidence)<>32 THEN RETURN false; END IF;
    SELECT tenant_id INTO tenant FROM browseai.browser_reservations WHERE id=p_id;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.tenants WHERE id=tenant FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT * INTO n FROM browseai.browser_nodes WHERE id=p_node AND generation=p_generation FOR UPDATE;
    IF NOT FOUND OR NOT n.draining OR n.revoked_at IS NOT NULL OR n.occupied<>0
      OR n.received_at IS NULL OR n.received_at<=clock_timestamp()-interval '30 seconds'
      OR n.received_at>clock_timestamp() THEN RETURN false; END IF;
    SELECT * INTO r FROM browseai.browser_reservations WHERE id=p_id AND node_id=p_node
      AND generation=p_generation AND released_at IS NULL FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.browser_release_audit(operation_id,reservation_id,node_id,generation,evidence_digest)
          VALUES(p_operation,p_id,p_node,p_generation,p_evidence);
        UPDATE browseai.browser_reservations SET released_at=clock_timestamp() WHERE id=p_id;
        RETURN true;
    EXCEPTION WHEN unique_violation THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.release_unstarted_browser_slot(uuid,uuid,bigint,uuid,bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.release_unstarted_browser_slot(uuid,uuid,bigint,uuid,bytea) TO browseai_browser_reconciler;
COMMIT;
