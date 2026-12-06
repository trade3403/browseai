BEGIN;
-- A bounded internal snapshot includes blocked tasks as well as candidates.
-- Never expose instruction text, credentials, evidence bodies or user data.
-- A complete snapshot is required; 10001 rows is an overflow sentinel.
CREATE FUNCTION browseai.read_scheduler_snapshot()
RETURNS TABLE(tenant_id uuid,task_id uuid,project_id uuid,task_state text,suspended_state text,
  revision bigint,stage_index integer,stage_count integer,repairs integer,max_repairs integer,
  code_sha text,repository_id bigint,code_branch text,lease_held boolean,eligible boolean,enqueued_at timestamptz)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF session_user<>'browseai_scheduler' THEN RETURN; END IF;
    RETURN QUERY SELECT t.tenant_id,t.id,t.project_id,t.state,coalesce(t.suspended_state,''),
      t.revision,t.stage_index,t.stage_count,t.repairs,t.max_repairs,coalesce(t.code_sha,''),
      p.repository_id,p.code_branch,
      EXISTS(SELECT 1 FROM browseai.leases l WHERE l.tenant_id=t.tenant_id AND l.task_id=t.id),
      (t.state='QUEUED' AND w.enabled AND EXISTS(
        SELECT 1 FROM browseai.github_repositories r JOIN browseai.github_installations i
          ON i.tenant_id=r.tenant_id AND i.installation_id=r.installation_id
        WHERE r.tenant_id=p.tenant_id AND r.repository_id=p.repository_id AND lower(r.full_name)=lower(p.repository)
          AND r.enabled AND i.enabled AND EXISTS(
            SELECT 1 FROM browseai.github_binding_audit a WHERE a.tenant_id=r.tenant_id
              AND a.repository_id=r.repository_id AND a.installation_id=i.installation_id))
        AND (SELECT count(*) FROM browseai.stages s WHERE s.tenant_id=t.tenant_id AND s.task_id=t.id)=t.stage_count
        AND NOT EXISTS(SELECT 1 FROM browseai.stages s WHERE s.tenant_id=t.tenant_id AND s.task_id=t.id
          AND (s.ordinal>=t.stage_count OR s.instruction IS NULL OR s.instruction !~ '[^[:space:]]'
            OR cardinality(s.acceptance)=0 OR EXISTS(SELECT 1 FROM unnest(s.dependencies) x(v)
              WHERE x.v IS NULL OR NOT EXISTS(SELECT 1 FROM browseai.stages d WHERE d.tenant_id=s.tenant_id
                AND d.task_id=s.task_id AND d.stage_id=x.v AND d.ordinal<s.ordinal))))),
      t.created_at
      FROM browseai.tasks t JOIN browseai.projects p ON p.tenant_id=t.tenant_id AND p.id=t.project_id
      JOIN browseai.tenants w ON w.id=t.tenant_id
      WHERE t.state NOT IN ('STOPPED','COMPLETED') OR EXISTS(
        SELECT 1 FROM browseai.leases l WHERE l.tenant_id=t.tenant_id AND l.task_id=t.id)
      ORDER BY t.id LIMIT 10001;
END $$;

-- Observational result only, never authorization to act on a reservation.
-- Serialize with reservation/cancellation; distinguish an exact held slot
-- (even if expired) and a historical cancellation from missing evidence.
CREATE FUNCTION browseai.inspect_scheduler_reservation(p_tenant uuid,p_task uuid,p_project uuid,p_revision bigint,p_repository bigint,p_branch text)
RETURNS TABLE(outcome text,fence bigint)
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF session_user<>'browseai_scheduler' OR p_tenant IS NULL OR p_task IS NULL OR p_project IS NULL
      OR p_revision IS NULL OR p_revision<0 OR p_repository IS NULL OR p_repository<=0
      OR p_branch IS NULL OR length(p_branch) NOT BETWEEN 1 AND 255
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    PERFORM 1 FROM browseai.tasks t JOIN browseai.projects p ON p.id=t.project_id AND p.tenant_id=t.tenant_id
      WHERE t.tenant_id=p_tenant AND t.id=p_task AND t.project_id=p_project
        AND p.repository_id=p_repository AND p.code_branch=p_branch FOR SHARE OF t,p;
    IF NOT FOUND THEN RETURN; END IF;
    RETURN QUERY SELECT CASE WHEN l.expires_at>clock_timestamp() THEN 'held' ELSE 'expired' END,s.fence
      FROM browseai.scheduler_slots s JOIN browseai.leases l ON l.fence=s.fence
      WHERE s.tenant_id=p_tenant AND s.task_id=p_task AND s.project_id=p_project AND s.task_revision=p_revision
        AND l.tenant_id=p_tenant AND l.task_id=p_task AND l.project_id=p_project
        AND l.repository_id=p_repository AND l.code_branch=p_branch;
    IF FOUND THEN RETURN; END IF;
    RETURN QUERY SELECT 'cancelled'::text,c.fence FROM browseai.scheduler_unstarted_cancellations c
      WHERE c.tenant_id=p_tenant AND c.task_id=p_task AND c.project_id=p_project AND c.task_revision=p_revision;
    -- No row means unknown, including a reservation that already advanced.
END $$;
REVOKE ALL ON FUNCTION browseai.read_scheduler_snapshot(),browseai.inspect_scheduler_reservation(uuid,uuid,uuid,bigint,bigint,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.read_scheduler_snapshot(),browseai.inspect_scheduler_reservation(uuid,uuid,uuid,bigint,bigint,text) TO browseai_scheduler;
COMMIT;
