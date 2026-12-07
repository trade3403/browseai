BEGIN;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_gate WHERE enabled)
      OR EXISTS(SELECT 1 FROM browseai.scheduler_terminal_releases) THEN
        RAISE EXCEPTION 'scheduler terminal history must be preserved before rollback';
    END IF;
END $$;
DROP TRIGGER scheduler_lease_delete_gate ON browseai.leases;
DROP FUNCTION browseai.guard_scheduler_lease_delete();
DROP FUNCTION browseai.reconcile_scheduler_terminal(uuid,uuid,bigint,bigint,uuid,bytea);
DROP TABLE browseai.scheduler_terminal_releases;
COMMIT;
