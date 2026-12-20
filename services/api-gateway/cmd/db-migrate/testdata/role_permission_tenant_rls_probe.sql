SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE rbac_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
       gen_random_uuid() AS actor, gen_random_uuid() AS peer,
       gen_random_uuid() AS teacher, gen_random_uuid() AS grader,
       gen_random_uuid() AS read_id, gen_random_uuid() AS manage_id,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS token
FROM generate_series(1,2) n;

INSERT INTO public.tenant(id,tenant_id,name,code,status)
SELECT tenant_id,tenant_id,'Synthetic tenant',tenant_id::text,'active' FROM pg_temp.rbac_fixture;
INSERT INTO public.school(id,tenant_id,name,code,status)
SELECT school_id,tenant_id,'Synthetic school',school_id::text,'active' FROM pg_temp.rbac_fixture;
INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
SELECT u.id,f.tenant_id,f.school_id,u.name,u.name,'unused','active'
FROM pg_temp.rbac_fixture f CROSS JOIN LATERAL (VALUES (f.actor,'member'),(f.peer,'peer')) u(id,name);

-- 两校使用相同代码和不同数据范围。教师和阅卷人共享一项权限，观察员只有范围，没有权限。
INSERT INTO public.role(id,tenant_id,code,name,scope_type,deleted_at)
SELECT r.id,f.tenant_id,r.code,r.code,'exam_task',r.deleted
FROM pg_temp.rbac_fixture f CROSS JOIN LATERAL (VALUES
  (f.teacher,'teacher',NULL::timestamptz), (f.grader,'grader',NULL), (gen_random_uuid(),'observer',NULL),
  (gen_random_uuid(),'retired',now()), (gen_random_uuid(),'peer',NULL)
) r(id,code,deleted);
INSERT INTO public.permission(id,tenant_id,code,name,resource,action,deleted_at)
SELECT p.id,f.tenant_id,'exam:'||p.action,p.action,'exam',p.action,p.deleted
FROM pg_temp.rbac_fixture f CROSS JOIN LATERAL (VALUES
  (f.read_id,'read',NULL::timestamptz), (f.manage_id,'manage',NULL),
  (gen_random_uuid(),'hidden',NULL), (gen_random_uuid(),'retired',now())
) p(id,action,deleted);
INSERT INTO public.user_role(tenant_id,user_id,role_id,data_scope)
SELECT f.tenant_id,CASE WHEN r.code='peer' THEN f.peer ELSE f.actor END,r.id,
       CASE r.code WHEN 'teacher' THEN jsonb_build_object('school_id',f.school_id)
                   WHEN 'grader' THEN '{"assigned":true}'::jsonb ELSE '{}'::jsonb END
FROM pg_temp.rbac_fixture f JOIN public.role r USING (tenant_id);
-- 隐藏权限只能通过已撤销映射、已停用角色或同校其他账号取得。
INSERT INTO public.role_permission(tenant_id,role_id,permission_id,deleted_at)
SELECT f.tenant_id,r.id,p.id,CASE WHEN r.code='teacher' AND p.code='exam:hidden' THEN now() END
FROM pg_temp.rbac_fixture f JOIN public.role r USING (tenant_id)
JOIN public.permission p ON p.tenant_id=f.tenant_id
WHERE r.code='teacher' OR (r.code='grader' AND p.code='exam:read')
   OR (r.code IN ('retired','peer') AND p.code='exam:hidden');

CREATE TEMP TABLE rbac_history ON COMMIT PRESERVE ROWS AS
SELECT 'role' AS tbl,r.tenant_id,r.id,to_jsonb(r) AS payload FROM public.role r JOIN pg_temp.rbac_fixture f USING (tenant_id)
UNION ALL SELECT 'permission',p.tenant_id,p.id,to_jsonb(p) FROM public.permission p JOIN pg_temp.rbac_fixture f USING (tenant_id)
UNION ALL SELECT 'role_permission',rp.tenant_id,rp.id,to_jsonb(rp) FROM public.role_permission rp JOIN pg_temp.rbac_fixture f USING (tenant_id);

