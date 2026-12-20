SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.calibration_history) <> 12 THEN
    RAISE EXCEPTION 'Expected six historical calibration rows per tenant';
  END IF;
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.calibration_history LOOP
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

CREATE ROLE phase022_000259_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000259_login;
GRANT SELECT ON pg_temp.calibration_fixture, pg_temp.calibration_history TO edugrade_tenant_runtime;

SET LOCAL SESSION AUTHORIZATION phase022_000259_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.calibration_fixture%ROWTYPE;
  target record;
  scope text;
  expected boolean;
  actual jsonb;
  affected bigint;
  configured boolean;
  completed bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000259_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  -- 在同一连接交替使用两租户和维护作用域，最后清空作用域验证会话不会继承之前的可见范围。
  FOREACH scope IN ARRAY ARRAY['', 'unscoped',
    (SELECT tenant_id::text FROM pg_temp.calibration_fixture WHERE n = 1),
    (SELECT tenant_id::text FROM pg_temp.calibration_fixture WHERE n = 2), 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.calibration_history ORDER BY table_name, id LOOP
      expected := scope IN (target.tenant_id::text, 'maintenance');
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I AS row_data WHERE id = $1', target.table_name)
        INTO actual USING target.id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN target.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected calibration history in % at scope %', target.table_name, quote_literal(scope);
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

    FOR f IN SELECT * FROM pg_temp.calibration_fixture ORDER BY n LOOP
      expected := scope IN (f.tenant_id::text, 'maintenance');
      -- 发布事务仍须读取策略存在性和校准完成数量。此处不加租户谓词，直接验证 RLS 范围。
      SELECT EXISTS (SELECT FROM public.grader_calibration_policy WHERE exam_id = f.exam_id AND question_id = f.question_id),
        (SELECT count(*) FROM public.grader_calibration_session
         WHERE exam_id = f.exam_id AND question_id = f.question_id AND status IN ('passed', 'failed'))
      INTO configured, completed;
      IF configured IS DISTINCT FROM expected OR completed <> 2 * expected::integer THEN
        RAISE EXCEPTION 'Unexpected calibration quality summary at scope %', quote_literal(scope);
      END IF;
      IF NOT expected THEN
        FOR target IN SELECT DISTINCT table_name FROM pg_temp.calibration_history LOOP
          BEGIN
            PERFORM pg_temp.insert_calibration_fixture(target.table_name, f);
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
  f pg_temp.calibration_fixture%ROWTYPE;
  target record;
  scope text;
  affected bigint;
BEGIN
  FOR f IN SELECT * FROM pg_temp.calibration_fixture ORDER BY n LOOP
    FOREACH scope IN ARRAY ARRAY[f.tenant_id::text, 'maintenance'] LOOP
      PERFORM set_config('edugrade.tenant_id', scope, true);
      FOR target IN SELECT * FROM (VALUES
        ('grader_calibration_policy', f.write_policy_id),
        ('grader_calibration_session', f.write_session_id),
        ('grader_calibration_attempt', f.write_attempt_id),
        ('grader_question_qualification', f.write_qualification_id)
      ) AS mutations(table_name, id) LOOP
        IF pg_temp.insert_calibration_fixture(target.table_name, f) IS DISTINCT FROM target.id THEN
          RAISE EXCEPTION 'Authorized insert failed for % at scope %', target.table_name, quote_literal(scope);
        END IF;
        EXECUTE format('UPDATE public.%I SET tenant_id = tenant_id WHERE id = $1', target.table_name) USING target.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 1 THEN RAISE EXCEPTION 'Authorized update failed for %', target.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id = $1', target.table_name) USING target.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 1 THEN RAISE EXCEPTION 'Authorized delete failed for %', target.table_name; END IF;
      END LOOP;
    END LOOP;
  END LOOP;
END $$;

DO $$
DECLARE
  owner_fixture pg_temp.calibration_fixture%ROWTYPE;
  other_fixture pg_temp.calibration_fixture%ROWTYPE;
BEGIN
  SELECT * INTO STRICT owner_fixture FROM pg_temp.calibration_fixture WHERE n = 1;
  SELECT * INTO STRICT other_fixture FROM pg_temp.calibration_fixture WHERE n = 2;
  PERFORM set_config('edugrade.tenant_id', owner_fixture.tenant_id::text, true);
  -- 保留实际 000079 触发器。标准卷退役后，原事务须能撤销该租户这道题的既有资格。
  UPDATE public.grading_gold_paper SET status = 'retired', retired_by = owner_fixture.actor_id,
    retired_at = now(), retirement_reason = 'Synthetic retirement'
  WHERE tenant_id = owner_fixture.tenant_id AND id = owner_fixture.gold_id;
  IF NOT FOUND OR (SELECT status FROM public.grader_question_qualification WHERE id = owner_fixture.qualification_id)
    IS DISTINCT FROM 'revoked' THEN
    RAISE EXCEPTION 'Gold retirement did not revoke matching tenant qualification';
  END IF;

  PERFORM set_config('edugrade.tenant_id', other_fixture.tenant_id::text, true);
  IF (SELECT status FROM public.grader_question_qualification WHERE id = other_fixture.qualification_id)
    IS DISTINCT FROM 'qualified' THEN
    RAISE EXCEPTION 'Gold retirement changed a different tenant qualification';
  END IF;
  RAISE NOTICE 'Verified tenant and maintenance writes, quality reads, and tenant-scoped Gold revocation';
END $$;

RESET SESSION AUTHORIZATION;

CREATE ROLE phase022_000259_definer NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO phase022_000259_definer;
GRANT SELECT ON public.grader_calibration_session, public.exam TO phase022_000259_definer;
GRANT INSERT ON public.audit_log_scope TO phase022_000259_definer;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid), public.resolve_audit_target_scope(uuid, text, uuid)
TO phase022_000259_definer;
ALTER FUNCTION public.project_audit_log_scope() OWNER TO phase022_000259_definer;

