BEGIN;
-- Only a dedicated trusted scheduler may reserve. No direct table grants.
GRANT USAGE ON SCHEMA browseai TO browseai_scheduler;
CREATE TABLE browseai.scheduler_slots (
    slot integer PRIMARY KEY CHECK(slot BETWEEN 1 AND 3),
    tenant_id uuid NOT NULL,
    task_id uuid NOT NULL UNIQUE,
    project_id uuid NOT NULL,
    task_revision bigint NOT NULL CHECK(task_revision>=0),
    fence bigint NOT NULL UNIQUE REFERENCES browseai.leases(fence),
    reserved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(tenant_id,project_id),
    FOREIGN KEY(tenant_id,task_id,project_id) REFERENCES browseai.tasks(tenant_id,id,project_id)
);
REVOKE ALL ON browseai.scheduler_slots FROM PUBLIC;
ALTER TABLE browseai.scheduler_slots ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.scheduler_slots FORCE ROW LEVEL SECURITY;

-- Atomic reservation only, not a state transition or send permission.
-- Never refresh a previous fence or reservation on replay. The new
-- scheduler is not enabled alongside legacy execution entry points.
CREATE FUNCTION browseai.reserve_scheduler_slot(p_tenant uuid,p_task uuid,p_revision bigint,p_repository bigint,p_branch text)
RETURNS bigint LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE; chosen integer; new_fence bigint;
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<0 OR p_revision=9223372036854775807
      OR p_repository IS NULL OR p_repository<=0 OR p_branch IS NULL
      OR length(p_branch) NOT BETWEEN 1 AND 255
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN NULL; END IF;
    -- Serialize global capacity allocation before locking candidate rows.
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task
      AND revision=p_revision AND state='QUEUED' FOR UPDATE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    PERFORM 1 FROM browseai.projects p
      JOIN browseai.tenants w ON w.id=p.tenant_id
      JOIN browseai.github_repositories r ON r.tenant_id=p.tenant_id AND r.repository_id=p.repository_id AND lower(r.full_name)=lower(p.repository)
      JOIN browseai.github_installations i ON i.tenant_id=r.tenant_id AND i.installation_id=r.installation_id
      WHERE p.tenant_id=p_tenant AND p.id=t.project_id AND p.repository_id=p_repository
        AND p.code_branch=p_branch AND w.enabled AND r.enabled AND i.enabled
        AND EXISTS(SELECT 1 FROM browseai.github_binding_audit a WHERE a.tenant_id=r.tenant_id
          AND a.repository_id=r.repository_id AND a.installation_id=i.installation_id)
      FOR SHARE OF p,w,r,i;
    IF NOT FOUND THEN RETURN NULL; END IF;
    IF EXISTS(SELECT 1 FROM browseai.scheduler_slots s WHERE s.task_id=p_task
      OR (s.tenant_id=p_tenant AND s.project_id=t.project_id))
      OR EXISTS(SELECT 1 FROM browseai.leases l WHERE l.tenant_id=p_tenant AND l.project_id=t.project_id)
      OR EXISTS(SELECT 1 FROM browseai.tasks a WHERE a.tenant_id=p_tenant AND a.project_id=t.project_id
          AND a.id<>p_task AND a.state NOT IN ('QUEUED','STOPPED','COMPLETED')) THEN RETURN NULL; END IF;
    SELECT n INTO chosen FROM generate_series(1,3) AS slots(n)
      WHERE NOT EXISTS(SELECT 1 FROM browseai.scheduler_slots s WHERE s.slot=n)
      ORDER BY n LIMIT 1;
    IF NOT FOUND THEN RETURN NULL; END IF;
    BEGIN
        INSERT INTO browseai.leases(repository_id,code_branch,tenant_id,task_id,project_id,expires_at)
          VALUES(p_repository,p_branch,p_tenant,p_task,t.project_id,clock_timestamp()+interval '60 seconds')
          ON CONFLICT(repository_id,code_branch) DO NOTHING RETURNING fence INTO new_fence;
        IF NOT FOUND THEN RETURN NULL; END IF;
        INSERT INTO browseai.scheduler_slots(slot,tenant_id,task_id,project_id,task_revision,fence)
          VALUES(chosen,p_tenant,p_task,t.project_id,p_revision,new_fence);
        RETURN new_fence;
    EXCEPTION WHEN unique_violation THEN RETURN NULL;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.reserve_scheduler_slot(uuid,uuid,bigint,bigint,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.reserve_scheduler_slot(uuid,uuid,bigint,bigint,text) TO browseai_scheduler;
COMMIT;
