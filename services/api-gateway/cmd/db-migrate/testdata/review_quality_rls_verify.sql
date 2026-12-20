SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.review_quality_history) <> 8 THEN
    RAISE EXCEPTION 'Expected four historical review-quality rows per tenant';
  END IF;
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.review_quality_history LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid = t.oid
      WHERE t.oid = to_regclass(format('public.%I', target))
        AND t.relrowsecurity AND t.relforcerowsecurity
        AND p.polname = 'edugrade_tenant_isolation' AND p.polcmd = '*'
        AND pg_get_expr(p.polqual, p.polrelid) LIKE '%edugrade_tenant_matches(tenant_id)%'
        AND pg_get_expr(p.polwithcheck, p.polrelid) LIKE '%edugrade_tenant_matches(tenant_id)%'
    ) THEN
      RAISE EXCEPTION 'Missing forced tenant policy for %', target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_000260_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000260_login;
GRANT SELECT ON pg_temp.review_quality_fixture, pg_temp.review_quality_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_000260_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  target pg_temp.review_quality_history%ROWTYPE;
  f pg_temp.review_quality_fixture%ROWTYPE;
  scope text;
  expected boolean;
  actual jsonb;
  affected bigint;
  open_critical bigint;
  insert_sql text;
  insert_payload jsonb;
  foreign_tenant uuid;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000260_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  -- 在同一连接切换租户和维护标记。最后以空作用域确认没有继承维护权限。
  FOREACH scope IN ARRAY ARRAY['unscoped',
    (SELECT tenant_id::text FROM pg_temp.review_quality_fixture WHERE n = 1),
    (SELECT tenant_id::text FROM pg_temp.review_quality_fixture WHERE n = 2), 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.review_quality_history ORDER BY n, table_name LOOP
      expected := scope IN (target.tenant_id::text, 'maintenance');
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I AS row_data WHERE id = $1', target.table_name)
        INTO actual USING target.id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN target.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Wrong historical row visibility in % at scope %', target.table_name, quote_literal(scope);
      END IF;

      EXECUTE format('UPDATE public.%I SET tenant_id = tenant_id WHERE id = $1', target.table_name) USING target.id;
      GET DIAGNOSTICS affected = ROW_COUNT;
      IF affected <> expected::integer THEN
        RAISE EXCEPTION 'Wrong historical row update in % at scope %', target.table_name, quote_literal(scope);
      END IF;

      insert_sql := format('INSERT INTO public.%1$I SELECT (jsonb_populate_record(NULL::public.%1$I, $1)).*',
        target.table_name);
      insert_payload := target.payload || target.write_patch || jsonb_build_object('id', target.write_id);
      IF expected THEN
        EXECUTE insert_sql USING insert_payload;
        EXECUTE format('DELETE FROM public.%I WHERE id = $1', target.table_name) USING target.write_id;
      ELSE
        EXECUTE format('DELETE FROM public.%I WHERE id = $1', target.table_name) USING target.id;
      END IF;
      GET DIAGNOSTICS affected = ROW_COUNT;
      IF affected <> expected::integer THEN
        RAISE EXCEPTION 'Wrong row delete in % at scope %', target.table_name, quote_literal(scope);
      END IF;
      IF NOT expected THEN
        BEGIN
          EXECUTE insert_sql USING insert_payload;
          RAISE EXCEPTION 'Inserted outside tenant scope in %', target.table_name;
        EXCEPTION WHEN insufficient_privilege THEN
          NULL;
        END;
      ELSIF scope <> 'maintenance' THEN
        -- USING 允许读取当前租户的原行；WITH CHECK 必须拦住改变归属后的新行。
        SELECT tenant_id INTO STRICT foreign_tenant FROM pg_temp.review_quality_fixture WHERE n <> target.n;
        BEGIN
          EXECUTE format('UPDATE public.%I SET tenant_id = $2 WHERE id = $1', target.table_name)
            USING target.id, foreign_tenant;
          RAISE EXCEPTION 'Moved existing row outside tenant scope in %', target.table_name;
        EXCEPTION WHEN insufficient_privilege THEN
          NULL;
        END;
      END IF;
    END LOOP;

    FOR f IN SELECT * FROM pg_temp.review_quality_fixture ORDER BY n LOOP
      -- 发布质量摘要读取开放的严重事件；省去应用租户谓词后仍须满足数据库隔离。
      SELECT count(*) FILTER (WHERE severity = 'critical') INTO open_critical
      FROM public.grading_quality_incident
      WHERE exam_id = f.exam_id AND question_id = f.question_id AND status = 'open';
      IF open_critical <> (scope IN (f.tenant_id::text, 'maintenance'))::integer THEN
        RAISE EXCEPTION 'Wrong open critical incident count at scope %', quote_literal(scope);
      END IF;
    END LOOP;
  END LOOP;
END $$;

RESET SESSION AUTHORIZATION;

CREATE ROLE phase022_000260_definer NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO phase022_000260_definer;
GRANT SELECT ON public.double_mark_session, public.grading_quality_incident, public.exam TO phase022_000260_definer;
GRANT INSERT ON public.audit_log_scope TO phase022_000260_definer;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid), public.resolve_audit_target_scope(uuid, text, uuid)
TO phase022_000260_definer;
ALTER FUNCTION public.project_audit_log_scope() OWNER TO phase022_000260_definer;
SET LOCAL SESSION AUTHORIZATION phase022_000260_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.review_quality_fixture%ROWTYPE;
  target record;
  other_tenant uuid;
  scope text;
  audit_id_written uuid;
  projected record;
  expected boolean;
