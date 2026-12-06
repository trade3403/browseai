BEGIN;
-- Owner-only offline reconciliation receipt. The digest identifies an
-- independently reviewed external cleanup record; SQL cannot verify that
-- a remote writer really stopped. Never issue this receipt on expiry alone.
CREATE TABLE browseai.scheduler_terminal_releases (
    fence bigint PRIMARY KEY CHECK(fence>0),
    tenant_id uuid NOT NULL,
    task_id uuid NOT NULL,
    project_id uuid NOT NULL,
    task_revision bigint NOT NULL CHECK(task_revision>=0),
    repository_id bigint NOT NULL CHECK(repository_id>0),
    code_branch text NOT NULL,
    terminal_state text NOT NULL CHECK(terminal_state IN ('STOPPED','COMPLETED')),
    approval_id uuid NOT NULL UNIQUE,
    evidence_digest bytea NOT NULL UNIQUE CHECK(octet_length(evidence_digest)=32),
    released_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(tenant_id,task_id,project_id) REFERENCES browseai.tasks(tenant_id,id,project_id)
);
REVOKE ALL ON browseai.scheduler_terminal_releases FROM PUBLIC;
ALTER TABLE browseai.scheduler_terminal_releases ENABLE ROW LEVEL SECURITY;
ALTER TABLE browseai.scheduler_terminal_releases FORCE ROW LEVEL SECURITY;

-- Disable the legacy release path, including leases whose execution slot
-- has already been released for WAIT_CI. Scheduler cancellation has its
-- own receipt and pristine-state validation. Owners remain trusted.
CREATE FUNCTION browseai.guard_scheduler_lease_delete()
RETURNS trigger LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean;
BEGIN
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF active AND session_user<>current_user AND session_user<>'browseai_scheduler' THEN
        RAISE EXCEPTION 'scheduler reconciliation required' USING ERRCODE='23514';
    END IF;
    RETURN OLD;
END $$;
CREATE TRIGGER scheduler_lease_delete_gate BEFORE DELETE ON browseai.leases
FOR EACH ROW EXECUTE FUNCTION browseai.guard_scheduler_lease_delete();

-- This owner-only function is not a remote cleanup mechanism. Before
-- calling, the offline operator must revoke external execution authority,
-- verify all writers are stopped and reconcile any unknown send/result.
CREATE FUNCTION browseai.reconcile_scheduler_terminal(p_tenant uuid,p_task uuid,p_revision bigint,
 p_fence bigint,p_approval uuid,p_digest bytea)
RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t browseai.tasks%ROWTYPE; l browseai.leases%ROWTYPE; active boolean; had_slot boolean;
BEGIN
    IF session_user<>current_user OR p_tenant IS NULL OR p_task IS NULL
      OR p_revision IS NULL OR p_revision<0 OR p_fence IS NULL OR p_fence<=0
      OR p_approval IS NULL OR p_digest IS NULL OR octet_length(p_digest)<>32
      OR p_digest=decode(repeat('00',32),'hex')
      OR current_setting('transaction_isolation')<>'read committed' THEN RETURN false; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT * INTO t FROM browseai.tasks WHERE tenant_id=p_tenant AND id=p_task
      AND revision=p_revision AND state IN ('STOPPED','COMPLETED') FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active THEN RETURN false; END IF;
    SELECT * INTO l FROM browseai.leases WHERE tenant_id=p_tenant AND task_id=p_task
      AND project_id=t.project_id AND fence=p_fence AND expires_at<=clock_timestamp() FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.scheduler_slots s WHERE s.tenant_id=p_tenant AND s.task_id=p_task
      AND s.project_id=t.project_id AND s.fence=p_fence AND s.task_revision<=p_revision FOR UPDATE;
    had_slot:=FOUND;
    IF NOT had_slot AND NOT EXISTS(SELECT 1 FROM browseai.scheduler_wait_releases h
       WHERE h.tenant_id=p_tenant AND h.task_id=p_task AND h.project_id=t.project_id
        AND h.fence=p_fence AND h.task_revision<=p_revision)
      THEN RETURN false; END IF;
    BEGIN
        INSERT INTO browseai.scheduler_terminal_releases(fence,tenant_id,task_id,project_id,task_revision,
          repository_id,code_branch,terminal_state,approval_id,evidence_digest)
        VALUES(p_fence,p_tenant,p_task,t.project_id,p_revision,l.repository_id,l.code_branch,t.state,p_approval,p_digest);
        IF had_slot THEN
            DELETE FROM browseai.scheduler_slots WHERE tenant_id=p_tenant AND task_id=p_task AND fence=p_fence;
            IF NOT FOUND THEN RAISE EXCEPTION 'slot changed' USING ERRCODE='PBA54'; END IF;
        END IF;
        DELETE FROM browseai.leases WHERE tenant_id=p_tenant AND task_id=p_task AND fence=p_fence;
        IF NOT FOUND THEN RAISE EXCEPTION 'lease changed' USING ERRCODE='PBA54'; END IF;
        RETURN true;
    EXCEPTION WHEN unique_violation OR SQLSTATE 'PBA54' THEN RETURN false;
    END;
END $$;
REVOKE ALL ON FUNCTION browseai.guard_scheduler_lease_delete(),
 browseai.reconcile_scheduler_terminal(uuid,uuid,bigint,bigint,uuid,bytea) FROM PUBLIC;
COMMIT;
