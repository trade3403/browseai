BEGIN;
-- A cycle must hold the capacity serialization lock through its entire
-- transaction. Only released CI waits are eligible for automatic renewal;
-- execution leases require a trusted runtime liveness mechanism.
CREATE FUNCTION browseai.read_scheduler_cycle_renewals()
RETURNS TABLE(tenant_id uuid,task_id uuid,revision bigint,fence bigint,expires_at timestamptz)
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE active boolean; n timestamptz;
BEGIN
    IF session_user<>'browseai_scheduler' OR current_setting('transaction_isolation')<>'read committed'
      THEN RAISE EXCEPTION 'scheduler cycle unavailable' USING ERRCODE='42501'; END IF;
    PERFORM pg_advisory_xact_lock(417223,46);
    SELECT enabled INTO STRICT active FROM browseai.scheduler_gate WHERE singleton FOR SHARE;
    IF NOT active THEN RAISE EXCEPTION 'scheduler cycle disabled' USING ERRCODE='42501'; END IF;
    n:=clock_timestamp();
    RETURN QUERY SELECT l.tenant_id,l.task_id,t.revision,l.fence,l.expires_at
      FROM browseai.leases l
      JOIN browseai.tasks t ON t.id=l.task_id AND t.tenant_id=l.tenant_id AND t.project_id=l.project_id
      JOIN browseai.scheduler_wait_releases h ON h.fence=l.fence AND h.task_id=l.task_id
        AND h.tenant_id=l.tenant_id AND h.project_id=l.project_id AND h.code_sha=t.code_sha
      WHERE ((t.state='WAIT_CI' AND h.task_revision=t.revision)
         OR (t.state IN ('CI_FAILED','STAGE_PASSED') AND h.task_revision=t.revision-1))
        AND l.expires_at>n AND l.expires_at<n+interval '30 seconds'
        AND NOT EXISTS(SELECT 1 FROM browseai.scheduler_slots s WHERE s.fence=l.fence)
      ORDER BY l.expires_at,l.fence LIMIT 33;
END $$;
REVOKE ALL ON FUNCTION browseai.read_scheduler_cycle_renewals() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.read_scheduler_cycle_renewals() TO browseai_scheduler;
COMMIT;
