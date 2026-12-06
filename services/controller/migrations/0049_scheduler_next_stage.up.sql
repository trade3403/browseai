BEGIN;
-- Reuse the retained branch fence only after a committed human next-stage
-- decision consuming the accepted push/PR evidence of the released wait.
-- This reserves capacity, not READY, approval, renewal or dispatch.
CREATE FUNCTION browseai.reacquire_scheduler_next_slot(p_tenant uuid,p_task uuid,p_revision bigint,p_fence bigint,p_decision uuid)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE; chosen integer; deadline timestamptz;
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<3 OR p_revision=9223372036854775807
      OR p_fence IS NULL OR p_fence<=0 OR p_decision IS NULL
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN false; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task
      AND revision=p_revision AND state='QUEUED' AND stage_index>0 AND repairs=0 FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT l.expires_at INTO deadline FROM browseai.leases l
      JOIN browseai.projects p ON p.tenant_id=l.tenant_id AND p.id=l.project_id
      JOIN browseai.tenants w ON w.id=p.tenant_id
      JOIN browseai.github_repositories r ON r.tenant_id=p.tenant_id AND r.repository_id=p.repository_id AND lower(r.full_name)=lower(p.repository)
      JOIN browseai.github_installations i ON i.tenant_id=r.tenant_id AND i.installation_id=r.installation_id
      JOIN browseai.github_stage_decisions d ON d.tenant_id=l.tenant_id AND d.task_id=l.task_id
      JOIN browseai.github_ci_acceptance c ON c.approval_id=d.acceptance_id
      JOIN browseai.github_ci_evidence e ON e.id=c.push_id
      JOIN browseai.github_ci_evidence q ON q.id=c.pr_id
      JOIN browseai.github_verifier_keys v ON v.key_id=e.key_id
      JOIN browseai.github_verifier_keys z ON z.key_id=q.key_id
      JOIN browseai.audit_logs a ON a.id=d.decision_id
      JOIN browseai.audit_logs b ON b.id=c.approval_id
      JOIN browseai.scheduler_wait_releases h ON h.fence=l.fence AND h.tenant_id=l.tenant_id AND h.task_id=l.task_id
      WHERE l.tenant_id=p_tenant AND l.task_id=p_task AND l.project_id=t.project_id AND l.fence=p_fence
        AND l.repository_id=p.repository_id AND l.code_branch=p.code_branch AND l.expires_at>clock_timestamp()
        AND d.decision_id=p_decision AND d.decision='next_stage' AND d.task_revision=p_revision-1
        AND d.stage_index=t.stage_index-1
        AND c.tenant_id=p_tenant AND c.task_id=p_task AND c.task_revision=p_revision-2
        AND a.tenant_id=p_tenant AND a.resource_id=p_task AND a.revision=p_revision AND a.action='task.next_stage'
        AND b.tenant_id=p_tenant AND b.resource_id=p_task AND b.revision=p_revision-1 AND b.action='task.ci_pass'
        AND h.task_revision=c.task_revision AND h.project_id=t.project_id AND h.code_sha=t.code_sha
        AND e.tenant_id=p_tenant AND q.tenant_id=p_tenant AND e.task_id=p_task AND q.task_id=p_task
        AND e.task_revision=c.task_revision AND q.task_revision=c.task_revision
        AND e.project_id=t.project_id AND q.project_id=t.project_id
        AND e.head_sha=t.code_sha AND q.head_sha=t.code_sha AND e.consumed_at IS NOT NULL AND q.consumed_at IS NOT NULL
        AND e.event_type='push' AND q.event_type='pull_request'
        AND e.repository_id=r.repository_id AND q.repository_id=r.repository_id
        AND e.installation_id=i.installation_id AND q.installation_id=i.installation_id
        AND e.code_branch=p.code_branch AND q.code_branch=p.code_branch
        AND v.revoked_at IS NULL AND z.revoked_at IS NULL
        AND w.enabled AND r.enabled AND i.enabled
        AND EXISTS(SELECT 1 FROM browseai.github_binding_audit x WHERE x.tenant_id=r.tenant_id
          AND x.repository_id=r.repository_id AND x.installation_id=i.installation_id)
      FOR SHARE OF p,w,r,i,d,c,e,q,v,z,a,b,h FOR UPDATE OF l;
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
        IF deadline<=clock_timestamp() THEN RAISE EXCEPTION 'lease expired' USING ERRCODE='PBA49'; END IF;
        RETURN true;
    EXCEPTION WHEN unique_violation OR SQLSTATE 'PBA49' THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.reacquire_scheduler_next_slot(uuid,uuid,bigint,bigint,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.reacquire_scheduler_next_slot(uuid,uuid,bigint,bigint,uuid) TO browseai_scheduler;
COMMIT;
