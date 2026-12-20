SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['capture_batch','capture_file','capture_page','capture_operation'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=to_regclass('public.'||target) AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.capture_material_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Expected forced tenant policy and two historical rows on %',target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.capture_material_fixture,pg_temp.capture_material_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.capture_material_fixture%ROWTYPE;
  other pg_temp.capture_material_fixture%ROWTYPE;
  history pg_temp.capture_material_history%ROWTYPE;
  scope text;
  actual jsonb;
  affected int;
  statement text;
BEGIN
  IF session_user<>'phase022_release_rls_probe' OR current_user<>'edugrade_tenant_runtime'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (session_user,current_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use a restricted runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.capture_material_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.capture_material_fixture WHERE n=2;

  -- 比较迁移前保存的行。维护可以巡视两个租户，普通连接无法更新或删除看不到的材料。
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text,other.tenant_id::text,'unscoped',
    '00000000-0000-0000-0000-000000000001','maintenance',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.capture_material_history LOOP
      EXECUTE format('SELECT to_jsonb(m) FROM public.%I m WHERE id=$1',history.table_name) INTO actual USING history.id;
      IF scope='maintenance' OR scope=history.tenant_id::text THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical % row changed or was hidden in scope %',history.table_name,scope;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Foreign % row visible in scope %',history.table_name,scope; END IF;
        EXECUTE format('UPDATE public.%I SET created_at=created_at WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign % row updated',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign % row deleted',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  FOR history IN SELECT * FROM pg_temp.capture_material_history WHERE tenant_id=own.tenant_id LOOP
    EXECUTE format('UPDATE public.%I SET created_at=created_at WHERE id=$1',history.table_name) USING history.id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected own % update',history.table_name; END IF;
  END LOOP;

  -- 文件引用触发器先于行策略。外租户探针传空资产，切到目标租户后带真实资产验证完整写入。
  FOREACH statement IN ARRAY ARRAY[
    'INSERT INTO public.capture_batch(tenant_id,exam_id,name,source_type,operator_id)
     VALUES($1,$2,''Synthetic extra batch'',''web_upload'',$3)',
    'INSERT INTO public.capture_file(tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,idempotency_key,uploaded_by)
     VALUES($1,$4,$5,''sample.pdf'',''application/pdf'',repeat(''a'',64),500,''synthetic-extra-file'',$3)',
    'INSERT INTO public.capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,sequence_no,decoded_file_asset_id)
     VALUES($1,$4,$6,2,2,$7)',
    'INSERT INTO public.capture_operation(tenant_id,capture_batch_id,operation,target_type,target_id,actor_id)
     VALUES($1,$4,''rotate'',''capture_page'',$8,$3)'
  ] LOOP
    PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
    BEGIN
      EXECUTE statement USING other.tenant_id,other.exam_id,other.user_id,other.batch_id,NULL::uuid,other.file_id,NULL::uuid,other.capture_page_id;
      RAISE EXCEPTION 'Foreign capture material insert unexpectedly succeeded';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
    PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
    EXECUTE statement USING other.tenant_id,other.exam_id,other.user_id,other.batch_id,other.source_asset_id,other.file_id,other.output_asset_id,other.capture_page_id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected tenant capture material insert'; END IF;
  END LOOP;
END $$;