SET LOCAL SESSION AUTHORIZATION phase022_000259_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.calibration_fixture%ROWTYPE;
  other_tenant uuid;
  scope text;
  target_kind text;
  audit_row_id uuid;
  expected boolean;
  projected record;
BEGIN
  IF has_function_privilege(current_user, 'public.resolve_audit_target_scope(uuid,text,uuid)', 'EXECUTE') THEN
    RAISE EXCEPTION 'Runtime role can call the restricted audit resolver';
  END IF;
  FOR f IN SELECT * FROM pg_temp.calibration_fixture ORDER BY n LOOP
    SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.calibration_fixture WHERE n <> f.n;
    FOREACH scope IN ARRAY ARRAY['', other_tenant::text] LOOP
      -- 现有网关使用通用 grader_calibration 声明；只有精确会话目标沿用 000223 的学校投影。
      FOREACH target_kind IN ARRAY ARRAY['grader_calibration_session', 'grader_calibration'] LOOP
        PERFORM set_config('edugrade.tenant_id', scope, true);
        audit_row_id := gen_random_uuid();
        INSERT INTO public.audit_log (id, tenant_id, action, target_type, target_id)
        VALUES (audit_row_id, f.tenant_id, 'synthetic.calibration-projection', target_kind, f.session_id);
        IF current_setting('edugrade.tenant_id', true) IS DISTINCT FROM scope THEN
          RAISE EXCEPTION 'Audit projector failed to restore the incoming tenant scope';
        END IF;
        IF EXISTS (SELECT FROM public.audit_log_scope WHERE audit_id = audit_row_id) THEN
          RAISE EXCEPTION 'Audit scope is visible outside the recorded tenant';
        END IF;

        PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
        expected := target_kind = 'grader_calibration_session';
        SELECT tenant_id, school_id, exam_id INTO projected FROM public.audit_log_scope WHERE audit_id = audit_row_id;
        IF FOUND IS DISTINCT FROM expected OR (expected AND (
          projected.tenant_id IS DISTINCT FROM f.tenant_id OR projected.school_id IS DISTINCT FROM f.school_id
          OR projected.exam_id IS DISTINCT FROM f.exam_id
        )) THEN
          RAISE EXCEPTION 'Wrong audit scope for %', target_kind;
        END IF;
      END LOOP;
    END LOOP;
  END LOOP;
  RAISE NOTICE 'Non-bypass audit owner projected precise calibration sessions only and restored context';
END $$;

RESET SESSION AUTHORIZATION;
