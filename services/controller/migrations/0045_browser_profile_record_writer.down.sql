BEGIN;
DROP FUNCTION browseai.publish_browser_profile_record(uuid,bigint,bytea,uuid,bigint,uuid,uuid,bigint,text,bytea);
REVOKE USAGE ON SCHEMA browseai FROM browseai_browser_record_writer;
COMMIT;
