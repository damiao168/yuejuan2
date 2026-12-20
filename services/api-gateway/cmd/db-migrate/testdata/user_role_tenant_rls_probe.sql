SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE role_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
       gen_random_uuid() AS teacher, gen_random_uuid() AS peer,
       gen_random_uuid() AS teacher_role, gen_random_uuid() AS grader_role, gen_random_uuid() AS retired_role,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS token
FROM generate_series(1,2) n;

INSERT INTO public.tenant(id,tenant_id,name,code,status)
SELECT tenant_id,tenant_id,'Synthetic tenant',tenant_id::text,'active' FROM pg_temp.role_fixture;
INSERT INTO public.school(id,tenant_id,name,code,status)
SELECT school_id,tenant_id,'Synthetic school',school_id::text,'active' FROM pg_temp.role_fixture;
INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
SELECT u.id,f.tenant_id,f.school_id,u.name,u.name,'unused','active'
FROM pg_temp.role_fixture f CROSS JOIN LATERAL (VALUES (f.teacher,'teacher'), (f.peer,'peer')) u(id,name);
INSERT INTO public.role(id,tenant_id,code,name,scope_type,deleted_at)
SELECT r.id,f.tenant_id,r.code,r.code,'exam_task',r.deleted
FROM pg_temp.role_fixture f CROSS JOIN LATERAL (VALUES
  (f.teacher_role,'teacher',NULL::timestamptz), (f.grader_role,'grader',NULL), (f.retired_role,'retired',now())
) r(id,code,deleted);

-- 同校同事的有效绑定、本人的已撤销绑定和停用角色都不能出现在本人的会话中。
INSERT INTO public.user_role(tenant_id,user_id,role_id,data_scope,deleted_at)
SELECT f.tenant_id,b.user_id,b.role_id,jsonb_build_object('school_id',f.school_id),b.deleted
FROM pg_temp.role_fixture f CROSS JOIN LATERAL (VALUES
  (f.teacher,f.teacher_role,NULL::timestamptz), (f.peer,f.grader_role,NULL),
  (f.teacher,f.grader_role,now()), (f.teacher,f.retired_role,NULL)
) b(user_id,role_id,deleted);
CREATE TEMP TABLE role_history ON COMMIT PRESERVE ROWS AS
SELECT ur.id,ur.tenant_id,to_jsonb(ur) AS payload
FROM public.user_role ur JOIN pg_temp.role_fixture f USING (tenant_id);

CREATE TEMP TABLE role_tokens ON COMMIT PRESERVE ROWS AS
SELECT f.tenant_id,f.teacher,k.kind,
       CASE k.kind WHEN 'active' THEN f.token WHEN 'short' THEN left(f.token,63)
            ELSE encode(sha256((f.token||k.kind)::bytea),'hex') END AS token
FROM pg_temp.role_fixture f CROSS JOIN (VALUES ('active'),('locked'),('expired'),('revoked'),('stale'),('short')) k(kind);
INSERT INTO public.auth_session(tenant_id,user_id,token_hash,device_id,expires_at,locked_at,revoked_at,security_epoch)
SELECT tenant_id,teacher,token,kind,
       CASE WHEN kind='expired' THEN now()-interval '1 hour' ELSE now()+interval '1 hour' END,
       CASE WHEN kind='locked' THEN now() END, CASE WHEN kind='revoked' THEN now() END,
       CASE WHEN kind='stale' THEN 2 ELSE 1 END
