SET LOCAL search_path = public,pg_temp;
CREATE TEMP TABLE school_probe ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS school_id,
       'tenant-'||gen_random_uuid() AS code,'school-'||gen_random_uuid() AS alias
FROM generate_series(1,2) AS n;
INSERT INTO tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,code,'School '||n,'active' FROM pg_temp.school_probe;
INSERT INTO school(id,tenant_id,code,name,status)
SELECT school_id,tenant_id,alias,'Campus '||n,'active' FROM pg_temp.school_probe;
CREATE TEMP TABLE school_history ON COMMIT PRESERVE ROWS AS
SELECT s.id,s.tenant_id,to_jsonb(s) AS payload FROM school s JOIN pg_temp.school_probe f USING (tenant_id);

-- AFTER MIGRATION
SET LOCAL search_path = public,pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_class WHERE oid='public.school'::regclass AND relrowsecurity AND relforcerowsecurity)
     OR (SELECT count(*) FROM pg_temp.school_history)<>2
     OR EXISTS (SELECT FROM pg_temp.school_history h LEFT JOIN school s ON s.id=h.id WHERE to_jsonb(s) IS DISTINCT FROM h.payload)
     OR (SELECT count(*) FROM pg_proc p JOIN pg_roles r ON r.oid=p.proowner
         WHERE p.oid IN ('public.auth_login_tenant(text)'::regprocedure,'public.school_display_by_code(text)'::regprocedure)
           AND p.prosecdef AND p.provolatile='s' AND p.proisstrict
           AND r.rolname='pg_database_owner' AND NOT r.rolbypassrls AND NOT r.rolsuper
           AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
           AND NOT EXISTS(SELECT FROM aclexplode(p.proacl) a WHERE a.grantee=0 AND a.privilege_type='EXECUTE'))<>2
     OR has_any_column_privilege('pg_database_owner','public.school','INSERT,UPDATE') THEN
    RAISE EXCEPTION 'Invalid school RLS, lookup privileges or lost school history';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.school_probe TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  a pg_temp.school_probe%ROWTYPE;
  b pg_temp.school_probe%ROWTYPE;
  scope text;
  selected uuid;
  platform constant text := '00000000-0000-0000-0000-000000000001';
BEGIN
  SELECT * INTO STRICT a FROM pg_temp.school_probe WHERE n=1;
  SELECT * INTO STRICT b FROM pg_temp.school_probe WHERE n=2;
  IF current_user<>'edugrade_tenant_runtime' OR NOT row_security_active('public.school') THEN
    RAISE EXCEPTION 'School test requires a restricted role';
  END IF;
  FOREACH scope IN ARRAY ARRAY['unscoped','',platform,a.tenant_id::text,b.tenant_id::text,'maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    IF (EXISTS(SELECT FROM school WHERE id=a.school_id)) IS DISTINCT FROM (scope IN (a.tenant_id::text,'maintenance'))
       OR (EXISTS(SELECT FROM school WHERE id=b.school_id)) IS DISTINCT FROM (scope IN (b.tenant_id::text,'maintenance'))
       OR (EXISTS(SELECT FROM public.auth_login_tenant(a.alias) WHERE tenant_id=a.tenant_id))
          IS DISTINCT FROM (scope IN ('unscoped',a.tenant_id::text))
       OR (EXISTS(SELECT FROM public.school_display_by_code(a.code) WHERE name='School 1' AND code=a.code))
          IS DISTINCT FROM (scope IN ('unscoped',a.tenant_id::text))
       OR EXISTS (SELECT FROM public.school_display_by_code(a.alias))
       OR EXISTS (SELECT FROM public.school_display_by_code('platform'))
       OR current_setting('edugrade.tenant_id',true) IS DISTINCT FROM scope THEN
      RAISE EXCEPTION 'School, login or name lookup escaped scope %',scope;
    END IF;
    IF scope NOT IN (a.tenant_id::text,'maintenance') THEN
      UPDATE school SET name='Wrong' WHERE id=a.school_id;
      IF FOUND THEN RAISE EXCEPTION 'Foreign school updated'; END IF;
      DELETE FROM school WHERE id=a.school_id;
      IF FOUND THEN RAISE EXCEPTION 'Foreign school removed'; END IF;
      BEGIN
        INSERT INTO school(tenant_id,name,code,status) VALUES(a.tenant_id,'Wrong',gen_random_uuid()::text,'active');
        RAISE EXCEPTION 'Foreign school created';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
    END IF;
  END LOOP;

  -- 本校看不到另一所学校，但另一校的同码信息仍必须使公共登录失败。
  PERFORM set_config('edugrade.tenant_id',b.tenant_id::text,true);
  UPDATE school SET code=a.alias WHERE id=b.school_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Own school update rejected'; END IF;
  PERFORM set_config('edugrade.tenant_id',a.tenant_id::text,true);
  IF EXISTS(SELECT FROM public.auth_login_tenant(a.alias)) THEN RAISE EXCEPTION 'Bound tenant bypassed ambiguity check'; END IF;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  IF EXISTS(SELECT FROM public.auth_login_tenant(a.alias)) THEN RAISE EXCEPTION 'Ambiguous public login'; END IF;
  PERFORM set_config('edugrade.tenant_id',b.tenant_id::text,true);
  UPDATE school SET deleted_at=now() WHERE id=b.school_id;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  SELECT tenant_id INTO STRICT selected FROM public.auth_login_tenant(a.alias);
  IF selected<>a.tenant_id OR EXISTS (SELECT FROM public.school_display_by_code(b.code)) THEN
    RAISE EXCEPTION 'Deleted campus still affected public lookup';
  END IF;
  PERFORM set_config('edugrade.tenant_id',platform,true);
  IF EXISTS(SELECT FROM platform_school_metrics WHERE tenant_id=b.tenant_id)
     OR NOT EXISTS (SELECT FROM platform_school_metrics WHERE tenant_id=a.tenant_id AND school_id=a.school_id) THEN
    RAISE EXCEPTION 'Platform overview did not follow campus removal';
  END IF;
END $$;
