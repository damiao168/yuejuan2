CREATE ROLE phase022_000262_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000262_login;
GRANT SELECT ON pg_temp.print_ledger_history TO edugrade_tenant_runtime;

SET LOCAL SESSION AUTHORIZATION phase022_000262_login;
SET LOCAL ROLE edugrade_tenant_runtime;
SET LOCAL edugrade.tenant_id = 'unscoped';

DO $$
DECLARE
  home pg_temp.print_ledger_history%ROWTYPE;
  other pg_temp.print_ledger_history%ROWTYPE;
  table_name TEXT;
  touched INTEGER;
  seen INTEGER;
  row_data JSONB;
  history_id UUID;
BEGIN
  IF session_user <> 'phase022_000262_login' OR current_user <> 'edugrade_tenant_runtime'
     OR NOT EXISTS (
       SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = session_user AND NOT rolsuper AND NOT rolbypassrls
     ) THEN
    RAISE EXCEPTION 'print isolation must execute as the restricted login and runtime role';
  END IF;
  SELECT * INTO STRICT home FROM pg_temp.print_ledger_history WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.print_ledger_history WHERE n=2;

  FOREACH table_name IN ARRAY ARRAY['answer_sheet_print_batch', 'answer_sheet_print_sheet', 'answer_sheet_print_page'] LOOP
    PERFORM set_config('edugrade.tenant_id', 'unscoped', true);
    EXECUTE format('SELECT count(*) FROM public.%I', table_name) INTO seen;
    IF seen <> 0 THEN
      RAISE EXCEPTION 'unscoped runtime saw % rows in %', seen, table_name;
    END IF;
    EXECUTE format('DELETE FROM public.%I WHERE tenant_id=$1', table_name) USING home.tenant_id;
    GET DIAGNOSTICS touched = ROW_COUNT;
    IF touched <> 0 THEN
      RAISE EXCEPTION 'unscoped runtime deleted rows in %', table_name;
    END IF;

    -- 另一租户的写入候选使用独立键，避免把其他约束异常误判为 RLS 拒绝。
    CASE table_name
      WHEN 'answer_sheet_print_batch' THEN
        history_id := other.batch_id;
        row_data := other.batch_payload || jsonb_build_object('id', gen_random_uuid(), 'idempotency_key', 'new-issue');
      WHEN 'answer_sheet_print_sheet' THEN
        history_id := other.sheet_id;
        row_data := other.sheet_payload || jsonb_build_object('id', gen_random_uuid(), 'ordinal', 2);
      WHEN 'answer_sheet_print_page' THEN
        history_id := other.page_id;
        row_data := other.page_payload || jsonb_build_object('id', gen_random_uuid(), 'page_no', 2, 'barcode_value', 'synthetic-other');
    END CASE;
    PERFORM set_config('edugrade.tenant_id', home.tenant_id::text, true);
    EXECUTE format('SELECT count(*) FROM public.%I', table_name) INTO seen;
    IF seen <> 1 THEN
      RAISE EXCEPTION 'tenant scope in % produced % rows', table_name, seen;
    END IF;
    EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE id=$1', table_name) USING history_id;
    GET DIAGNOSTICS touched = ROW_COUNT;
    IF touched <> 0 THEN
      RAISE EXCEPTION 'tenant scope updated cross-tenant record in %', table_name;
    END IF;
    BEGIN
      EXECUTE format('INSERT INTO public.%1$I SELECT (jsonb_populate_record(NULL::public.%1$I, $1)).*', table_name)
        USING row_data;
      RAISE EXCEPTION 'tenant scope inserted cross-tenant record in %', table_name;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE '%row-level security policy%' THEN RAISE; END IF;
    END;
    EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE tenant_id=$1', table_name) USING home.tenant_id;
    GET DIAGNOSTICS touched = ROW_COUNT;
    IF touched <> 1 THEN
      RAISE EXCEPTION 'tenant scope cannot update its own record in %', table_name;
    END IF;

    PERFORM set_config('edugrade.tenant_id', 'maintenance', true);
    EXECUTE format('SELECT count(*) FROM public.%I', table_name) INTO seen;
    IF seen <> 2 THEN
      RAISE EXCEPTION 'maintenance cannot read both tenants in %', table_name;
    END IF;
  END LOOP;

  -- 全行比对包含发行时间、原版条码和历史导出作业。读取的组合键与打印包台账一致。
  IF (SELECT count(*) FROM pg_temp.print_ledger_history AS h
      JOIN public.answer_sheet_print_batch AS b ON (b.tenant_id, b.id)=(h.tenant_id,h.batch_id)
      JOIN public.answer_sheet_print_sheet AS s ON (s.tenant_id,s.print_batch_id,s.id)=(h.tenant_id,b.id,h.sheet_id)
      JOIN public.answer_sheet_print_page AS p ON (p.tenant_id,p.print_sheet_id,p.id)=(h.tenant_id,s.id,h.page_id)
      JOIN public.export_job AS j ON (j.tenant_id,j.id,j.task_id)=(h.tenant_id,h.export_id,h.task_id)
      WHERE to_jsonb(b)=h.batch_payload AND to_jsonb(s)=h.sheet_payload AND to_jsonb(p)=h.page_payload
        AND to_jsonb(j)=h.export_payload) <> 2 THEN
    RAISE EXCEPTION 'upgrade changed historical print or export rows';
  END IF;

  PERFORM set_config('edugrade.tenant_id', other.tenant_id::text, true);
  IF (SELECT count(*) FROM public.export_job j
      JOIN public.agent_worker_task t ON (t.tenant_id,t.id)=(j.tenant_id,j.task_id)
      JOIN public.answer_sheet_print_batch b ON (b.tenant_id,b.id)=(j.tenant_id,(j.parameters->>'print_batch_id')::uuid)
      JOIN public.answer_sheet_print_sheet s ON (s.tenant_id,s.print_batch_id)=(b.tenant_id,b.id)
      JOIN public.answer_sheet_print_page p ON (p.tenant_id,p.print_sheet_id)=(s.tenant_id,s.id)
      WHERE j.id=other.export_id AND t.status='queued' AND t.queue_name='print-package') <> 1 THEN
    RAISE EXCEPTION 'print worker cannot load historical job and ledger under the claimed tenant';
  END IF;
END;
$$;
