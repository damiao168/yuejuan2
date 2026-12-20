SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['paper_import_job','paper_import_run','paper_import_source'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=to_regclass('public.'||target) AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) THEN RAISE EXCEPTION 'Missing forced tenant policy on %',target; END IF;
  END LOOP;
  IF (SELECT count(*) FROM pg_temp.paper_import_workflow_history)<>8 THEN
    RAISE EXCEPTION 'Expected historical jobs, generations and sources';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.paper_import_workflow_fixture,pg_temp.paper_import_workflow_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.paper_import_workflow_fixture%ROWTYPE;
  other pg_temp.paper_import_workflow_fixture%ROWTYPE;
  history pg_temp.paper_import_workflow_history%ROWTYPE;
  scope text;
  actual jsonb;
  affected int;
  statement text;
BEGIN
  IF session_user<>'phase022_release_rls_probe' OR current_user<>'edugrade_tenant_runtime'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (session_user,current_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use a restricted runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.paper_import_workflow_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.paper_import_workflow_fixture WHERE n=2;

  -- 同一连接轮换租户。维护可读历史快照，平台业务身份和无租户连接没有共享读权限。
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text,other.tenant_id::text,'unscoped',
    '00000000-0000-0000-0000-000000000001','maintenance',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.paper_import_workflow_history LOOP
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I row_data WHERE id=$1',history.table_name)
        INTO actual USING history.id;
      IF scope='maintenance' OR scope=history.tenant_id::text THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical % row changed in scope %',history.table_name,scope;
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

  FOR history IN SELECT * FROM pg_temp.paper_import_workflow_history WHERE tenant_id=own.tenant_id LOOP
    EXECUTE format('UPDATE public.%I SET updated_at=now() WHERE id=$1',history.table_name) USING history.id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected own % update',history.table_name; END IF;
  END LOOP;

  -- 文件引用校验在 RLS 之前执行。跨租户探针传空文件引用，使拒绝来自行策略；
  -- 换到目标租户后使用实际文件重试，来源用软删状态避开活跃唯一键。
  FOREACH statement IN ARRAY ARRAY[
    'INSERT INTO public.paper_import_job(tenant_id,exam_id,status,created_by) VALUES($1,$2,''processing'',$3)',
    'INSERT INTO public.paper_import_run(tenant_id,paper_import_id,generation,command_id,command_type,actor_id,source_revision,status,dispatch_status,command_request_hash)
     VALUES($1,$4,99,''foreign-command'',''create'',$3,''synthetic'',''processing'',''pending'',repeat(''d'',64))',
    'INSERT INTO public.paper_import_source(tenant_id,paper_import_id,file_asset_id,document_index,deleted_at) VALUES($1,$4,$5,0,now())'
  ] LOOP
    PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
    BEGIN
      EXECUTE statement USING other.tenant_id,other.exam_id,other.actor_id,other.job_id,NULL::uuid;
      RAISE EXCEPTION 'Foreign import workflow insert unexpectedly succeeded';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
    PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
    EXECUTE statement USING other.tenant_id,other.exam_id,other.actor_id,other.job_id,other.source_asset_id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected tenant import workflow insert'; END IF;
  END LOOP;
END $$;