FROM pg_temp.role_tokens;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.role_history) <> 8 OR NOT EXISTS (
    SELECT FROM pg_class WHERE oid='public.user_role'::regclass AND relrowsecurity AND relforcerowsecurity
  ) THEN RAISE EXCEPTION 'Missing historical bindings or forced row security'; END IF;
  IF NOT EXISTS (
    SELECT FROM pg_proc p JOIN pg_roles r ON r.oid=p.proowner
    WHERE p.oid='public.auth_session_user_roles(text,timestamptz,boolean)'::regprocedure
      AND p.prosecdef AND p.proisstrict AND p.provolatile='s'
      AND r.rolname='pg_database_owner' AND NOT r.rolsuper AND NOT r.rolbypassrls
      AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
      AND NOT EXISTS (SELECT FROM aclexplode(p.proacl) a WHERE a.grantee=0 AND a.privilege_type='EXECUTE')
      AND has_function_privilege('edugrade_tenant_runtime',p.oid,'EXECUTE')
  ) OR has_column_privilege('pg_database_owner','public.user_role','id','SELECT')
    OR has_column_privilege('pg_database_owner','public.role','description','SELECT')
    OR has_any_column_privilege('pg_database_owner','public.user_role','INSERT, UPDATE')
    OR has_table_privilege('pg_database_owner','public.user_role','DELETE, TRUNCATE')
    OR has_any_column_privilege('pg_database_owner','public.role','INSERT, UPDATE')
    OR has_table_privilege('pg_database_owner','public.role','DELETE, TRUNCATE') THEN
    RAISE EXCEPTION 'Invalid session role lookup privileges';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.role_fixture, pg_temp.role_tokens, pg_temp.role_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  own pg_temp.role_fixture%ROWTYPE;
  other pg_temp.role_fixture%ROWTYPE;
  item pg_temp.role_history%ROWTYPE;
  credential pg_temp.role_tokens%ROWTYPE;
  scope text;
  actual jsonb;
  allow_locked boolean;
  expected boolean;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
     OR pg_has_role(current_user,'pg_database_owner','MEMBER') OR NOT row_security_active('public.user_role') THEN
    RAISE EXCEPTION 'Binding probe requires a restricted runtime role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.role_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.role_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped','',own.tenant_id::text,other.tenant_id::text,
                               '00000000-0000-0000-0000-000000000001','maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR item IN SELECT * FROM pg_temp.role_history LOOP
      SELECT to_jsonb(ur) INTO actual FROM public.user_role ur WHERE ur.id=item.id;
      IF scope IN ('maintenance',item.tenant_id::text) THEN
        IF actual IS DISTINCT FROM item.payload THEN RAISE EXCEPTION 'Historical binding changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Direct binding read escaped scope'; END IF;
        UPDATE public.user_role SET deleted_at=now() WHERE id=item.id;
        IF FOUND THEN RAISE EXCEPTION 'Binding update escaped scope'; END IF;
        DELETE FROM public.user_role WHERE id=item.id;
        IF FOUND THEN RAISE EXCEPTION 'Binding delete escaped scope'; END IF;
      END IF;
    END LOOP;

    -- 直接调用新函数，不能只靠网关的外层身份查询拦截过期凭据。故意传入过期前的时间。
    FOR credential IN SELECT * FROM pg_temp.role_tokens LOOP
      FOREACH allow_locked IN ARRAY ARRAY[false,true] LOOP
        expected := scope IN ('unscoped',credential.tenant_id::text)
                    AND (credential.kind='active' OR (allow_locked AND credential.kind='locked'));
        SELECT jsonb_agg(to_jsonb(g)) INTO actual
        FROM public.auth_session_user_roles(credential.token,now()-interval '1 day',allow_locked) g;
        IF expected THEN
          IF actual IS DISTINCT FROM (
            SELECT jsonb_build_array(jsonb_build_object('role_id',f.teacher_role,'role_code','teacher',
                   'data_scope',jsonb_build_object('school_id',f.school_id)))
            FROM pg_temp.role_fixture f WHERE f.tenant_id=credential.tenant_id
          ) THEN RAISE EXCEPTION 'Wrong account, role or data scope for % in %', credential.kind, scope; END IF;
        ELSIF actual IS NOT NULL THEN
          RAISE EXCEPTION 'Denied credential % exposed bindings in %', credential.kind, scope;
        END IF;
      END LOOP;
    END LOOP;
    IF EXISTS (SELECT FROM public.auth_session_user_roles(NULL,now(),true))
       OR EXISTS (SELECT FROM public.auth_session_user_roles(own.token,now()+interval '2 hours',true))
       OR current_setting('edugrade.tenant_id') IS DISTINCT FROM scope THEN
      RAISE EXCEPTION 'Invalid credential accepted or caller scope changed';
    END IF;
    IF scope NOT IN ('maintenance',other.tenant_id::text) THEN
      BEGIN
        INSERT INTO public.user_role(tenant_id,user_id,role_id) VALUES(other.tenant_id,other.peer,other.teacher_role);
        RAISE EXCEPTION 'Binding insert escaped scope';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
    END IF;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    UPDATE public.user_role SET tenant_id=other.tenant_id,user_id=other.peer,role_id=other.teacher_role
    WHERE tenant_id=own.tenant_id AND user_id=own.teacher AND role_id=own.teacher_role;
    RAISE EXCEPTION 'Binding moved to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  -- 只撤销绑定，保留会话。同步触发的学校汇总必须看到本租户的角色变化。
  IF (SELECT teacher_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 1 THEN
    RAISE EXCEPTION 'Missing teacher before revocation';
  END IF;
  UPDATE public.user_role SET deleted_at=now()
  WHERE tenant_id=own.tenant_id AND user_id=own.teacher AND role_id=own.teacher_role;
  IF NOT FOUND OR (SELECT teacher_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 0
     OR current_setting('edugrade.tenant_id') IS DISTINCT FROM own.tenant_id::text THEN
    RAISE EXCEPTION 'Revocation or tenant-local metrics refresh failed';
  END IF;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  IF NOT EXISTS (SELECT FROM public.auth_session_identity(own.token,now(),false))
     OR EXISTS (SELECT FROM public.auth_session_user_roles(own.token,now(),false))
     OR (SELECT role_id FROM public.auth_session_user_roles(other.token,now(),false)) IS DISTINCT FROM other.teacher_role THEN
    RAISE EXCEPTION 'Role revocation changed the session or affected the wrong account';
  END IF;
END $$;
