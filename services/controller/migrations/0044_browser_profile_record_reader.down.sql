BEGIN;
DROP FUNCTION browseai.read_browser_profile_record(uuid,bigint,bytea,uuid,bigint);
REVOKE USAGE ON SCHEMA browseai FROM browseai_browser_record_reader;
COMMIT;
