BEGIN;
CREATE OR REPLACE FUNCTION browseai.advance_browser_profile_record(p_tenant uuid,p_profile uuid,p_expected bigint,p_record text,p_digest bytea)
RETURNS boolean LANGUAGE plpgsql VOLATILE SET search_path=pg_catalog,pg_temp AS $$
DECLARE current_generation bigint;
BEGIN
    IF p_tenant IS NULL OR p_profile IS NULL OR p_expected IS NULL OR p_expected<0
      OR p_expected=9223372036854775807 OR p_record IS NULL OR p_record !~ '^[0-9a-f]{32}$'
      OR p_digest IS NULL OR octet_length(p_digest)<>32 OR p_digest=decode(repeat('00',32),'hex') THEN RETURN false; END IF;
    PERFORM 1 FROM browseai.browser_profiles WHERE id=p_profile AND tenant_id=p_tenant FOR UPDATE;
    IF NOT FOUND THEN RETURN false; END IF;
    SELECT generation INTO current_generation FROM browseai.browser_profile_record_heads WHERE profile_id=p_profile;
    IF coalesce(current_generation,0)<>p_expected THEN RETURN false; END IF;
    IF p_expected=0 THEN
        INSERT INTO browseai.browser_profile_record_heads(profile_id,generation,record_id,record_digest)
          VALUES(p_profile,1,p_record,p_digest);
    ELSE
        UPDATE browseai.browser_profile_record_heads SET generation=p_expected+1,record_id=p_record,
          record_digest=p_digest,updated_at=clock_timestamp()
          WHERE profile_id=p_profile AND generation=p_expected AND record_id<>p_record AND record_digest<>p_digest;
        IF NOT FOUND THEN RETURN false; END IF;
    END IF;
    RETURN true;
END $$;
DROP TABLE browseai.browser_profile_record_history;
COMMIT;
