BEGIN;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_gate WHERE enabled) THEN
        RAISE EXCEPTION 'enabled scheduler plan gate cannot be removed without offline reconciliation';
    END IF;
END $$;
DROP TRIGGER scheduler_task_plan_gate ON browseai.tasks;
DROP TRIGGER scheduler_lease_plan_gate ON browseai.leases;
DROP TRIGGER scheduler_stage_edit_gate ON browseai.stages;
DROP FUNCTION browseai.guard_scheduler_plan_admission();
DROP FUNCTION browseai.guard_scheduler_stage_edit();
DROP FUNCTION browseai.check_scheduler_plan(uuid,uuid,integer);
COMMIT;
