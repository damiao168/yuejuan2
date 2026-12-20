SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.page_registration_correction'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (SELECT count(*) FROM pg_temp.page_registration_correction_history)<>2 THEN
    RAISE EXCEPTION 'Expected forced tenant policy and two historical correction rows';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.page_registration_correction_fixture,pg_temp.page_registration_correction_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.page_registration_correction_fixture%ROWTYPE;
  other pg_temp.page_registration_correction_fixture%ROWTYPE;
  history pg_temp.page_registration_correction_history%ROWTYPE;
  scope text;
  actual jsonb;
  affected int;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use a restricted runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.page_registration_correction_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.page_registration_correction_fixture WHERE n=2;

  -- 同一会话切换租户和维护作用域。平台身份和无作用域连接均不能读取其他租户的预览。
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text,other.tenant_id::text,'unscoped',
    '00000000-0000-0000-0000-000000000001','maintenance',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.page_registration_correction_history LOOP
      SELECT to_jsonb(c) INTO actual FROM public.page_registration_correction c WHERE c.id=history.correction_id;
      IF scope='maintenance' OR scope=history.tenant_id::text THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical correction was changed or hidden in scope %',scope;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Foreign correction was visible in scope %',scope; END IF;
        UPDATE public.page_registration_correction SET revision=revision+1 WHERE id=history.correction_id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign correction was updated in scope %',scope; END IF;
        DELETE FROM public.page_registration_correction WHERE id=history.correction_id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign correction was deleted in scope %',scope; END IF;
      END IF;
    END LOOP;
  END LOOP;

  UPDATE public.page_registration_correction SET revision=revision+1 WHERE id=own.correction_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected own correction update'; END IF;

  -- 外键都属于另一租户，终态也不占用草稿唯一键。拒绝必须来自写入策略。
  BEGIN
    INSERT INTO public.page_registration_correction(tenant_id,capture_page_id,base_registration_run_id,source_page_revision,
      template_id,template_content_hash,page_no,source_points,template_points,status,points_hash,created_by,expires_at)
    VALUES(other.tenant_id,other.capture_page_id,other.run_id,1,other.template_id,repeat('c',64),1,
      other.points,other.points,'failed',repeat('d',64),other.user_id,now()+interval '15 minutes');
    RAISE EXCEPTION 'Foreign correction insert unexpectedly succeeded';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
END $$;
