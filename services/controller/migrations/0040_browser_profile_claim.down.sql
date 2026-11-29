BEGIN;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.browser_profiles) THEN
        RAISE EXCEPTION 'profile history prevents downgrade';
    END IF;
END $$;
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
    IF NOT FOUND THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.browser_release_audit(operation_id,reservation_id,node_id,generation,evidence_digest)
          VALUES(p_operation,p_id,p_node,p_generation,p_evidence);
        UPDATE browseai.browser_reservations SET released_at=clock_timestamp() WHERE id=p_id;
        RETURN true;
    EXCEPTION WHEN unique_violation THEN RETURN false;
    END;
END $$;
DROP FUNCTION browseai.claim_browser_profile(bytea,uuid,uuid);
DROP TABLE browseai.browser_profile_claims,browseai.browser_profiles;
DROP SEQUENCE browseai.browser_profile_fence;
REVOKE USAGE ON SCHEMA browseai FROM browseai_browser_profile_operator;
COMMIT;
