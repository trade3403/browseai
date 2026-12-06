BEGIN;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_gate WHERE enabled) THEN
        RAISE EXCEPTION 'enabled scheduler gate cannot be removed without offline reconciliation';
    END IF;
END $$;
DROP TRIGGER scheduler_execution_gate ON browseai.tasks;
DROP TRIGGER scheduler_lease_gate ON browseai.leases;
DROP FUNCTION browseai.guard_scheduler_execution();
DROP FUNCTION browseai.guard_scheduler_lease();
DROP FUNCTION browseai.enable_scheduler_gate();
DROP TABLE browseai.scheduler_gate;
COMMIT;
