BEGIN;
DROP FUNCTION browseai.reserve_scheduler_slot(uuid,uuid,bigint,bigint,text);
-- Never silently abandon a live reservation on migration rollback.
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_slots) THEN
        RAISE EXCEPTION 'scheduler reservations must be reconciled before rollback';
    END IF;
END $$;
DROP TABLE browseai.scheduler_slots;
REVOKE USAGE ON SCHEMA browseai FROM browseai_scheduler;
COMMIT;
