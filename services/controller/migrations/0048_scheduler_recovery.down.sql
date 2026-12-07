BEGIN;
DROP FUNCTION browseai.reacquire_scheduler_repair_slot(uuid,uuid,bigint,bigint,uuid);
DROP FUNCTION browseai.cancel_unstarted_scheduler_slot(uuid,uuid,bigint,bigint);
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_unstarted_cancellations) THEN
        RAISE EXCEPTION 'scheduler cancellation history must be preserved before rollback';
    END IF;
END $$;
DROP TABLE browseai.scheduler_unstarted_cancellations;
COMMIT;
