BEGIN;
-- A renewal is a compare-and-swap, not a new admission or recovery of
-- an expired lease. Only the dedicated scheduler can extend a deadline.
CREATE FUNCTION browseai.renew_scheduler_lease(p_tenant uuid,p_task uuid,p_revision bigint,p_fence bigint,p_expected timestamptz)
RETURNS timestamptz LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE; old_deadline timestamptz; result timestamptz; active boolean;
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<0 OR p_revision=9223372036854775807
      OR p_fence IS NULL OR p_fence<=0 OR p_expected IS NULL OR NOT isfinite(p_expected)
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN NULL; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task AND revision=p_revision
      AND state IN ('QUEUED','READY','AWAIT_APPROVAL','DEVELOPING','WAIT_CI','CI_FAILED','STAGE_PASSED','HANDOFF_REQUIRED','HANDOFF_READY')
      FOR UPDATE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active OR NOT browseai.check_scheduler_plan(t.tenant_id,t.id,t.stage_count) THEN RETURN NULL; END IF;
    SELECT l.expires_at INTO old_deadline FROM browseai.leases l
      JOIN browseai.projects p ON p.tenant_id=l.tenant_id AND p.id=l.project_id
      JOIN browseai.tenants w ON w.id=p.tenant_id
      JOIN browseai.github_repositories r ON r.tenant_id=p.tenant_id AND r.repository_id=p.repository_id AND lower(r.full_name)=lower(p.repository)
      JOIN browseai.github_installations i ON i.tenant_id=r.tenant_id AND i.installation_id=r.installation_id
      WHERE l.tenant_id=p_tenant AND l.task_id=p_task AND l.project_id=t.project_id AND l.fence=p_fence
        AND l.repository_id=p.repository_id AND l.code_branch=p.code_branch
        AND l.expires_at=p_expected AND l.expires_at>clock_timestamp()
        AND w.enabled AND r.enabled AND i.enabled
        AND EXISTS(SELECT 1 FROM browseai.github_binding_audit a WHERE a.tenant_id=r.tenant_id
          AND a.repository_id=r.repository_id AND a.installation_id=i.installation_id)
      FOR SHARE OF p,w,r,i FOR UPDATE OF l;
    IF NOT FOUND THEN RETURN NULL; END IF;
    -- An admitted execution slot or exact released WAIT_CI receipt is
    -- required. A retained lease by itself is not sufficient.
    IF NOT EXISTS(SELECT 1 FROM browseai.scheduler_slots s WHERE s.tenant_id=p_tenant
      AND s.task_id=p_task AND s.project_id=t.project_id AND s.fence=p_fence
      AND s.task_revision<=p_revision AND (t.state NOT IN ('QUEUED','CI_FAILED') OR s.task_revision=p_revision))
      AND NOT EXISTS(SELECT 1 FROM browseai.scheduler_wait_releases h WHERE h.tenant_id=p_tenant
        AND h.task_id=p_task AND h.project_id=t.project_id AND h.fence=p_fence AND h.code_sha=t.code_sha
        AND ((t.state='WAIT_CI' AND h.task_revision=p_revision)
          OR (t.state IN ('CI_FAILED','STAGE_PASSED') AND h.task_revision=p_revision-1)))
      THEN RETURN NULL; END IF;
    -- The exact previous deadline prevents duplicate delivery from extending
    -- it again. Leave a safety margin for transaction/connection latency.
    UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '60 seconds'
      WHERE tenant_id=p_tenant AND task_id=p_task AND fence=p_fence AND expires_at=old_deadline
        AND expires_at>clock_timestamp() AND expires_at<clock_timestamp()+interval '30 seconds'
      RETURNING expires_at INTO result;
    RETURN result;
END $$;

CREATE FUNCTION browseai.guard_scheduler_lease_update()
RETURNS trigger LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean; n timestamptz;
BEGIN
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active THEN RETURN NEW; END IF;
    IF (NEW.repository_id,NEW.code_branch,NEW.tenant_id,NEW.task_id,NEW.project_id,NEW.fence)
      IS DISTINCT FROM (OLD.repository_id,OLD.code_branch,OLD.tenant_id,OLD.task_id,OLD.project_id,OLD.fence)
      THEN RAISE EXCEPTION 'scheduler lease identity immutable' USING ERRCODE='23514'; END IF;
    -- A trusted migration owner may shorten a lease (revocation only).
    IF session_user=current_user AND NEW.expires_at<=OLD.expires_at THEN RETURN NEW; END IF;
    n:=clock_timestamp();
    IF session_user<>'browseai_scheduler' OR OLD.expires_at<=n OR NEW.expires_at<=OLD.expires_at
      OR NEW.expires_at>n+interval '60 seconds' OR NOT isfinite(NEW.expires_at)
      THEN RAISE EXCEPTION 'scheduler renewal admission required' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER scheduler_lease_update_gate BEFORE UPDATE ON browseai.leases
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_lease_update();
REVOKE ALL ON FUNCTION browseai.renew_scheduler_lease(uuid,uuid,bigint,bigint,timestamptz),
 browseai.guard_scheduler_lease_update() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.renew_scheduler_lease(uuid,uuid,bigint,bigint,timestamptz) TO browseai_scheduler;
COMMIT;