BEGIN
  IF has_function_privilege(current_user, 'public.resolve_audit_target_scope(uuid,text,uuid)', 'EXECUTE') THEN
    RAISE EXCEPTION 'Runtime role can call the restricted audit resolver';
  END IF;
  FOR f IN SELECT * FROM pg_temp.review_quality_fixture ORDER BY n LOOP
    SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.review_quality_fixture WHERE n <> f.n;
    FOREACH scope IN ARRAY ARRAY['', other_tenant::text] LOOP
      -- 双评路由使用精确会话目标。质量处理器记录的通用 grader_quality 不产生学校归属。
      FOR target IN SELECT * FROM (VALUES ('double_mark_session', f.session_id),
        ('grading_quality_incident', f.incident_id), ('grader_quality', f.incident_id)) AS t(kind, id) LOOP
        PERFORM set_config('edugrade.tenant_id', scope, true);
        audit_id_written := gen_random_uuid();
        INSERT INTO public.audit_log (id, tenant_id, action, target_type, target_id)
        VALUES (audit_id_written, f.tenant_id, 'synthetic.review-quality-projection', target.kind, target.id);
        IF current_setting('edugrade.tenant_id', true) IS DISTINCT FROM scope THEN
          RAISE EXCEPTION 'Audit projector failed to restore the incoming tenant scope';
        END IF;
        IF EXISTS (SELECT FROM public.audit_log_scope WHERE audit_id = audit_id_written) THEN
          RAISE EXCEPTION 'Audit scope is visible outside the recorded tenant';
        END IF;

        PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
        expected := target.kind <> 'grader_quality';
        SELECT tenant_id, school_id, exam_id INTO projected FROM public.audit_log_scope WHERE audit_id = audit_id_written;
        IF FOUND IS DISTINCT FROM expected OR (expected AND (
          projected.tenant_id IS DISTINCT FROM f.tenant_id OR projected.school_id IS DISTINCT FROM f.school_id
          OR projected.exam_id IS DISTINCT FROM f.exam_id
        )) THEN
          RAISE EXCEPTION 'Wrong audit scope for %', target.kind;
        END IF;
      END LOOP;
    END LOOP;
  END LOOP;
END $$;

RESET SESSION AUTHORIZATION;
