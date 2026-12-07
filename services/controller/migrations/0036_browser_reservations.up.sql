BEGIN;
-- Reservations are durable holds, not permission to launch a browser.
-- Expiry or node rotation never automatically releases a profile hold.
CREATE TABLE browseai.browser_reservations (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    user_id uuid NOT NULL,
    node_id uuid NOT NULL REFERENCES browseai.browser_nodes(id),
    generation bigint NOT NULL CHECK(generation>0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(tenant_id,user_id) REFERENCES browseai.memberships(tenant_id,user_id),
    UNIQUE(tenant_id,user_id)
);
CREATE INDEX browser_reservations_node_idx ON browseai.browser_reservations(node_id);
ALTER TABLE browseai.browser_reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.browser_reservations FORCE ROW LEVEL SECURITY;
REVOKE ALL ON browseai.browser_reservations FROM PUBLIC;
GRANT USAGE ON SCHEMA browseai TO browseai_browser_allocator;

-- Trusted operator explicitly admits a node after independent inspection.
CREATE FUNCTION browseai.set_browser_node_drain(p_node uuid,p_generation bigint,p_drain boolean)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF session_user<>'browseai_browser_allocator' OR p_drain IS NULL THEN RETURN false; END IF;
    UPDATE browseai.browser_nodes SET draining=p_drain
    WHERE id=p_node AND generation=p_generation AND revoked_at IS NULL
      AND (p_drain OR (received_at>clock_timestamp()-interval '30 seconds'
        AND received_at<=clock_timestamp()));
    RETURN FOUND;
END $$;

-- Serialize by node row; all generations count against capacity. One
-- persistent hold per user/workspace prevents automatic double launch.
CREATE FUNCTION browseai.reserve_browser_slot(p_id uuid,p_tenant uuid,p_user uuid,p_node uuid,p_generation bigint)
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
    SELECT count(*) INTO held FROM browseai.browser_reservations WHERE node_id=p_node;
    -- Conservative accounting: reported occupied plus all durable holds.
    IF held+n.occupied>=n.capacity THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.browser_reservations(id,tenant_id,user_id,node_id,generation)
          VALUES(p_id,p_tenant,p_user,p_node,p_generation);
        RETURN true;
    EXCEPTION WHEN unique_violation THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.set_browser_node_drain(uuid,bigint,boolean),browseai.reserve_browser_slot(uuid,uuid,uuid,uuid,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.set_browser_node_drain(uuid,bigint,boolean),browseai.reserve_browser_slot(uuid,uuid,uuid,uuid,bigint) TO browseai_browser_allocator;
COMMIT;
