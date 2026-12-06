-- Transactional synthetic cutover fixture. Rollback restores the old
-- mode, all existing fixtures, and all scheduler capacity.
BEGIN;
DO $$ BEGIN
    IF (SELECT enabled FROM browseai.scheduler_gate) THEN
        RAISE EXCEPTION 'gate must default disabled';
    END IF;
    IF has_function_privilege('browseai_app','browseai.enable_scheduler_gate()','EXECUTE')
      OR has_function_privilege('browseai_scheduler','browseai.enable_scheduler_gate()','EXECUTE')
      OR has_table_privilege('browseai_scheduler','browseai.scheduler_gate','SELECT,INSERT,UPDATE,DELETE')
      THEN RAISE EXCEPTION 'cutover privilege leak'; END IF;
END $$;
-- Use the existing lease-race fixture to prove busy cutover fails.
DO $$ BEGIN
    IF NOT EXISTS(SELECT 1 FROM browseai.leases) THEN
        RAISE EXCEPTION 'expected existing fixture lease';
    END IF;
    IF browseai.enable_scheduler_gate() THEN RAISE EXCEPTION 'busy cutover accepted'; END IF;
END $$;
-- Owner-only fixture cleanup within rollback, not a production procedure.
DELETE FROM browseai.leases;
UPDATE browseai.tasks SET state='STOPPED',suspended_state=NULL WHERE state NOT IN ('QUEUED','STOPPED','COMPLETED');
SELECT 1 / CASE WHEN browseai.enable_scheduler_gate() THEN 1 ELSE 0 END;
INSERT INTO browseai.tenants(id,name) VALUES('00000000-0000-4000-8000-000000008801','gate fixture');
SELECT browseai.provision_github_binding('00000000-0000-4000-8000-000000008801',88101,88102,'fixture/gate',1,2);
INSERT INTO browseai.projects(id,tenant_id,name,repository_id,repository,code_branch)
VALUES('00000000-0000-4000-8000-000000008802','00000000-0000-4000-8000-000000008801','gate fixture',88102,'fixture/gate','main');
INSERT INTO browseai.tasks(id,tenant_id,project_id,name,stage_count)
VALUES('00000000-0000-4000-8000-000000008803','00000000-0000-4000-8000-000000008801','00000000-0000-4000-8000-000000008802','gate fixture',1);
INSERT INTO browseai.stages(tenant_id,task_id,stage_id,ordinal,weight,instruction,acceptance)
VALUES('00000000-0000-4000-8000-000000008801','00000000-0000-4000-8000-000000008803','stage',0,1,'fixture',ARRAY['gate']);
SET LOCAL SESSION AUTHORIZATION browseai_app;
SET LOCAL browseai.tenant_id='00000000-0000-4000-8000-000000008801';
DO $$ BEGIN
    BEGIN
        INSERT INTO browseai.leases(repository_id,code_branch,tenant_id,task_id,project_id,expires_at)
        VALUES(88102,'main','00000000-0000-4000-8000-000000008801','00000000-0000-4000-8000-000000008803',
          '00000000-0000-4000-8000-000000008802',clock_timestamp()+interval '60 seconds');
        RAISE EXCEPTION 'legacy lease bypassed gate';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler lease admission required' THEN RAISE; END IF;
    END;
    BEGIN
        UPDATE browseai.tasks SET state='READY',revision=1 WHERE id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'legacy execution bypassed gate';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler execution admission required' THEN RAISE; END IF;
    END;
END $$;
RESET SESSION AUTHORIZATION;
-- A stale eligible snapshot cannot reserve an invalid plan.
UPDATE browseai.stages SET acceptance=ARRAY['gate','gate']
 WHERE task_id='00000000-0000-4000-8000-000000008803';
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
DO $$ BEGIN
    BEGIN
        PERFORM browseai.reserve_scheduler_slot('00000000-0000-4000-8000-000000008801',
          '00000000-0000-4000-8000-000000008803',0,88102,'main');
        RAISE EXCEPTION 'invalid plan admitted';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler plan admission required' THEN RAISE; END IF;
    END;
END $$;
RESET SESSION AUTHORIZATION;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.leases WHERE tenant_id='00000000-0000-4000-8000-000000008801')
      OR EXISTS(SELECT 1 FROM browseai.scheduler_slots) THEN RAISE EXCEPTION 'invalid plan left reservation'; END IF;
