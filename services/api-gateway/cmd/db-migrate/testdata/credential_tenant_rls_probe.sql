SET LOCAL search_path = public, pg_temp;

CREATE TEMP TABLE credential_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS actor,
       gen_random_uuid() AS invited, gen_random_uuid() AS active,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS activation,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS recovery
FROM generate_series(1,2) AS n;

INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic credential tenant','active' FROM pg_temp.credential_fixture;
INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT u.id,f.tenant_id,u.name,u.name,'unused',u.status
FROM pg_temp.credential_fixture f CROSS JOIN LATERAL (VALUES
  (f.actor,'operator','active'),(f.invited,'invited','invited'),(f.active,'active','active')
) AS u(id,name,status);

INSERT INTO public.auth_activation(tenant_id,user_id,token_hash,expires_at)
SELECT tenant_id,invited,activation,now()+interval '2 hours' FROM pg_temp.credential_fixture;
INSERT INTO public.auth_recovery(tenant_id,user_id,token_hash,expires_at,created_by)
SELECT tenant_id,active,recovery,now()+interval '2 hours',actor FROM pg_temp.credential_fixture;
CREATE TEMP TABLE credential_history ON COMMIT PRESERVE ROWS AS
SELECT 'auth_activation'::text AS relation, a.id, a.tenant_id, to_jsonb(a) AS payload
FROM public.auth_activation a JOIN pg_temp.credential_fixture f USING(tenant_id)
UNION ALL
SELECT 'auth_recovery',r.id,r.tenant_id,to_jsonb(r)
FROM public.auth_recovery r JOIN pg_temp.credential_fixture f USING(tenant_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.credential_history) <> 4
    OR (SELECT count(*) FROM pg_class WHERE oid IN ('public.auth_activation'::regclass,'public.auth_recovery'::regclass)
        AND relrowsecurity AND relforcerowsecurity) <> 2 THEN
    RAISE EXCEPTION 'Missing historical tokens or forced tenant policies';
  END IF;
  IF (SELECT count(*) FROM pg_proc p JOIN pg_roles r ON p.proowner=r.oid
      WHERE p.oid IN ('public.auth_activation_tenant(text)'::regprocedure,'public.auth_recovery_tenant(text)'::regprocedure)
      AND p.prosecdef AND p.proisstrict AND r.rolname='pg_database_owner' AND NOT r.rolsuper AND NOT r.rolbypassrls
      AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
      AND NOT EXISTS (SELECT FROM aclexplode(p.proacl) grant_record
                      WHERE grant_record.grantee=0 AND grant_record.privilege_type='EXECUTE')) <> 2 THEN
    RAISE EXCEPTION 'Invalid credential lookup privileges or search path';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.credential_fixture, pg_temp.credential_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  own pg_temp.credential_fixture%ROWTYPE;
  other pg_temp.credential_fixture%ROWTYPE;
  item pg_temp.credential_history%ROWTYPE;
  before_scope text;
  actual jsonb;
  changed bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
     OR pg_has_role(current_user,'pg_database_owner','MEMBER')
     OR NOT row_security_active('public.auth_activation') OR NOT row_security_active('public.auth_recovery') THEN
    RAISE EXCEPTION 'Test must run without bypass privileges';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.credential_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.credential_fixture WHERE n=2;

  -- 预登录入口只能按用途与哈希返回租户，不能让下一次无条件读表看见令牌。
  FOREACH before_scope IN ARRAY ARRAY['unscoped','',own.tenant_id::text,other.tenant_id::text,'maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',before_scope,true);
    IF before_scope IN ('unscoped','',own.tenant_id::text) THEN
      IF (SELECT tenant_id FROM public.auth_activation_tenant(own.activation)) IS DISTINCT FROM own.tenant_id
         OR (SELECT tenant_id FROM public.auth_recovery_tenant(own.recovery)) IS DISTINCT FROM own.tenant_id THEN
        RAISE EXCEPTION 'Valid credential failed to identify its tenant';
      END IF;
    ELSIF EXISTS(SELECT FROM public.auth_activation_tenant(own.activation))
       OR EXISTS(SELECT FROM public.auth_recovery_tenant(own.recovery)) THEN
      RAISE EXCEPTION 'Credential lookup overrode an unrelated scope';
    END IF;
    IF EXISTS (SELECT FROM public.auth_activation_tenant(own.recovery))
       OR EXISTS (SELECT FROM public.auth_recovery_tenant(own.activation))
       OR EXISTS (SELECT FROM public.auth_activation_tenant(repeat('0',64)))
       OR EXISTS (SELECT FROM public.auth_recovery_tenant(NULL))
       OR current_setting('edugrade.tenant_id') IS DISTINCT FROM before_scope THEN
      RAISE EXCEPTION 'Credential lookup mixed scopes or token purposes';
    END IF;
    FOR item IN SELECT * FROM pg_temp.credential_history LOOP
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1', item.relation) INTO actual USING item.id;
      IF before_scope IN ('maintenance',item.tenant_id::text) THEN
        IF actual IS DISTINCT FROM item.payload THEN RAISE EXCEPTION 'Unexpected credential change'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected credential visibility'; END IF;
        EXECUTE format('UPDATE public.%I SET used_at=now() WHERE id=$1',item.relation) USING item.id;
        GET DIAGNOSTICS changed=ROW_COUNT;
        IF changed<>0 THEN RAISE EXCEPTION 'Updated a credential outside its tenant'; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',item.relation) USING item.id;
        GET DIAGNOSTICS changed=ROW_COUNT;
        IF changed<>0 THEN RAISE EXCEPTION 'Deleted a credential outside its tenant'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    INSERT INTO public.auth_activation(tenant_id,user_id,token_hash,expires_at)
      VALUES(other.tenant_id,other.invited,repeat('c',64),now()+interval '1 hour');
    RAISE EXCEPTION 'Inserted activation into another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.auth_recovery(tenant_id,user_id,token_hash,expires_at,created_by)
      VALUES(other.tenant_id,other.active,repeat('d',64),now()+interval '1 hour',other.actor);
    RAISE EXCEPTION 'Inserted recovery into another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  UPDATE public.auth_activation SET used_at=now() WHERE token_hash=own.activation;
  IF NOT FOUND THEN RAISE EXCEPTION 'Owner could not consume activation'; END IF;
  UPDATE public.auth_recovery SET used_at=now() WHERE token_hash=own.recovery;
  IF NOT FOUND THEN RAISE EXCEPTION 'Owner could not consume recovery'; END IF;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  IF EXISTS (SELECT FROM public.auth_activation_tenant(own.activation))
    OR EXISTS (SELECT FROM public.auth_recovery_tenant(own.recovery))
    OR (SELECT tenant_id FROM public.auth_activation_tenant(other.activation)) IS DISTINCT FROM other.tenant_id
    OR (SELECT tenant_id FROM public.auth_recovery_tenant(other.recovery)) IS DISTINCT FROM other.tenant_id THEN
    RAISE EXCEPTION 'Used credential reusable or foreign credential lost';
  END IF;
END $$;