CREATE TEMP TABLE rbac_tokens ON COMMIT PRESERVE ROWS AS
SELECT f.tenant_id,f.school_id,f.actor,k.kind,
       CASE k.kind WHEN 'active' THEN f.token WHEN 'short' THEN left(f.token,63)
            ELSE encode(sha256((f.token||k.kind)::bytea),'hex') END AS token
FROM pg_temp.rbac_fixture f CROSS JOIN (VALUES ('active'),('locked'),('expired'),('revoked'),('stale'),('short')) k(kind);
INSERT INTO public.auth_session(tenant_id,user_id,token_hash,device_id,expires_at,locked_at,revoked_at,security_epoch)
SELECT tenant_id,actor,token,kind,
       CASE WHEN kind='expired' THEN now()-interval '1 hour' ELSE now()+interval '1 hour' END,
       CASE WHEN kind='locked' THEN now() END, CASE WHEN kind='revoked' THEN now() END,
       CASE WHEN kind='stale' THEN 2 ELSE 1 END
FROM pg_temp.rbac_tokens;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.rbac_history) <> 32 OR (
    SELECT count(*) FROM pg_class WHERE oid IN ('public.role'::regclass,'public.permission'::regclass,
      'public.role_permission'::regclass) AND relrowsecurity AND relforcerowsecurity
  ) <> 3 THEN RAISE EXCEPTION 'Missing historical grants or forced row security'; END IF;
  IF to_regprocedure('public.auth_session_user_roles(text,timestamptz,boolean)') IS NOT NULL OR NOT EXISTS (
    SELECT FROM pg_proc p JOIN pg_roles r ON r.oid=p.proowner
    WHERE p.oid='public.auth_session_grants(text,timestamptz,boolean)'::regprocedure
      AND p.prosecdef AND p.proisstrict AND p.provolatile='s'
      AND r.rolname='pg_database_owner' AND NOT r.rolsuper AND NOT r.rolbypassrls
      AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
      AND NOT EXISTS (SELECT FROM aclexplode(p.proacl) a WHERE a.grantee=0 AND a.privilege_type='EXECUTE')
      AND has_function_privilege('edugrade_tenant_runtime',p.oid,'EXECUTE')
  ) THEN RAISE EXCEPTION 'Obsolete lookup or invalid session grants function'; END IF;

  -- 登录只读授权所需的列。开户模板的名称、说明等内容不应通过函数所有者获得。
  IF EXISTS (
    SELECT FROM (VALUES
      ('public.role'::regclass,ARRAY['id','tenant_id','code','deleted_at']),
      ('public.permission'::regclass,ARRAY['id','tenant_id','code','deleted_at']),
      ('public.role_permission'::regclass,ARRAY['tenant_id','role_id','permission_id','deleted_at']),
      ('public.user_role'::regclass,ARRAY['tenant_id','user_id','role_id','data_scope','deleted_at'])
    ) allowed(rel,cols)
    JOIN pg_attribute a ON a.attrelid=allowed.rel AND a.attnum>0 AND NOT a.attisdropped
    WHERE has_column_privilege('pg_database_owner',allowed.rel,a.attnum,'SELECT')
            IS DISTINCT FROM (a.attname::text=ANY(allowed.cols))
       OR has_any_column_privilege('pg_database_owner',allowed.rel,'INSERT, UPDATE')
       OR has_table_privilege('pg_database_owner',allowed.rel,'DELETE, TRUNCATE')
  ) THEN RAISE EXCEPTION 'Session grants owner has unexpected table privileges'; END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.rbac_fixture, pg_temp.rbac_tokens, pg_temp.rbac_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  own pg_temp.rbac_fixture%ROWTYPE;
  other pg_temp.rbac_fixture%ROWTYPE;
  credential pg_temp.rbac_tokens%ROWTYPE;
  scope text;
  relation_name text;
  actual jsonb;
  expected jsonb;
  escaped boolean;
  allow_locked boolean;
  affected bigint;
  result record;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
     OR pg_has_role(current_user,'pg_database_owner','MEMBER') OR NOT row_security_active('public.role')
     OR NOT row_security_active('public.permission') OR NOT row_security_active('public.role_permission') THEN
    RAISE EXCEPTION 'Grant probe requires a restricted runtime role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.rbac_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.rbac_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped','',own.tenant_id::text,other.tenant_id::text,
                               '00000000-0000-0000-0000-000000000001','maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOREACH relation_name IN ARRAY ARRAY['role','permission','role_permission'] LOOP
      -- 先不带租户条件查越界，再逐表比对两校全部旧行，包括软删除记录。
      EXECUTE format('SELECT EXISTS (SELECT FROM public.%I WHERE $1 NOT IN (''maintenance'',tenant_id::text))',
                     relation_name) INTO escaped USING scope;
      EXECUTE format('SELECT jsonb_object_agg(r.id,to_jsonb(r)) FROM public.%I r JOIN pg_temp.rbac_fixture f USING (tenant_id)',
                     relation_name) INTO actual;
      SELECT jsonb_object_agg(h.id,h.payload) INTO expected FROM pg_temp.rbac_history h
      WHERE h.tbl=relation_name AND scope IN ('maintenance',h.tenant_id::text);
      IF escaped OR actual IS DISTINCT FROM expected THEN
        RAISE EXCEPTION 'Visible % rows changed or escaped scope %', relation_name, scope;
      END IF;
      IF scope NOT IN ('maintenance',other.tenant_id::text) THEN
        EXECUTE format('UPDATE public.%I SET deleted_at=now() WHERE tenant_id=$1',relation_name) USING other.tenant_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Cross-tenant update of %', relation_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE tenant_id=$1',relation_name) USING other.tenant_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Cross-tenant delete of %', relation_name; END IF;
      END IF;
    END LOOP;

    -- 无效凭据必须返回零行，不能由最外层聚合变成一行空授权。早于过期时间的请求也不能复活会话。
    FOR credential IN SELECT * FROM pg_temp.rbac_tokens LOOP
      FOREACH allow_locked IN ARRAY ARRAY[false,true] LOOP
        expected := NULL;
        IF scope IN ('unscoped',credential.tenant_id::text)
           AND (credential.kind='active' OR (allow_locked AND credential.kind='locked')) THEN
          expected := jsonb_build_array(jsonb_build_object(
            'roles',ARRAY['grader','observer','teacher'], 'permissions',ARRAY['exam:manage','exam:read'],
            'data_scope',jsonb_build_object('grader','{"assigned":true}'::jsonb,'observer','{}'::jsonb,
                                          'teacher',jsonb_build_object('school_id',credential.school_id))));
        END IF;
        SELECT jsonb_agg(to_jsonb(g)) INTO actual
        FROM public.auth_session_grants(credential.token,now()-interval '1 day',allow_locked) g;
        IF actual IS DISTINCT FROM expected THEN
          RAISE EXCEPTION 'Wrong grant projection for % in % with allow_locked=%', credential.kind, scope, allow_locked;
        END IF;
      END LOOP;
    END LOOP;
    IF EXISTS (SELECT FROM public.auth_session_grants(NULL,now(),true))
       OR EXISTS (SELECT FROM public.auth_session_grants(own.token,now()+interval '2 hours',true))
       OR current_setting('edugrade.tenant_id') IS DISTINCT FROM scope THEN
      RAISE EXCEPTION 'Invalid credential accepted or caller scope changed';
    END IF;
    IF scope NOT IN ('maintenance',other.tenant_id::text) THEN
      BEGIN
        INSERT INTO public.role(tenant_id,code,name,scope_type) VALUES(other.tenant_id,'probe','Probe','exam_task');
        RAISE EXCEPTION 'Cross-tenant role insert';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
      BEGIN
        INSERT INTO public.permission(tenant_id,code,name,resource,action)
        VALUES(other.tenant_id,'exam:probe','Probe','exam','probe');
        RAISE EXCEPTION 'Cross-tenant permission insert';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
      BEGIN
        INSERT INTO public.role_permission(tenant_id,role_id,permission_id)
        VALUES(other.tenant_id,other.grader,other.manage_id);
        RAISE EXCEPTION 'Cross-tenant assignment insert';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
    END IF;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  -- 用无引用的新行和另一校合法的角色、权限组合，避免外键或唯一约束代替 WITH CHECK 拒绝迁移。
  INSERT INTO public.role(tenant_id,code,name,scope_type) VALUES(own.tenant_id,'probe','Probe','exam_task');
  INSERT INTO public.permission(tenant_id,code,name,resource,action) VALUES(own.tenant_id,'exam:probe','Probe','exam','probe');
  BEGIN
    UPDATE public.role SET tenant_id=other.tenant_id WHERE tenant_id=own.tenant_id AND code='probe';
    RAISE EXCEPTION 'Role moved to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    UPDATE public.permission SET tenant_id=other.tenant_id WHERE tenant_id=own.tenant_id AND code='exam:probe';
    RAISE EXCEPTION 'Permission moved to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  INSERT INTO public.role_permission(tenant_id,role_id,permission_id) VALUES(own.tenant_id,own.grader,own.manage_id);
  BEGIN
    UPDATE public.role_permission SET tenant_id=other.tenant_id,role_id=other.grader,permission_id=other.manage_id
    WHERE tenant_id=own.tenant_id AND role_id=own.grader AND permission_id=own.manage_id;
    RAISE EXCEPTION 'Assignment moved to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;

  -- 收回第一条映射时同一权限仍由另一角色授予。停用角色后只保留其余角色和范围。
  UPDATE public.role_permission SET deleted_at=now()
  WHERE tenant_id=own.tenant_id AND role_id=own.teacher AND permission_id=own.manage_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Unable to revoke own assignment'; END IF;
  SELECT * INTO STRICT result FROM public.auth_session_grants(own.token,now(),false);
  IF result.permissions IS DISTINCT FROM ARRAY['exam:manage','exam:read'] THEN
    RAISE EXCEPTION 'Shared permission disappeared early';
  END IF;
  UPDATE public.role SET deleted_at=now() WHERE id=own.grader;
  SELECT * INTO STRICT result FROM public.auth_session_grants(own.token,now(),false);
  IF result.roles IS DISTINCT FROM ARRAY['observer','teacher'] OR result.permissions IS DISTINCT FROM ARRAY['exam:read']
     OR result.data_scope ? 'grader'
     OR (SELECT grader_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 0 THEN
    RAISE EXCEPTION 'Retired role still affects session grants or school metrics';
  END IF;
  UPDATE public.permission SET code='exam:view' WHERE id=own.read_id;
  SELECT * INTO STRICT result FROM public.auth_session_grants(own.token,now(),false);
  IF result.permissions IS DISTINCT FROM ARRAY['exam:view'] THEN RAISE EXCEPTION 'Permission rename missed'; END IF;
  UPDATE public.permission SET deleted_at=now() WHERE id=own.read_id;
  SELECT * INTO STRICT result FROM public.auth_session_grants(own.token,now(),false);
  IF result.permissions IS DISTINCT FROM '{}'::text[] OR result.roles IS DISTINCT FROM ARRAY['observer','teacher'] THEN
    RAISE EXCEPTION 'Removing the last permission must preserve roles';
  END IF;

  -- 会话本身仍有效。失去全部角色应得到恰好一行空授权，另一学校的同名角色不受影响。
  UPDATE public.user_role SET deleted_at=now() WHERE tenant_id=own.tenant_id AND user_id=own.actor;
  PERFORM set_config('edugrade.tenant_id','unscoped',true);
  SELECT * INTO STRICT result FROM public.auth_session_grants(own.token,now(),false);
  IF result.roles IS DISTINCT FROM '{}'::text[] OR result.permissions IS DISTINCT FROM '{}'::text[]
     OR result.data_scope IS DISTINCT FROM '{}'::jsonb THEN RAISE EXCEPTION 'Expected empty grants'; END IF;
  SELECT * INTO STRICT result FROM public.auth_session_grants(other.token,now(),false);
  IF result.roles IS DISTINCT FROM ARRAY['grader','observer','teacher']
     OR result.permissions IS DISTINCT FROM ARRAY['exam:manage','exam:read'] THEN
    RAISE EXCEPTION 'Revocation affected another tenant';
  END IF;
END $$;
