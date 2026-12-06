BEGIN;
-- Cancellation receipt retains the old fence and revision after release.
CREATE TABLE browseai.scheduler_unstarted_cancellations (
    fence bigint PRIMARY KEY CHECK(fence>0),
    tenant_id uuid NOT NULL,
    task_id uuid NOT NULL,
    project_id uuid NOT NULL,
    task_revision bigint NOT NULL CHECK(task_revision>=0 AND task_revision<9223372036854775807),
    cancelled_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(tenant_id,task_id,project_id) REFERENCES browseai.tasks(tenant_id,id,project_id)
);
REVOKE ALL ON browseai.scheduler_unstarted_cancellations FROM PUBLIC;
ALTER TABLE browseai.scheduler_unstarted_cancellations ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.scheduler_unstarted_cancellations FORCE ROW LEVEL SECURITY;

-- Only cancel pristine, never-dispatched reservations. Bump revision
-- atomically so a delayed retry of the original reserve cannot reopen it.
-- This does not stop a running browser or reconcile an unknown send.
CREATE FUNCTION browseai.cancel_unstarted_scheduler_slot(p_tenant uuid,p_task uuid,p_revision bigint,p_fence bigint)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE;
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<0 OR p_revision=9223372036854775807
      OR p_fence IS NULL OR p_fence<=0
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN false; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task
      AND revision=p_revision AND state='QUEUED' AND stage_index=0 AND repairs=0
      AND code_sha IS NULL FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.scheduler_slots WHERE tenant_id=p_tenant AND task_id=p_task
      AND project_id=t.project_id AND task_revision=p_revision AND fence=p_fence FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.leases WHERE tenant_id=p_tenant AND task_id=p_task
      AND project_id=t.project_id AND fence=p_fence FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    IF EXISTS(SELECT 1 FROM browseai.audit_logs a WHERE a.tenant_id=p_tenant
      AND a.resource_id=p_task AND a.action NOT IN ('task.create','task.rename'))
      OR EXISTS(SELECT 1 FROM browseai.scheduler_wait_releases h WHERE h.tenant_id=p_tenant AND h.task_id=p_task)
      OR EXISTS(SELECT 1 FROM browseai.task_approvals a WHERE a.tenant_id=p_tenant AND a.task_id=p_task)
      THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.scheduler_unstarted_cancellations(fence,tenant_id,task_id,project_id,task_revision)
          VALUES(p_fence,p_tenant,p_task,t.project_id,p_revision);
        DELETE FROM browseai.scheduler_slots WHERE tenant_id=p_tenant AND task_id=p_task AND fence=p_fence AND task_revision=p_revision;
        IF NOT FOUND THEN RAISE EXCEPTION 'slot changed' USING ERRCODE='PBA48'; END IF;
        DELETE FROM browseai.leases WHERE tenant_id=p_tenant AND task_id=p_task AND fence=p_fence;
        IF NOT FOUND THEN RAISE EXCEPTION 'lease changed' USING ERRCODE='PBA48'; END IF;
        UPDATE browseai.tasks SET revision=revision+1,updated_at=clock_timestamp()
          WHERE tenant_id=p_tenant AND id=p_task AND revision=p_revision AND state='QUEUED';
        IF NOT FOUND THEN RAISE EXCEPTION 'task changed' USING ERRCODE='PBA48'; END IF;
        RETURN true;
    EXCEPTION WHEN unique_violation OR SQLSTATE 'PBA48' THEN RETURN false;
    END;
END $$;

-- A failed CI attempt may reserve capacity again only from the recorded
-- WAIT_CI release and exact persisted failure. Keep the original fence.
-- This is NOT approval, repair reservation, renewal or permission to send.
CREATE FUNCTION browseai.reacquire_scheduler_repair_slot(p_tenant uuid,p_task uuid,p_revision bigint,p_fence bigint,p_failure uuid)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE; chosen integer; deadline timestamptz;
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<=1 OR p_revision=9223372036854775807
      OR p_fence IS NULL OR p_fence<=0 OR p_failure IS NULL
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN false; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task
      AND revision=p_revision AND state='CI_FAILED' AND repairs<max_repairs FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT l.expires_at INTO deadline FROM browseai.leases l
      JOIN browseai.projects p ON p.tenant_id=l.tenant_id AND p.id=l.project_id
      JOIN browseai.tenants w ON w.id=p.tenant_id
      JOIN browseai.github_repositories r ON r.tenant_id=p.tenant_id AND r.repository_id=p.repository_id AND lower(r.full_name)=lower(p.repository)
      JOIN browseai.github_installations i ON i.tenant_id=r.tenant_id AND i.installation_id=r.installation_id
      JOIN browseai.github_ci_failures f ON f.tenant_id=l.tenant_id AND f.task_id=l.task_id
      JOIN browseai.scheduler_wait_releases h ON h.fence=l.fence AND h.tenant_id=l.tenant_id AND h.task_id=l.task_id
      WHERE l.tenant_id=p_tenant AND l.task_id=p_task AND l.project_id=t.project_id AND l.fence=p_fence
        AND l.repository_id=p.repository_id AND l.code_branch=p.code_branch AND l.expires_at>clock_timestamp()
        AND f.id=p_failure AND f.task_revision=p_revision-1 AND f.head_sha=t.code_sha AND f.repair_at IS NULL
        AND f.repository_id=r.repository_id AND f.installation_id=i.installation_id
        AND h.task_revision=f.task_revision AND h.project_id=t.project_id AND h.code_sha=f.head_sha
        AND w.enabled AND r.enabled AND i.enabled
        AND EXISTS(SELECT 1 FROM browseai.github_binding_audit a WHERE a.tenant_id=r.tenant_id
          AND a.repository_id=r.repository_id AND a.installation_id=i.installation_id)
      FOR SHARE OF p,w,r,i,f,h FOR UPDATE OF l;
    IF NOT FOUND THEN RETURN false; END IF;
    IF EXISTS(SELECT 1 FROM browseai.scheduler_slots s WHERE s.task_id=p_task
      OR (s.tenant_id=p_tenant AND s.project_id=t.project_id)) THEN RETURN false; END IF;
    SELECT n INTO chosen FROM generate_series(1,3) AS slots(n)
      WHERE NOT EXISTS(SELECT 1 FROM browseai.scheduler_slots s WHERE s.slot=n)
      ORDER BY n LIMIT 1;
    IF NOT FOUND OR deadline<=clock_timestamp() THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.scheduler_slots(slot,tenant_id,task_id,project_id,task_revision,fence)
          VALUES(chosen,p_tenant,p_task,t.project_id,p_revision,p_fence);
        IF deadline<=clock_timestamp() THEN RAISE EXCEPTION 'lease expired' USING ERRCODE='PBA48'; END IF;
        RETURN true;
    EXCEPTION WHEN unique_violation OR SQLSTATE 'PBA48' THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.cancel_unstarted_scheduler_slot(uuid,uuid,bigint,bigint),
    browseai.reacquire_scheduler_repair_slot(uuid,uuid,bigint,bigint,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.cancel_unstarted_scheduler_slot(uuid,uuid,bigint,bigint),
    browseai.reacquire_scheduler_repair_slot(uuid,uuid,bigint,bigint,uuid) TO browseai_scheduler;
COMMIT;
