BEGIN;
DROP FUNCTION browseai.reserve_browser_slot(uuid,uuid,uuid,uuid,bigint);
DROP FUNCTION browseai.set_browser_node_drain(uuid,bigint,boolean);
DROP TABLE browseai.browser_reservations;
REVOKE USAGE ON SCHEMA browseai FROM browseai_browser_allocator;
COMMIT;
