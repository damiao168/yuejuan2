SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE wechat_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS user_id FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic WeChat tenant','active' FROM pg_temp.wechat_fixture;
INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT user_id,tenant_id,'wechat-user','Synthetic WeChat account','unused','active' FROM pg_temp.wechat_fixture;

-- 同一应用和标识在两租户分别绑定。每个账户还保留一条已删除的旧绑定。
INSERT INTO public.wechat_identity(tenant_id,user_id,app_id,open_id,union_id,deleted_at)
SELECT tenant_id,user_id,'wx-fixture','open-shared','union-shared',deleted_at
FROM pg_temp.wechat_fixture CROSS JOIN (VALUES (now()),(NULL::timestamptz)) AS state(deleted_at);
CREATE TEMP TABLE wechat_history ON COMMIT PRESERVE ROWS AS
SELECT w.id,w.tenant_id,to_jsonb(w) AS payload
FROM public.wechat_identity w JOIN pg_temp.wechat_fixture f USING (tenant_id,user_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.wechat_history)<>4 OR NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.wechat_identity'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) THEN RAISE EXCEPTION 'Missing historical WeChat bindings or forced tenant policy'; END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.wechat_fixture,pg_temp.wechat_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.wechat_fixture%ROWTYPE;
  other pg_temp.wechat_fixture%ROWTYPE;
  history pg_temp.wechat_history%ROWTYPE;
  scope text;
  actual jsonb;
  inserted uuid;
  failed_constraint text;
BEGIN
  IF session_user<>'phase022_release_rls_probe' OR current_user<>'edugrade_tenant_runtime'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'WeChat test requires a non-bypass application identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.wechat_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.wechat_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped',own.tenant_id::text,other.tenant_id::text,
      '00000000-0000-0000-0000-000000000001','maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.wechat_history LOOP
      SELECT to_jsonb(w) INTO actual FROM public.wechat_identity w WHERE w.id=history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical WeChat binding changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Foreign WeChat identity visible'; END IF;
        UPDATE public.wechat_identity SET deleted_at=now() WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Foreign WeChat binding updated'; END IF;
        DELETE FROM public.wechat_identity WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Foreign WeChat binding deleted'; END IF;
      END IF;
    END LOOP;
    IF scope NOT IN (own.tenant_id::text,'maintenance') THEN
      BEGIN
        INSERT INTO public.wechat_identity(tenant_id,user_id,app_id,open_id)
        VALUES(own.tenant_id,own.user_id,'wx-foreign','open-foreign');
        RAISE EXCEPTION 'Out-of-scope WeChat insert allowed';
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
    END IF;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  INSERT INTO public.wechat_identity(tenant_id,user_id,app_id,open_id)
  VALUES(own.tenant_id,own.user_id,'wx-new','open-new') RETURNING id INTO STRICT inserted;
  -- 同时改成另一租户的有效账户，避免现有同租户外键先报错，掩盖 WITH CHECK 缺失。
  BEGIN
    UPDATE public.wechat_identity SET tenant_id=other.tenant_id,user_id=other.user_id WHERE id=inserted;
    RAISE EXCEPTION 'WeChat binding moved across tenants';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.wechat_identity(tenant_id,user_id,app_id,open_id)
    VALUES(own.tenant_id,other.user_id,'wx-mismatch','open-mismatch');
    RAISE EXCEPTION 'WeChat binding accepted a mismatched account';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS failed_constraint=CONSTRAINT_NAME;
    IF failed_constraint<>'fk_wechat_identity_user_tenant' THEN RAISE; END IF;
  END;
  UPDATE public.wechat_identity SET deleted_at=now() WHERE id=inserted AND user_id=own.user_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected same-tenant soft delete after rejected writes'; END IF;
END $$;
