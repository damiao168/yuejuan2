SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.backmark_history) <> 12 THEN
    RAISE EXCEPTION 'Expected six historical backmark rows for each tenant';
  END IF;
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.backmark_history LOOP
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

CREATE ROLE phase022_000258_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000258_login;
GRANT SELECT ON pg_temp.backmark_fixture, pg_temp.backmark_history TO edugrade_tenant_runtime;

SET LOCAL SESSION AUTHORIZATION phase022_000258_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.backmark_fixture%ROWTYPE;
  target record;
  scope text;
  expected boolean;
  actual jsonb;
  affected bigint;
  open_batches bigint;
  differences bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000258_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  -- 同一连接交替读取两个租户。在显式维护结束后清空作用域，再检查读写仍被拒绝。
  FOREACH scope IN ARRAY ARRAY['', 'unscoped',
    (SELECT tenant_id::text FROM pg_temp.backmark_fixture WHERE n = 1),
    (SELECT tenant_id::text FROM pg_temp.backmark_fixture WHERE n = 2), 'maintenance', '',
    (SELECT tenant_id::text FROM pg_temp.backmark_fixture WHERE n = 1)] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.backmark_history ORDER BY table_name, id LOOP
      expected := scope IN (target.tenant_id::text, 'maintenance');
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I AS row_data WHERE id = $1', target.table_name)
        INTO actual USING target.id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN target.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected historical row for % at scope %', target.table_name, quote_literal(scope);
      END IF;
      IF NOT expected THEN
        EXECUTE format('UPDATE public.%I SET tenant_id = tenant_id WHERE id = $1', target.table_name) USING target.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'UPDATE reached hidden row in %', target.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id = $1', target.table_name) USING target.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'DELETE reached hidden row in %', target.table_name; END IF;
      END IF;
    END LOOP;

    FOR f IN SELECT * FROM pg_temp.backmark_fixture ORDER BY n LOOP
      expected := scope IN (f.tenant_id::text, 'maintenance');
      -- 发布质量看板在发布事务内读取批次及条目差值。按考试定位，不先用租户谓词遮住策略结果。
      SELECT count(DISTINCT b.id) FILTER (WHERE b.status NOT IN ('completed', 'cancelled')),
        count(*) FILTER (WHERE i.diff <> 0)
      INTO open_batches, differences
      FROM public.backmark_batch b
      LEFT JOIN public.backmark_item i ON i.tenant_id = b.tenant_id AND i.batch_id = b.id
      WHERE b.exam_id = f.exam_id;
      IF open_batches <> expected::integer OR differences <> expected::integer THEN
        RAISE EXCEPTION 'Unexpected quality summary at scope %', quote_literal(scope);
      END IF;

      IF NOT expected THEN
        FOR target IN SELECT DISTINCT table_name FROM pg_temp.backmark_history LOOP
          BEGIN
            PERFORM pg_temp.insert_backmark_fixture(target.table_name, f);
            RAISE EXCEPTION 'INSERT reached hidden tenant in % at scope %', target.table_name, quote_literal(scope);
          EXCEPTION WHEN insufficient_privilege THEN
            IF SQLERRM NOT LIKE 'new row violates row-level security policy for table %' THEN RAISE; END IF;
          END;
        END LOOP;
      END IF;
    END LOOP;
  END LOOP;
END $$;

DO $$
DECLARE
  f pg_temp.backmark_fixture%ROWTYPE;
  target record;
  scope text;
  affected bigint;
BEGIN
  FOR f IN SELECT * FROM pg_temp.backmark_fixture ORDER BY n LOOP
    FOREACH scope IN ARRAY ARRAY[f.tenant_id::text, 'maintenance'] LOOP
      PERFORM set_config('edugrade.tenant_id', scope, true);
      FOR target IN SELECT * FROM (VALUES
        ('backmark_grade', f.write_grade_id),
        ('backmark_item', f.write_item_id),
        ('backmark_batch', f.write_batch_id)
      ) AS mutations(table_name, id) LOOP
        IF pg_temp.insert_backmark_fixture(target.table_name, f) IS DISTINCT FROM target.id THEN
          RAISE EXCEPTION 'Authorized insert failed for % at scope %', target.table_name, quote_literal(scope);
        END IF;
        EXECUTE format('UPDATE public.%I SET tenant_id = tenant_id WHERE id = $1', target.table_name) USING target.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 1 THEN RAISE EXCEPTION 'Authorized update failed for %', target.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id = $1', target.table_name) USING target.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 1 THEN RAISE EXCEPTION 'Authorized delete failed for %', target.table_name; END IF;
      END LOOP;
      IF (SELECT score FROM public.human_grade WHERE id = f.original_grade_id) IS DISTINCT FROM 5::numeric THEN
        RAISE EXCEPTION 'Backmark fixture writes changed the original grade';
      END IF;
    END LOOP;
  END LOOP;
  RAISE NOTICE 'Historical values, quality summary, and tenant and maintenance writes verified on all three tables';
