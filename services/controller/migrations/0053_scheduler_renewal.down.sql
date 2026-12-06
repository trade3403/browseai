BEGIN;
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_gate WHERE enabled) THEN
        RAISE EXCEPTION 'enabled scheduler renewal gate cannot be removed without offline reconciliation';
    END IF;
END $$;
DROP TRIGGER scheduler_lease_update_gate ON browseai.leases;
DROP FUNCTION browseai.guard_scheduler_lease_update();
DROP FUNCTION browseai.renew_scheduler_lease(uuid,uuid,bigint,bigint,timestamptz);
COMMIT;
