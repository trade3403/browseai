BEGIN;
-- Historical receipt deliberately does not reference the live lease.
-- A later trusted reconciliation may remove the lease without erasing it.
CREATE TABLE browseai.scheduler_wait_releases (
    fence bigint NOT NULL CHECK(fence>0),
    task_revision bigint NOT NULL CHECK(task_revision>0),
    tenant_id uuid NOT NULL,
    task_id uuid NOT NULL,
    project_id uuid NOT NULL,
    code_sha text NOT NULL CHECK(code_sha ~ '^[0-9a-f]{40}$'),
    slot integer NOT NULL CHECK(slot BETWEEN 1 AND 3),
    released_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(fence,task_revision),
    FOREIGN KEY(tenant_id,task_id,project_id) REFERENCES browseai.tasks(tenant_id,id,project_id)
);
REVOKE ALL ON browseai.scheduler_wait_releases FROM PUBLIC;
ALTER TABLE browseai.scheduler_wait_releases ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.scheduler_wait_releases FORCE ROW LEVEL SECURITY;

-- Release only execution capacity, never branch ownership. A caller's
-- claim that a send finished is not evidence; use the stored WAIT_CI
-- transition, exact revision/SHA, observation audit and matching lease.
CREATE FUNCTION browseai.release_scheduler_wait_slot(p_tenant uuid,p_task uuid,p_revision bigint,p_fence bigint,p_sha text)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE; s browseai.scheduler_slots%ROWTYPE;
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<=0 OR p_fence IS NULL OR p_fence<=0
      OR p_sha IS NULL OR p_sha !~ '^[0-9a-f]{40}$'
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN false; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task
      AND revision=p_revision AND state='WAIT_CI' AND code_sha=p_sha FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT * INTO s FROM browseai.scheduler_slots WHERE tenant_id=p_tenant AND task_id=p_task
      AND project_id=t.project_id AND fence=p_fence AND task_revision<p_revision FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    -- Expired leases remain fencing records. Do not renew or remove them.
    PERFORM 1 FROM browseai.leases WHERE tenant_id=p_tenant AND task_id=p_task
      AND project_id=t.project_id AND fence=p_fence FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.audit_logs a JOIN browseai.events e ON e.audit_id=a.id
      WHERE a.tenant_id=p_tenant AND a.resource_id=p_task AND a.revision=p_revision
        AND a.action='task.observe_commit' AND e.tenant_id=a.tenant_id
        AND e.resource_id=a.resource_id AND e.revision=a.revision AND e.kind=a.action
      FOR SHARE OF a,e;
    IF NOT FOUND THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.scheduler_wait_releases(fence,task_revision,tenant_id,task_id,project_id,code_sha,slot)
          VALUES(p_fence,p_revision,p_tenant,p_task,t.project_id,p_sha,s.slot);
        DELETE FROM browseai.scheduler_slots WHERE slot=s.slot AND tenant_id=p_tenant
          AND task_id=p_task AND fence=p_fence AND task_revision=s.task_revision;
        IF NOT FOUND THEN RAISE EXCEPTION 'scheduler slot changed' USING ERRCODE='PBA46'; END IF;
        RETURN true;
    EXCEPTION WHEN unique_violation OR SQLSTATE 'PBA46' THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.release_scheduler_wait_slot(uuid,uuid,bigint,bigint,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.release_scheduler_wait_slot(uuid,uuid,bigint,bigint,text) TO browseai_scheduler;
COMMIT;
