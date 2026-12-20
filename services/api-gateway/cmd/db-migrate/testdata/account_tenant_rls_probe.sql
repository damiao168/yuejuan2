SET LOCAL search_path = public,pg_temp;
CREATE TEMP TABLE account_probe ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS user_id, gen_random_uuid()::text AS code,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS token
FROM generate_series(1,2) AS n;
INSERT INTO tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,code,'Synthetic tenant '||n,'active' FROM pg_temp.account_probe;
INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT user_id,tenant_id,'same-login','Synthetic account','unused','active' FROM pg_temp.account_probe;
INSERT INTO auth_session(tenant_id,user_id,token_hash,device_id,expires_at,security_epoch)
SELECT f.tenant_id,f.user_id,f.token,'fixture',now()+interval '1 hour',u.security_epoch
FROM pg_temp.account_probe f JOIN app_user u ON u.id=f.user_id;
CREATE TEMP TABLE account_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,to_jsonb(t) AS tenant_row,to_jsonb(u) AS account_row FROM pg_temp.account_probe f
JOIN tenant t ON t.id=f.tenant_id JOIN app_user u ON u.id=f.user_id;

-- AFTER MIGRATION
SET LOCAL search_path = public,pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.account_history h JOIN pg_temp.account_probe f USING (n)
      JOIN tenant t ON t.id=f.tenant_id JOIN app_user u ON u.id=f.user_id
      WHERE h.tenant_row=to_jsonb(t) AND h.account_row=to_jsonb(u))<>2 THEN
    RAISE EXCEPTION 'Migration changed existing accounts or tenant settings';
  END IF;
  IF has_column_privilege('pg_database_owner','public.tenant','settings','SELECT')
     OR has_column_privilege('pg_database_owner','public.app_user','password_hash','SELECT')
     OR has_any_column_privilege('pg_database_owner','public.app_user','INSERT,UPDATE')
     OR NOT EXISTS (SELECT FROM pg_proc p JOIN pg_roles r ON r.oid=p.proowner
         WHERE p.oid='public.platform_tenant_directory()'::regprocedure AND p.prosecdef AND p.provolatile='s'
           AND r.rolname='pg_database_owner' AND NOT r.rolbypassrls AND NOT r.rolsuper
           AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
           AND NOT EXISTS(SELECT FROM aclexplode(p.proacl) a WHERE a.grantee=0 AND a.privilege_type='EXECUTE')) THEN
    RAISE EXCEPTION 'Unsafe directory permissions';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.account_probe TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  a pg_temp.account_probe%ROWTYPE;
  b pg_temp.account_probe%ROWTYPE;
  scope text;
  visible boolean;
  platform constant text := '00000000-0000-0000-0000-000000000001';
BEGIN
  SELECT * INTO STRICT a FROM pg_temp.account_probe WHERE n=1;
  SELECT * INTO STRICT b FROM pg_temp.account_probe WHERE n=2;
  IF NOT row_security_active('public.app_user') OR NOT row_security_active('public.tenant') THEN
    RAISE EXCEPTION 'RLS inactive on account or tenant';
  END IF;
  FOREACH scope IN ARRAY ARRAY['','unscoped',a.tenant_id::text,b.tenant_id::text,platform,'maintenance'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    visible := scope IN (a.tenant_id::text,'maintenance');
    IF (EXISTS(SELECT FROM app_user WHERE id=a.user_id)) IS DISTINCT FROM visible
       OR (EXISTS(SELECT FROM tenant WHERE id=a.tenant_id)) IS DISTINCT FROM visible
       OR (EXISTS(SELECT FROM public.platform_tenant_directory() WHERE id=a.tenant_id AND code=a.code))
            IS DISTINCT FROM (scope IN (platform,'maintenance'))
       OR (EXISTS(SELECT FROM public.auth_session_identity(a.token,now(),false) i WHERE i.id=a.user_id AND i.tenant_id=a.tenant_id))
            IS DISTINCT FROM (scope IN ('unscoped',a.tenant_id::text))
       OR (EXISTS(SELECT FROM public.auth_login_tenant(a.code) WHERE tenant_id=a.tenant_id))
            IS DISTINCT FROM (scope IN ('unscoped',a.tenant_id::text))
       OR current_setting('edugrade.tenant_id',true) IS DISTINCT FROM scope THEN
      RAISE EXCEPTION 'Invalid directory, login or account visibility in %',scope;
    END IF;
    IF NOT visible THEN
      UPDATE app_user SET display_name='foreign' WHERE id=a.user_id;
      IF FOUND THEN RAISE EXCEPTION 'Foreign update'; END IF;
      DELETE FROM app_user WHERE id=a.user_id;
      IF FOUND THEN RAISE EXCEPTION 'Foreign delete'; END IF;
      UPDATE tenant SET status='disabled' WHERE id=a.tenant_id;
      IF FOUND THEN RAISE EXCEPTION 'Foreign tenant status change'; END IF;
      BEGIN
        INSERT INTO app_user(tenant_id,username,display_name,password_hash,status)
        VALUES(a.tenant_id,'wrong','Wrong','unused','active');
        RAISE EXCEPTION 'Foreign insert';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
    END IF;
  END LOOP;
  PERFORM set_config('edugrade.tenant_id',a.tenant_id::text,true);
  UPDATE app_user SET display_name='Updated' WHERE id=a.user_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Own account update failed'; END IF;
  BEGIN
    UPDATE app_user SET tenant_id=b.tenant_id,username='moved' WHERE id=a.user_id;
    RAISE EXCEPTION 'Account reparenting allowed';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  UPDATE tenant SET status='disabled' WHERE id=a.tenant_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Own tenant transition failed'; END IF;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  IF EXISTS(SELECT FROM public.auth_session_identity(a.token,now(),false))
     OR EXISTS(SELECT FROM public.auth_login_tenant(a.code))
     OR NOT EXISTS(SELECT FROM public.auth_session_identity(b.token,now(),false) WHERE id=b.user_id) THEN
    RAISE EXCEPTION 'Tenant deactivation did not isolate sessions';
  END IF;
  PERFORM set_config('edugrade.tenant_id',platform,true);
  IF NOT EXISTS(SELECT FROM public.platform_tenant_directory() WHERE id=a.tenant_id AND status='disabled') THEN
    RAISE EXCEPTION 'Disabled school missing from directory';
  END IF;
END $$;
