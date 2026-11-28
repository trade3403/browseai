BEGIN;
DROP FUNCTION browseai.reserve_authorized_browser_slot(bytea,uuid,uuid,uuid,bigint);
DROP TABLE browseai.browser_reservation_audit,browseai.browser_tenant_limits;
GRANT EXECUTE ON FUNCTION browseai.reserve_browser_slot(uuid,uuid,uuid,uuid,bigint) TO browseai_browser_allocator;
COMMIT;
