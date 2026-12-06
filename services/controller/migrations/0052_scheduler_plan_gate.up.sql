BEGIN;
-- Called under the owning task lock. Stage writers use the same lock.
-- This is a structural and live binding check, not human approval.
CREATE FUNCTION browseai.check_scheduler_plan(p_tenant uuid,p_task uuid,p_count integer)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    PERFORM 1 FROM browseai.stages WHERE tenant_id=p_tenant AND task_id=p_task FOR SHARE;
    RETURN p_count BETWEEN 1 AND 100
      AND (SELECT count(*) FROM browseai.stages WHERE tenant_id=p_tenant AND task_id=p_task)=p_count
      AND NOT EXISTS(SELECT 1 FROM browseai.stages s WHERE s.tenant_id=p_tenant AND s.task_id=p_task AND
       (s.ordinal>=p_count OR s.stage_id !~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$'
        OR s.instruction IS NULL OR s.instruction !~ '[^[:space:]]'
        OR cardinality(s.acceptance) NOT BETWEEN 1 AND 50
        OR array_ndims(s.acceptance)<>1 OR coalesce(array_ndims(s.dependencies),1)<>1
        OR EXISTS(SELECT 1 FROM unnest(s.acceptance) AS x(v) WHERE v IS NULL OR octet_length(v) NOT BETWEEN 1 AND 128
              OR v !~ '[^[:space:]]' OR v ~ '^[[:space:]]|[[:space:]]$')
        OR cardinality(s.acceptance)<>(SELECT count(DISTINCT v) FROM unnest(s.acceptance) AS x(v))
        OR cardinality(s.dependencies)<>(SELECT count(DISTINCT v) FROM unnest(s.dependencies) AS x(v))
        OR EXISTS(SELECT 1 FROM unnest(s.dependencies) AS x(v) WHERE v IS NULL OR NOT EXISTS
          (SELECT 1 FROM browseai.stages d WHERE d.tenant_id=s.tenant_id AND d.task_id=s.task_id
            AND d.stage_id=v AND d.ordinal<s.ordinal))));
END $$;

CREATE FUNCTION browseai.guard_scheduler_stage_edit()
RETURNS trigger LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean; tid uuid; task uuid;
BEGIN
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active THEN
        IF TG_OP='DELETE' THEN RETURN OLD; END IF;
        RETURN NEW;
    END IF;
    IF TG_OP='UPDATE' AND (NEW.tenant_id<>OLD.tenant_id OR NEW.task_id<>OLD.task_id) THEN
        RAISE EXCEPTION 'scheduler stage identity immutable' USING ERRCODE='23514';
    END IF;
    IF TG_OP='DELETE' THEN tid:=OLD.tenant_id; task:=OLD.task_id;
    ELSE tid:=NEW.tenant_id; task:=NEW.task_id; END IF;
    PERFORM 1 FROM browseai.tasks WHERE tenant_id=tid AND id=task FOR UPDATE;
    IF NOT FOUND OR current_setting('transaction_isolation')<>'read committed'
      OR EXISTS(SELECT 1 FROM browseai.leases l WHERE l.tenant_id=tid AND l.task_id=task)
      THEN RAISE EXCEPTION 'scheduler stage plan frozen' USING ERRCODE='23514'; END IF;
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER scheduler_stage_edit_gate BEFORE INSERT OR UPDATE OR DELETE ON browseai.stages
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_stage_edit();

CREATE FUNCTION browseai.guard_scheduler_plan_admission()
RETURNS trigger LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean; t browseai.tasks%ROWTYPE;
BEGIN
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active THEN RETURN NEW; END IF;
    IF TG_TABLE_NAME='leases' THEN
        SELECT * INTO t FROM browseai.tasks WHERE tenant_id=NEW.tenant_id AND id=NEW.task_id
          AND project_id=NEW.project_id AND state='QUEUED' FOR UPDATE;
        IF NOT FOUND THEN RAISE EXCEPTION 'scheduler plan admission required' USING ERRCODE='23514'; END IF;
    ELSE
        IF TG_OP='INSERT' THEN RETURN NEW; END IF;
        IF NEW.stage_count<>OLD.stage_count AND EXISTS(SELECT 1 FROM browseai.leases l
          WHERE l.tenant_id=OLD.tenant_id AND l.task_id=OLD.id) THEN
            RAISE EXCEPTION 'scheduler stage plan frozen' USING ERRCODE='23514';
        END IF;
        IF NEW.state=OLD.state OR NEW.state NOT IN ('READY','AWAIT_APPROVAL','DEVELOPING','HANDOFF_REQUIRED','HANDOFF_READY')
          THEN RETURN NEW; END IF;
        t:=NEW;
    END IF;
    IF current_setting('transaction_isolation')<>'read committed'
      OR NOT browseai.check_scheduler_plan(t.tenant_id,t.id,t.stage_count)
      THEN RAISE EXCEPTION 'scheduler plan admission required' USING ERRCODE='23514'; END IF;
    PERFORM 1 FROM browseai.projects p JOIN browseai.tenants w ON w.id=p.tenant_id
      JOIN browseai.github_repositories r ON r.tenant_id=p.tenant_id AND r.repository_id=p.repository_id AND lower(r.full_name)=lower(p.repository)
      JOIN browseai.github_installations i ON i.tenant_id=r.tenant_id AND i.installation_id=r.installation_id
      WHERE p.tenant_id=t.tenant_id AND p.id=t.project_id AND w.enabled AND r.enabled AND i.enabled
        AND EXISTS(SELECT 1 FROM browseai.github_binding_audit a WHERE a.tenant_id=r.tenant_id
          AND a.repository_id=r.repository_id AND a.installation_id=i.installation_id)
      FOR SHARE OF p,w,r,i;
    IF NOT FOUND THEN RAISE EXCEPTION 'scheduler binding admission required' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER scheduler_lease_plan_gate BEFORE INSERT ON browseai.leases
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_plan_admission();
CREATE TRIGGER scheduler_task_plan_gate BEFORE UPDATE OF state,stage_count ON browseai.tasks
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_plan_admission();
REVOKE ALL ON FUNCTION browseai.check_scheduler_plan(uuid,uuid,integer),
 browseai.guard_scheduler_stage_edit(),browseai.guard_scheduler_plan_admission() FROM PUBLIC;
COMMIT;
