SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE session_rls_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS user_id,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS token
FROM generate_series(1,2) n;

INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic session tenant','active' FROM pg_temp.session_rls_fixture;
INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT user_id,tenant_id,'fixture','Synthetic user','unused','active' FROM pg_temp.session_rls_fixture;

-- 同时保留历史失效会话与短摘要。升级不能篡改历史，也不能用这些值定位已登录身份。
INSERT INTO public.auth_session(tenant_id,user_id,device_id,token_hash,expires_at,revoked_at,locked_at,session_type)
SELECT f.tenant_id,f.user_id,s.device,s.token,s.expires,s.revoked,s.locked,'public_device'
FROM pg_temp.session_rls_fixture f CROSS JOIN LATERAL (VALUES
  ('active',f.token,now()+interval '1 hour',NULL::timestamptz,NULL::timestamptz),
  ('expired',encode(sha256((f.token||'expired')::bytea),'hex'),now()-interval '1 minute',NULL,NULL),
  ('revoked',encode(sha256((f.token||'revoked')::bytea),'hex'),now()+interval '1 hour',now(),NULL),
  ('locked',encode(sha256((f.token||'locked')::bytea),'hex'),now()+interval '1 hour',NULL,now()),
  ('short',left(f.token,16),now()+interval '1 hour',NULL,NULL)
) AS s(device,token,expires,revoked,locked);
CREATE TEMP TABLE session_rls_history ON COMMIT PRESERVE ROWS AS
SELECT s.id,s.tenant_id,s.device_id,s.token_hash,to_jsonb(s) AS payload
FROM public.auth_session s JOIN pg_temp.session_rls_fixture f USING (tenant_id,user_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.session_rls_history) <> 10
     OR NOT EXISTS (SELECT FROM pg_class WHERE oid='public.auth_session'::regclass AND relrowsecurity AND relforcerowsecurity) THEN
    RAISE EXCEPTION 'Missing historical sessions or forced row security';
  END IF;
  IF NOT EXISTS (
    SELECT FROM pg_proc p JOIN pg_roles r ON p.proowner=r.oid
    WHERE p.oid='public.auth_session_identity(text,timestamptz,boolean)'::regprocedure
      AND p.prosecdef AND p.proisstrict AND p.provolatile='s'
      AND r.rolname='pg_database_owner' AND NOT r.rolsuper AND NOT r.rolbypassrls
      AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
      AND NOT EXISTS (SELECT FROM aclexplode(p.proacl) acl WHERE acl.grantee=0 AND acl.privilege_type='EXECUTE')
      AND has_function_privilege('edugrade_tenant_runtime', p.oid, 'EXECUTE')
  ) OR has_column_privilege('pg_database_owner','public.auth_session','device_id','SELECT')
    OR has_column_privilege('pg_database_owner','public.app_user','password_hash','SELECT')
    OR has_any_column_privilege('pg_database_owner','public.auth_session','INSERT, UPDATE')
    OR has_table_privilege('pg_database_owner','public.auth_session','DELETE, TRUNCATE') THEN
    RAISE EXCEPTION 'Invalid session lookup ownership or privileges';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.session_rls_fixture, pg_temp.session_rls_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  own pg_temp.session_rls_fixture%ROWTYPE;
  other pg_temp.session_rls_fixture%ROWTYPE;
  item pg_temp.session_rls_history%ROWTYPE;
  scope text;
  actual jsonb;
  can_login boolean;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
     OR pg_has_role(current_user,'pg_database_owner','MEMBER') OR NOT row_security_active('public.auth_session') THEN
    RAISE EXCEPTION 'Session probe requires a restricted runtime role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.session_rls_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.session_rls_fixture WHERE n=2;

  FOREACH scope IN ARRAY ARRAY['unscoped','',own.tenant_id::text,other.tenant_id::text,'maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR item IN SELECT * FROM pg_temp.session_rls_history LOOP
      SELECT to_jsonb(s) INTO actual FROM public.auth_session s WHERE s.id=item.id;
      IF scope IN ('maintenance',item.tenant_id::text) THEN
        IF actual IS DISTINCT FROM item.payload THEN RAISE EXCEPTION 'Historical session changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Direct session read escaped scope'; END IF;
        UPDATE public.auth_session SET locked_at=now() WHERE id=item.id;
        IF FOUND THEN RAISE EXCEPTION 'Direct session update escaped scope'; END IF;
        DELETE FROM public.auth_session WHERE id=item.id;
        IF FOUND THEN RAISE EXCEPTION 'Direct session delete escaped scope'; END IF;
      END IF;

      -- 传入过早的请求时间也不能恢复过期会话。锁定的会话只能用于重新认证或退出。
      can_login := scope IN ('unscoped',item.tenant_id::text);
      IF EXISTS (SELECT FROM public.auth_session_identity(item.token_hash,now()-interval '1 day',false))
           IS DISTINCT FROM (can_login AND item.device_id='active')
         OR EXISTS (SELECT FROM public.auth_session_identity(item.token_hash,now()-interval '1 day',true))
           IS DISTINCT FROM (can_login AND item.device_id IN ('active','locked')) THEN
        RAISE EXCEPTION 'Session status or scope mismatch for % in %', item.device_id, scope;
      END IF;
    END LOOP;
    IF EXISTS (SELECT FROM public.auth_session_identity(NULL,now(),true))
       OR EXISTS (SELECT FROM public.auth_session_identity(left(own.token,63),now(),true))
       OR EXISTS (SELECT FROM public.auth_session_identity(own.token,now()+interval '2 hours',true))
       OR current_setting('edugrade.tenant_id') IS DISTINCT FROM scope THEN
      RAISE EXCEPTION 'Lookup accepted an invalid hash, stale credential, or changed the caller scope';
    END IF;
    IF scope IN ('unscoped','',own.tenant_id::text) THEN
      BEGIN
        INSERT INTO public.auth_session(tenant_id,user_id,device_id,token_hash,expires_at)
        VALUES(other.tenant_id,other.user_id,'denied',repeat('f',64),now()+interval '1 hour');
        RAISE EXCEPTION 'Session insert escaped scope';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
    END IF;
  END LOOP;

  SELECT to_jsonb(s) INTO STRICT actual FROM public.auth_session_identity(own.token,now(),false) s;
  IF actual->>'id' IS DISTINCT FROM own.user_id::text OR actual->>'tenant_id' IS DISTINCT FROM own.tenant_id::text
     OR actual - ARRAY['id','tenant_id','code','username','display_name','status','must_change_password',
                       'session_type','auth_level','reauthenticated_at','risk_level','risk_action',
                       'risk_policy_version','last_seen_at'] <> '{}'::jsonb THEN
    RAISE EXCEPTION 'Invalid session identity projection';
  END IF;
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    UPDATE public.auth_session SET tenant_id=other.tenant_id,user_id=other.user_id WHERE token_hash=own.token;
    RAISE EXCEPTION 'Session moved to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  UPDATE public.auth_session SET revoked_at=now() WHERE token_hash=own.token;
  IF NOT FOUND THEN RAISE EXCEPTION 'Current tenant cannot revoke its session'; END IF;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  IF EXISTS (SELECT FROM public.auth_session_identity(own.token,now(),true))
     OR (SELECT id FROM public.auth_session_identity(other.token,now(),false)) IS DISTINCT FROM other.user_id THEN
    RAISE EXCEPTION 'Revocation missed its target or invalidated the other tenant';
  END IF;
END $$;