END $$;

RESET SESSION AUTHORIZATION;

-- 限制投影函数的测试所有者权限，确认它依靠事件的租户上下文读到批次和条目。
CREATE ROLE phase022_000258_definer NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO phase022_000258_definer;
GRANT SELECT ON public.backmark_batch, public.backmark_item, public.review_task, public.exam TO phase022_000258_definer;
GRANT INSERT ON public.audit_log_scope TO phase022_000258_definer;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid), public.resolve_audit_target_scope(uuid, text, uuid)
TO phase022_000258_definer;
ALTER FUNCTION public.project_audit_log_scope() OWNER TO phase022_000258_definer;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_proc p JOIN pg_roles r ON r.oid = p.proowner
    WHERE p.oid = 'public.project_audit_log_scope()'::regprocedure
      AND p.prosecdef AND r.rolname = 'phase022_000258_definer' AND NOT r.rolsuper AND NOT r.rolbypassrls
  ) THEN
    RAISE EXCEPTION 'Expected audit projection to execute as the non-bypass definer';
  END IF;
END $$;

SET LOCAL SESSION AUTHORIZATION phase022_000258_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.backmark_fixture%ROWTYPE;
  other_tenant uuid;
  scope text;
  target record;
  audit_row_id uuid;
  projected record;
BEGIN
  IF has_function_privilege(current_user, 'public.resolve_audit_target_scope(uuid,text,uuid)', 'EXECUTE') THEN
    RAISE EXCEPTION 'Runtime role can call the restricted audit resolver';
  END IF;
  FOR f IN SELECT * FROM pg_temp.backmark_fixture ORDER BY n LOOP
    SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.backmark_fixture WHERE n <> f.n;
    FOREACH scope IN ARRAY ARRAY['', other_tenant::text] LOOP
      -- 精确目标验证已有关系投影。回评网关当前写通用 backmark 目标，仍不生成学校归属。
      FOR target IN SELECT * FROM (VALUES
        ('backmark_batch', f.batch_id, true),
        ('backmark_item', f.item_id, true),
        ('backmark', f.item_id, false)
      ) AS audit_targets(kind, id, projects) LOOP
        PERFORM set_config('edugrade.tenant_id', scope, true);
        audit_row_id := gen_random_uuid();
        INSERT INTO public.audit_log (id, tenant_id, action, target_type, target_id)
        VALUES (audit_row_id, f.tenant_id, 'synthetic.backmark-projection', target.kind, target.id);
        IF current_setting('edugrade.tenant_id', true) IS DISTINCT FROM scope THEN
          RAISE EXCEPTION 'Audit projector failed to restore the incoming tenant scope';
        END IF;
        IF EXISTS (SELECT FROM public.audit_log_scope s WHERE s.audit_id = audit_row_id) THEN
          RAISE EXCEPTION 'Audit scope is visible outside the recorded tenant';
        END IF;

        PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
        SELECT tenant_id, school_id, exam_id INTO projected FROM public.audit_log_scope s WHERE s.audit_id = audit_row_id;
        IF FOUND IS DISTINCT FROM target.projects OR (target.projects AND (
          projected.tenant_id IS DISTINCT FROM f.tenant_id OR projected.school_id IS DISTINCT FROM f.school_id
          OR projected.exam_id IS DISTINCT FROM f.exam_id
        )) THEN
          RAISE EXCEPTION 'Wrong audit scope for %', target.kind;
        END IF;
      END LOOP;
    END LOOP;
  END LOOP;
  RAISE NOTICE 'Non-bypass audit scope projection and generic backmark audit behavior verified';
END $$;

RESET SESSION AUTHORIZATION;
