BEGIN;
-- Stable profile identity is scoped to one workspace member. No filesystem
-- paths, cookies or browser content are stored in the control database.
CREATE TABLE browseai.browser_profiles (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(tenant_id,user_id) REFERENCES browseai.memberships(tenant_id,user_id),
    UNIQUE(tenant_id,user_id),
    UNIQUE(id,tenant_id,user_id)
);
CREATE SEQUENCE browseai.browser_profile_fence AS bigint NO CYCLE;
CREATE TABLE browseai.browser_profile_claims (
    reservation_id uuid PRIMARY KEY REFERENCES browseai.browser_reservations(id),
    profile_id uuid NOT NULL REFERENCES browseai.browser_profiles(id),
    fence bigint NOT NULL UNIQUE CHECK(fence>0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(profile_id)
);
ALTER TABLE browseai.browser_profiles ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_profiles FORCE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_profile_claims ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_profile_claims FORCE ROW LEVEL SECURITY;
REVOKE ALL ON browseai.browser_profiles,browseai.browser_profile_claims,browseai.browser_profile_fence FROM PUBLIC;
GRANT USAGE ON SCHEMA browseai TO browseai_browser_profile_operator;
-- Claiming is a durable exclusive hold, not authorization to run Chrome.
CREATE FUNCTION browseai.claim_browser_profile(p_digest bytea,p_reservation uuid,p_profile uuid)
RETURNS bigint LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE r browseai.browser_reservations%ROWTYPE; n browseai.browser_nodes%ROWTYPE; sid uuid; deadline timestamptz; actual_profile uuid; f bigint;
BEGIN
    IF session_user<>'browseai_browser_profile_operator' OR p_digest IS NULL OR octet_length(p_digest)<>32
      OR p_reservation IS NULL OR p_profile IS NULL THEN RETURN NULL; END IF;
    SELECT * INTO r FROM browseai.browser_reservations WHERE id=p_reservation;
    IF NOT FOUND THEN RETURN NULL; END IF;
    PERFORM 1 FROM browseai.tenants WHERE id=r.tenant_id AND enabled FOR UPDATE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    PERFORM 1 FROM browseai.users WHERE id=r.user_id AND enabled FOR SHARE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    PERFORM 1 FROM browseai.memberships WHERE tenant_id=r.tenant_id AND user_id=r.user_id FOR SHARE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    SELECT s.id,s.expires_at INTO sid,deadline FROM browseai.auth_sessions s
      JOIN browseai.browser_reservation_audit a ON a.session_id=s.id
      WHERE a.reservation_id=p_reservation AND s.token_digest=p_digest AND s.tenant_id=r.tenant_id
        AND s.user_id=r.user_id AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() FOR SHARE OF s;
    IF NOT FOUND THEN RETURN NULL; END IF;
    SELECT * INTO n FROM browseai.browser_nodes WHERE id=r.node_id AND generation=r.generation FOR UPDATE;
    IF NOT FOUND OR n.draining OR n.revoked_at IS NOT NULL OR n.received_at IS NULL
      OR n.received_at<=clock_timestamp()-interval '30 seconds' OR n.received_at>clock_timestamp() THEN RETURN NULL; END IF;
    PERFORM 1 FROM browseai.browser_reservations WHERE id=p_reservation AND released_at IS NULL FOR UPDATE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    BEGIN
        INSERT INTO browseai.browser_profiles(id,tenant_id,user_id) VALUES(p_profile,r.tenant_id,r.user_id)
          ON CONFLICT(tenant_id,user_id) DO NOTHING;
        SELECT id INTO actual_profile FROM browseai.browser_profiles WHERE tenant_id=r.tenant_id AND user_id=r.user_id;
        IF actual_profile<>p_profile THEN RETURN NULL; END IF;
        f:=nextval('browseai.browser_profile_fence');
        INSERT INTO browseai.browser_profile_claims(reservation_id,profile_id,fence) VALUES(p_reservation,p_profile,f);
        IF deadline<=clock_timestamp() THEN RAISE EXCEPTION 'session expired' USING ERRCODE='PBA04'; END IF;
        RETURN f;
    EXCEPTION WHEN unique_violation OR SQLSTATE 'PBA04' THEN RETURN NULL;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.claim_browser_profile(bytea,uuid,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.claim_browser_profile(bytea,uuid,uuid) TO browseai_browser_profile_operator;
CREATE OR REPLACE FUNCTION browseai.release_unstarted_browser_slot(p_id uuid,p_node uuid,p_generation bigint,p_operation uuid,p_evidence bytea)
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
    IF NOT FOUND OR EXISTS(SELECT 1 FROM browseai.browser_profile_claims WHERE reservation_id=p_id) THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.browser_release_audit(operation_id,reservation_id,node_id,generation,evidence_digest)
          VALUES(p_operation,p_id,p_node,p_generation,p_evidence);
        UPDATE browseai.browser_reservations SET released_at=clock_timestamp() WHERE id=p_id;
        RETURN true;
    EXCEPTION WHEN unique_violation THEN RETURN false;
    END;
END $$;
COMMIT;
