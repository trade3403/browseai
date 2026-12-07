BEGIN;
-- The dedicated auth role receives a boolean only, never reservation rows.
CREATE FUNCTION browseai.authorize_browser_owner(p_user uuid,p_tenant uuid,p_profile uuid,p_node uuid,p_generation bigint,p_reservation uuid,p_fence bigint)
RETURNS boolean LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT session_user='browseai_auth' AND EXISTS (
 SELECT 1 FROM browseai.browser_profile_claims c
 JOIN browseai.browser_reservations r ON r.id=c.reservation_id
 JOIN browseai.browser_profiles p ON p.id=c.profile_id AND p.tenant_id=r.tenant_id AND p.user_id=r.user_id
 JOIN browseai.browser_nodes n ON n.id=r.node_id AND n.generation=r.generation
 JOIN browseai.browser_reservation_audit a ON a.reservation_id=r.id
 JOIN browseai.auth_sessions s ON s.id=a.session_id AND s.tenant_id=r.tenant_id AND s.user_id=r.user_id
 JOIN browseai.tenants t ON t.id=r.tenant_id
 JOIN browseai.users u ON u.id=r.user_id
 JOIN browseai.memberships m ON m.tenant_id=r.tenant_id AND m.user_id=r.user_id
 WHERE r.id=p_reservation AND r.user_id=p_user AND r.tenant_id=p_tenant
 AND c.profile_id=p_profile AND c.fence=p_fence AND r.released_at IS NULL
 AND n.id=p_node AND n.generation=p_generation AND n.revoked_at IS NULL AND NOT n.draining
 AND n.received_at>clock_timestamp()-interval '30 seconds' AND n.received_at<=clock_timestamp()
 AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND t.enabled AND u.enabled
 );
$$;
REVOKE ALL ON FUNCTION browseai.authorize_browser_owner(uuid,uuid,uuid,uuid,bigint,uuid,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION browseai.authorize_browser_owner(uuid,uuid,uuid,uuid,bigint,uuid,bigint) TO browseai_auth;
COMMIT;