END $$;
UPDATE browseai.stages SET acceptance=ARRAY['gate']
 WHERE task_id='00000000-0000-4000-8000-000000008803';
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SELECT 1 / CASE WHEN browseai.reserve_scheduler_slot('00000000-0000-4000-8000-000000008801',
'00000000-0000-4000-8000-000000008803',0,88102,'main')>0 THEN 1 ELSE 0 END;
RESET SESSION AUTHORIZATION;
-- Reservation freezes the stage plan; disabling a binding after reservation
-- must still block execution without consuming or releasing capacity.
SET LOCAL SESSION AUTHORIZATION browseai_app;
DO $$ BEGIN
    BEGIN
        UPDATE browseai.stages SET instruction='changed' WHERE task_id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'reserved plan edited';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler stage plan frozen' THEN RAISE; END IF;
    END;
    BEGIN
        DELETE FROM browseai.stages WHERE task_id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'reserved plan deleted';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler stage plan frozen' THEN RAISE; END IF;
    END;
    BEGIN
        UPDATE browseai.tasks SET stage_count=2 WHERE id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'reserved plan count changed';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler stage plan frozen' THEN RAISE; END IF;
    END;
END $$;
RESET SESSION AUTHORIZATION;
UPDATE browseai.github_repositories SET enabled=false WHERE tenant_id='00000000-0000-4000-8000-000000008801';
SET LOCAL SESSION AUTHORIZATION browseai_app;
DO $$ BEGIN
    BEGIN
        UPDATE browseai.tasks SET state='READY',revision=1 WHERE id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'disabled binding admitted';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler binding admission required' THEN RAISE; END IF;
    END;
END $$;
RESET SESSION AUTHORIZATION;
UPDATE browseai.github_repositories SET enabled=true WHERE tenant_id='00000000-0000-4000-8000-000000008801';
RESET SESSION AUTHORIZATION;
SET LOCAL SESSION AUTHORIZATION browseai_app;
UPDATE browseai.tasks SET state='READY',revision=1 WHERE id='00000000-0000-4000-8000-000000008803';
UPDATE browseai.tasks SET state='AWAIT_APPROVAL',revision=2 WHERE id='00000000-0000-4000-8000-000000008803';
RESET SESSION AUTHORIZATION;
-- Owner shortens the fixture deadline; the scheduler must not revive it
-- after expiry or accept the same original deadline twice.
UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '10 seconds'
 WHERE tenant_id='00000000-0000-4000-8000-000000008801';
SELECT fence AS renewal_fence,expires_at AS renewal_old FROM browseai.leases
 WHERE tenant_id='00000000-0000-4000-8000-000000008801' \gset
SET LOCAL SESSION AUTHORIZATION browseai_app;
DO $$ BEGIN
    BEGIN
        UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '60 seconds'
          WHERE tenant_id='00000000-0000-4000-8000-000000008801';
        RAISE EXCEPTION 'legacy renewal bypassed gate';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler renewal admission required' THEN RAISE; END IF;
    END;
END $$;
RESET SESSION AUTHORIZATION;
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SELECT 1 / CASE WHEN browseai.renew_scheduler_lease('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',1,:renewal_fence,:'renewal_old') IS NULL THEN 1 ELSE 0 END;
SELECT 1 / CASE WHEN browseai.renew_scheduler_lease('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',2,:renewal_fence,:'renewal_old')>:'renewal_old'::timestamptz THEN 1 ELSE 0 END;
SELECT 1 / CASE WHEN browseai.renew_scheduler_lease('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',2,:renewal_fence,:'renewal_old') IS NULL THEN 1 ELSE 0 END;
RESET SESSION AUTHORIZATION;
UPDATE browseai.leases SET expires_at=clock_timestamp()-interval '1 second' WHERE tenant_id='00000000-0000-4000-8000-000000008801';
SELECT expires_at AS renewal_expired FROM browseai.leases
 WHERE tenant_id='00000000-0000-4000-8000-000000008801' \gset
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SELECT 1 / CASE WHEN browseai.renew_scheduler_lease('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',2,:renewal_fence,:'renewal_expired') IS NULL THEN 1 ELSE 0 END;
RESET SESSION AUTHORIZATION;
SET LOCAL SESSION AUTHORIZATION browseai_app;
DO $$ BEGIN
    BEGIN
        UPDATE browseai.tasks SET state='DEVELOPING',revision=3 WHERE id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'expired lease bypassed gate';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler execution admission required' THEN RAISE; END IF;
    END;
END $$;
-- Safety transitions remain possible with an expired fence.
UPDATE browseai.tasks SET state='STOPPED',revision=3 WHERE id='00000000-0000-4000-8000-000000008803';
RESET SESSION AUTHORIZATION;
DO $$ BEGIN
    IF NOT EXISTS(SELECT 1 FROM browseai.tasks WHERE id='00000000-0000-4000-8000-000000008803' AND state='STOPPED' AND revision=3)
      OR NOT EXISTS(SELECT 1 FROM browseai.scheduler_slots WHERE task_id='00000000-0000-4000-8000-000000008803')
      THEN RAISE EXCEPTION 'stop must preserve unresolved capacity'; END IF;
