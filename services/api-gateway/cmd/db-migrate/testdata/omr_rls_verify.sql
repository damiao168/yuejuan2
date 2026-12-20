SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.omr_rls_history) <> 8 THEN
    RAISE EXCEPTION 'Expected four historical OMR rows per tenant';
  END IF;
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.omr_rls_history LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid=t.oid
      WHERE t.oid=to_regclass(format('public.%I', target))
        AND t.relrowsecurity AND t.relforcerowsecurity AND p.polcmd='*'
        AND p.polname='edugrade_tenant_isolation'
        AND pg_get_expr(p.polqual, p.polrelid) LIKE '%edugrade_tenant_matches(tenant_id)%'
        AND pg_get_expr(p.polwithcheck, p.polrelid) LIKE '%edugrade_tenant_matches(tenant_id)%'
    ) THEN
      RAISE EXCEPTION 'Missing forced tenant policy for %', target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_000263_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000263_login;
GRANT SELECT ON pg_temp.omr_rls_fixture, pg_temp.omr_rls_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_000263_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  scope text;
  target pg_temp.omr_rls_history%ROWTYPE;
  f pg_temp.omr_rls_fixture%ROWTYPE;
  actual jsonb;
  expected boolean;
  affected bigint;
  other_tenant uuid;
  insert_sql text;
  insert_payload jsonb;
  file_ref_column text;
  visible_jobs bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000263_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  -- 同一连接依次读取两租户、维护及空作用域。移交或结束时不得沿用前一个租户。
  FOREACH scope IN ARRAY ARRAY['unscoped',
    (SELECT tenant_id::text FROM pg_temp.omr_rls_fixture WHERE n=1),
    (SELECT tenant_id::text FROM pg_temp.omr_rls_fixture WHERE n=2), 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.omr_rls_history ORDER BY n, table_name LOOP
      expected := scope IN (target.tenant_id::text, 'maintenance');
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I AS row_data WHERE id=$1', target.table_name)
        INTO actual USING target.id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN target.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected historical row in % at scope %', target.table_name, quote_literal(scope);
      END IF;
      EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE id=$1', target.table_name) USING target.id;
      GET DIAGNOSTICS affected = ROW_COUNT;
      IF affected <> expected::integer THEN
        RAISE EXCEPTION 'Unexpected historical row update in % at scope %', target.table_name, quote_literal(scope);
      END IF;
      insert_sql := format('INSERT INTO public.%1$I SELECT (jsonb_populate_record(NULL::public.%1$I, $1)).*',
        target.table_name);
      insert_payload := target.payload || target.write_patch || jsonb_build_object('id', target.write_id);
      file_ref_column := CASE target.table_name
        WHEN 'omr_run' THEN 'crop_file_asset_id'
        WHEN 'omr_calibration_session' THEN 'reference_file_asset_id'
      END;
      IF expected THEN
        EXECUTE insert_sql USING insert_payload;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1', target.table_name) USING target.write_id;
      ELSE
        EXECUTE format('DELETE FROM public.%I WHERE id=$1', target.table_name) USING target.id;
      END IF;
      GET DIAGNOSTICS affected = ROW_COUNT;
      IF affected <> expected::integer THEN
        RAISE EXCEPTION 'Unexpected row delete in % at scope %', target.table_name, quote_literal(scope);
      END IF;
      IF NOT expected THEN
        BEGIN
          EXECUTE insert_sql USING insert_payload;
          RAISE EXCEPTION 'Inserted outside tenant scope in %', target.table_name;
        EXCEPTION
          WHEN insufficient_privilege THEN NULL;
          WHEN check_violation THEN
            IF file_ref_column IS NULL OR SQLERRM <> 'file reference requires active evidence' THEN
              RAISE;
            END IF;
        END;
        -- 文件引用触发器先于 WITH CHECK，且在空引用时跳过。另用空引用验证策略先于非空约束拒绝。
        IF file_ref_column IS NOT NULL THEN
          BEGIN
            EXECUTE insert_sql USING insert_payload - file_ref_column;
            RAISE EXCEPTION 'Insert policy allowed a row outside tenant scope in %', target.table_name;
          EXCEPTION WHEN insufficient_privilege THEN
            NULL;
          END;
        END IF;
      ELSIF scope <> 'maintenance' THEN
        SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.omr_rls_fixture WHERE n<>target.n;
        BEGIN
          EXECUTE format('UPDATE public.%I SET tenant_id=$2 WHERE id=$1', target.table_name) USING target.id, other_tenant;
          RAISE EXCEPTION 'Moved row outside tenant scope in %', target.table_name;
        EXCEPTION
          WHEN insufficient_privilege THEN NULL;
          WHEN check_violation THEN
            IF file_ref_column IS NULL OR SQLERRM <> 'file reference requires active evidence' THEN
              RAISE;
            END IF;
        END;
        IF file_ref_column IS NOT NULL THEN
          BEGIN
            EXECUTE format('UPDATE public.%I SET tenant_id=$2, %I=NULL WHERE id=$1', target.table_name, file_ref_column)
              USING target.id, other_tenant;
            RAISE EXCEPTION 'Update policy allowed a row outside tenant scope in %', target.table_name;
          EXCEPTION WHEN insufficient_privilege THEN
            NULL;
          END;
        END IF;
      END IF;
    END LOOP;

    -- 后台汇总连接工作任务和当前 OMR 运行。没有租户作用域时，即使任务可见也不能读该运行。
    SELECT count(*) INTO visible_jobs
    FROM public.agent_worker_task task JOIN public.omr_run run
      ON (run.tenant_id, run.id, run.runtime_task_id)=(task.tenant_id, task.source_id, task.id)
    JOIN pg_temp.omr_rls_fixture fixture ON fixture.task_id=task.id
    WHERE task.source_type='omr_run' AND run.status='processing';
    IF visible_jobs <> (CASE WHEN scope='maintenance' THEN 2 WHEN scope IN ('', 'unscoped') THEN 0 ELSE 1 END) THEN
      RAISE EXCEPTION 'Unexpected visible OMR jobs at scope %', quote_literal(scope);
    END IF;
  END LOOP;

  -- Worker 入口先核对任务、租约和来源，再由任务派生作用域。这里用本库的有效任务重现数据库侧边界。
  SELECT * INTO STRICT f FROM pg_temp.omr_rls_fixture WHERE n=1;
  SELECT task.tenant_id INTO STRICT other_tenant
  FROM public.agent_worker_task task
  WHERE task.id=f.task_id AND task.source_type='omr_run' AND task.source_id=f.omr_id
    AND task.status='leased' AND task.lease_token=f.task_id::text AND task.lease_expires_at>now();
  PERFORM set_config('edugrade.tenant_id', other_tenant::text, true);
  UPDATE public.omr_run SET status='completed', decision='selected', selected_options='["A"]', completed_at=now()
  WHERE id IN (SELECT omr_id FROM pg_temp.omr_rls_fixture);
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 OR NOT EXISTS (SELECT FROM public.omr_run WHERE id=f.omr_id AND status='completed') THEN
    RAISE EXCEPTION 'Authorized job scope did not complete exactly its own run';
  END IF;

  UPDATE public.omr_calibration_case SET expected_options='["A"]', matches=true, labeled_by=f.actor_id, labeled_at=now()
  WHERE id IN (SELECT case_id FROM pg_temp.omr_rls_fixture);
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN
    RAISE EXCEPTION 'Calibration labeling escaped the tenant scope';
  END IF;
  PERFORM set_config('edugrade.tenant_id', 'maintenance', true);
  IF (SELECT count(*) FROM public.omr_run r JOIN pg_temp.omr_rls_fixture fixture ON fixture.omr_id=r.id
      WHERE r.status='processing' AND fixture.n=2) <> 1 THEN
    RAISE EXCEPTION 'Completion modified the unrelated tenant';
  END IF;
  RAISE NOTICE 'Verified historical OMR rows, two runtime tenants, explicit maintenance and scoped job writes';
END $$;

RESET SESSION AUTHORIZATION;
CREATE ROLE phase022_000263_definer NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO phase022_000263_definer;
GRANT SELECT ON public.omr_run, public.answer_segment, public.submission, public.exam TO phase022_000263_definer;
GRANT INSERT ON public.audit_log_scope TO phase022_000263_definer;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid), public.resolve_audit_target_scope(uuid, text, uuid)
TO phase022_000263_definer;
ALTER FUNCTION public.project_audit_log_scope() OWNER TO phase022_000263_definer;
SET LOCAL SESSION AUTHORIZATION phase022_000263_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.omr_rls_fixture%ROWTYPE;
  audit_id_written uuid;
  scope text;
