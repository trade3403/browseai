BEGIN;
DROP FUNCTION browseai.release_scheduler_wait_slot(uuid,uuid,bigint,bigint,text);
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM browseai.scheduler_wait_releases) THEN
        RAISE EXCEPTION 'scheduler release history must be preserved before rollback';
    END IF;
END $$;
DROP TABLE browseai.scheduler_wait_releases;
COMMIT;
