SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['submission_page_quality_run','page_template_match_run','page_registration_run'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=to_regclass('public.'||target) AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.capture_page_processing_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Expected forced tenant policy and two historical rows on %',target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.capture_page_processing_fixture,pg_temp.capture_page_processing_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.capture_page_processing_fixture%ROWTYPE;
  other pg_temp.capture_page_processing_fixture%ROWTYPE;
  history pg_temp.capture_page_processing_history%ROWTYPE;
  scope text;
  actual jsonb;
  affected int;
  statement text;
BEGIN
  IF session_user<>'phase022_release_rls_probe' OR current_user<>'edugrade_tenant_runtime'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (session_user,current_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use a restricted runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.capture_page_processing_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.capture_page_processing_fixture WHERE n=2;

  -- 同一低权限连接轮换租户，只有显式维护作用域能读取两校的完整历史。
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text,other.tenant_id::text,'unscoped',
    '00000000-0000-0000-0000-000000000001','maintenance',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.capture_page_processing_history LOOP
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I row_data WHERE id=$1',history.table_name)
        INTO actual USING history.id;
      IF scope='maintenance' OR scope=history.tenant_id::text THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical % row changed or was hidden in scope %',history.table_name,scope;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Foreign % row visible in scope %',history.table_name,scope; END IF;
        EXECUTE format('UPDATE public.%I SET updated_at=now() WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign % row updated',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign % row deleted',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  FOR history IN SELECT * FROM pg_temp.capture_page_processing_history WHERE tenant_id=own.tenant_id LOOP
    EXECUTE format('UPDATE public.%I SET updated_at=now() WHERE id=$1',history.table_name) USING history.id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected own % update',history.table_name; END IF;
  END LOOP;

  -- 文件引用校验先于 RLS，跨租户探针传空文件引用来定位实际拒绝的策略。
  -- 换到目标租户后带上真实资产写入，确认正常文件引用和其它约束均通过。
  FOREACH statement IN ARRAY ARRAY[
    'INSERT INTO public.submission_page_quality_run(tenant_id,submission_id,submission_page_id,source_file_asset_id,
      source_sha256,profile_name,profile_version,profile_config_hash,metric_schema_version,report_schema_version)
     VALUES($1,$2,$3,$4,repeat(''e'',64),''synthetic-quality'',''v2'',repeat(''d'',64),''fixture-metric-v1'',''fixture-report-v1'')',
    'INSERT INTO public.page_template_match_run(tenant_id,exam_id,capture_page_id,submission_page_id,source_file_asset_id,
      source_sha256,source_page_revision,created_by) VALUES($1,$5,$6,$3,$4,repeat(''b'',64),2,$7)',
    'INSERT INTO public.page_registration_run(tenant_id,capture_page_id,submission_page_id,source_file_asset_id,
      source_sha256,template_id,template_content_hash,page_no,profile_version,processing_status)
     VALUES($1,$6,$3,$4,repeat(''b'',64),$8,repeat(''c'',64),1,''fixture-v2'',''invalidated'')'
  ] LOOP
    PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
    BEGIN
      EXECUTE statement USING other.tenant_id,other.submission_id,other.page_id,NULL::uuid,
        other.exam_id,other.capture_page_id,other.user_id,other.template_id;
      RAISE EXCEPTION 'Foreign page processing insert unexpectedly succeeded';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
    PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
    EXECUTE statement USING other.tenant_id,other.submission_id,other.page_id,other.output_asset_id,
      other.exam_id,other.capture_page_id,other.user_id,other.template_id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected tenant page processing insert'; END IF;
  END LOOP;
END $$;