END $$;
-- A stopped task with an expired fence still cannot be released through
-- legacy app or untrusted scheduler roles.
DO $$ BEGIN
    IF has_function_privilege('browseai_app','browseai.reconcile_scheduler_terminal(uuid,uuid,bigint,bigint,uuid,bytea)','EXECUTE')
      OR has_function_privilege('browseai_scheduler','browseai.reconcile_scheduler_terminal(uuid,uuid,bigint,bigint,uuid,bytea)','EXECUTE')
      OR has_table_privilege('browseai_scheduler','browseai.scheduler_terminal_releases','SELECT,INSERT,UPDATE,DELETE')
      THEN RAISE EXCEPTION 'terminal reconciliation privilege leak'; END IF;
END $$;
SET LOCAL SESSION AUTHORIZATION browseai_app;
DO $$ BEGIN
    BEGIN
        DELETE FROM browseai.leases WHERE task_id='00000000-0000-4000-8000-000000008803';
        RAISE EXCEPTION 'legacy terminal release bypassed gate';
    EXCEPTION WHEN check_violation THEN
        IF SQLERRM<>'scheduler reconciliation required' THEN RAISE; END IF;
    END;
END $$;
RESET SESSION AUTHORIZATION;
SELECT 1 / CASE WHEN NOT browseai.reconcile_scheduler_terminal('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',2,:renewal_fence,'00000000-0000-4000-8000-000000008804',sha256('fixture only'::bytea)) THEN 1 ELSE 0 END;
SELECT 1 / CASE WHEN NOT browseai.reconcile_scheduler_terminal('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',3,:renewal_fence+100000,'00000000-0000-4000-8000-000000008804',sha256('fixture only'::bytea)) THEN 1 ELSE 0 END;
SELECT 1 / CASE WHEN NOT browseai.reconcile_scheduler_terminal('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',3,:renewal_fence,'00000000-0000-4000-8000-000000008804',NULL) THEN 1 ELSE 0 END;
SELECT 1 / CASE WHEN browseai.reconcile_scheduler_terminal('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',3,:renewal_fence,'00000000-0000-4000-8000-000000008804',sha256('fixture only'::bytea)) THEN 1 ELSE 0 END;
SELECT 1 / CASE WHEN NOT browseai.reconcile_scheduler_terminal('00000000-0000-4000-8000-000000008801',
 '00000000-0000-4000-8000-000000008803',3,:renewal_fence,'00000000-0000-4000-8000-000000008804',sha256('fixture only'::bytea)) THEN 1 ELSE 0 END;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.leases WHERE task_id='00000000-0000-4000-8000-000000008803')
      OR EXISTS(SELECT 1 FROM browseai.scheduler_slots)
      OR (SELECT count(*) FROM browseai.scheduler_terminal_releases WHERE task_id='00000000-0000-4000-8000-000000008803'
        AND terminal_state='STOPPED' AND task_revision=3)<>1
      THEN RAISE EXCEPTION 'terminal reconciliation not atomic'; END IF;
END $$;
-- A different task on the same branch receives a distinct fencing token.
INSERT INTO browseai.tasks(id,tenant_id,project_id,name,stage_count)
VALUES('00000000-0000-4000-8000-000000008805','00000000-0000-4000-8000-000000008801','00000000-0000-4000-8000-000000008802','second fixture',1);
INSERT INTO browseai.stages(tenant_id,task_id,stage_id,ordinal,weight,instruction,acceptance)
VALUES('00000000-0000-4000-8000-000000008801','00000000-0000-4000-8000-000000008805','stage',0,1,'fixture',ARRAY['gate']);
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SELECT 1 / CASE WHEN browseai.reserve_scheduler_slot('00000000-0000-4000-8000-000000008801',
'00000000-0000-4000-8000-000000008805',0,88102,'main')>:renewal_fence THEN 1 ELSE 0 END;
RESET SESSION AUTHORIZATION;
ROLLBACK;
SELECT 'SCHEDULER_UNIFIED_GATE_CUTOVER_PASS';
SELECT 'SCHEDULER_TRANSACTION_PLAN_BINDING_PASS';
SELECT 'SCHEDULER_RENEWAL_CAS_EXPIRY_PASS';
SELECT 'SCHEDULER_TERMINAL_RECONCILIATION_PASS';