BEGIN
  -- 当前审计触发器先从识别运行向上解析答题片段、答卷和考试，再恢复传入作用域。
  FOR f IN SELECT * FROM pg_temp.omr_rls_fixture ORDER BY n LOOP
    SELECT tenant_id::text INTO STRICT scope FROM pg_temp.omr_rls_fixture WHERE n<>f.n;
    PERFORM set_config('edugrade.tenant_id', scope, true);
    audit_id_written := gen_random_uuid();
    INSERT INTO public.audit_log (id, tenant_id, action, target_type, target_id)
    VALUES (audit_id_written, f.tenant_id, 'synthetic.omr-projection', 'omr_run', f.omr_id);
    IF current_setting('edugrade.tenant_id', true) IS DISTINCT FROM scope
      OR EXISTS (SELECT FROM public.audit_log_scope WHERE audit_id=audit_id_written) THEN
      RAISE EXCEPTION 'Audit projector leaked or did not restore the incoming scope';
    END IF;
    PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
    IF NOT EXISTS (SELECT FROM public.audit_log_scope WHERE audit_id=audit_id_written
      AND tenant_id=f.tenant_id AND school_id=f.school_id AND exam_id=f.exam_id) THEN
      RAISE EXCEPTION 'OMR school audit projection did not resolve its original tenant';
    END IF;
  END LOOP;
  RAISE NOTICE 'Verified OMR audit projection under its non-bypass function owner';
END $$;

RESET SESSION AUTHORIZATION;
