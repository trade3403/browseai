BEGIN;
-- Owner-only cutover. Keep disabled until the runtime is fully wired and
-- the old system is quiescent. There is no application toggle.
CREATE TABLE browseai.scheduler_gate (
    singleton boolean PRIMARY KEY CHECK(singleton),
    enabled boolean NOT NULL DEFAULT false
);
INSERT INTO browseai.scheduler_gate(singleton) VALUES(true);
REVOKE ALL ON browseai.scheduler_gate FROM PUBLIC;
ALTER TABLE browseai.scheduler_gate ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.scheduler_gate FORCE ROW LEVEL SECURITY;

CREATE FUNCTION browseai.enable_scheduler_gate()
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    -- Offline cutover only: serialize against every existing task/lease
    -- mutation, not merely the new scheduler's advisory lock.
    LOCK TABLE browseai.tasks,browseai.leases,browseai.scheduler_slots IN SHARE ROW EXCLUSIVE MODE;
    IF EXISTS(SELECT 1 FROM browseai.leases)
      OR EXISTS(SELECT 1 FROM browseai.scheduler_slots)
      OR EXISTS(SELECT 1 FROM browseai.tasks WHERE state NOT IN ('QUEUED','COMPLETED','STOPPED'))
      THEN RETURN false; END IF;
    UPDATE browseai.scheduler_gate SET enabled=true WHERE singleton AND NOT enabled;
    RETURN FOUND;
END $$;

CREATE FUNCTION browseai.guard_scheduler_lease()
RETURNS trigger LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean;
BEGIN
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF active AND session_user<>'browseai_scheduler' THEN
        RAISE EXCEPTION 'scheduler lease admission required' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER scheduler_lease_gate BEFORE INSERT ON browseai.leases
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_lease();

CREATE FUNCTION browseai.guard_scheduler_execution()
RETURNS trigger LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean;
BEGIN
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active OR NEW.state NOT IN ('READY','AWAIT_APPROVAL','DEVELOPING','HANDOFF_REQUIRED','HANDOFF_READY') THEN
        RETURN NEW;
    END IF;
    IF TG_OP='INSERT' THEN
        RAISE EXCEPTION 'scheduler execution admission required' USING ERRCODE='23514';
    END IF;
    IF NEW.state=OLD.state THEN RETURN NEW; END IF;
    -- Every entry into execution needs the current task's own live fence.
    -- For new/repair admissions require the exact reserved revision.
    -- Do not take the global advisory lock here: callers already lock tasks.
    PERFORM 1 FROM browseai.scheduler_slots s JOIN browseai.leases l ON l.fence=s.fence
      WHERE s.tenant_id=OLD.tenant_id AND s.task_id=OLD.id AND s.project_id=OLD.project_id
        AND l.tenant_id=s.tenant_id AND l.task_id=s.task_id AND l.project_id=s.project_id
        AND NEW.tenant_id=OLD.tenant_id AND NEW.id=OLD.id AND NEW.project_id=OLD.project_id
        AND NEW.revision=OLD.revision+1 AND l.expires_at>clock_timestamp()
        AND s.task_revision<=OLD.revision
        AND (OLD.state NOT IN ('QUEUED','CI_FAILED') OR s.task_revision=OLD.revision)
      FOR SHARE OF s,l;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scheduler execution admission required' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER scheduler_execution_gate BEFORE INSERT OR UPDATE OF state ON browseai.tasks
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_execution();
REVOKE ALL ON FUNCTION browseai.enable_scheduler_gate(),browseai.guard_scheduler_lease(),browseai.guard_scheduler_execution() FROM PUBLIC;
COMMIT;
