SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';
DO $$
DECLARE target text;
BEGIN
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.phase022_rows ORDER BY table_name LOOP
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

-- 始终提供正确的目标租户外键。拒绝测试的输入与同租户写入测试共用。
CREATE FUNCTION pg_temp.phase022_insert(target text, f pg_temp.phase022_fixture)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE written uuid;
BEGIN
  CASE target
    WHEN 'regrade_job' THEN
      INSERT INTO public.regrade_job (id, tenant_id, exam_id, question_id, source_release_id, reason_code,
        reason_text, strategy, idempotency_key, created_by)
      VALUES (f.write_job_id, f.tenant_id, f.exam_id, f.question_id, f.restart_release_id, 'other',
        'Synthetic restarted regrade', 'human_recheck', 'phase022-write:' || f.write_job_id, f.actor_id)
      RETURNING id INTO written;
    WHEN 'regrade_item' THEN
      INSERT INTO public.regrade_item (id, tenant_id, job_id, submission_id, old_final_grade_id, old_score, max_score)
      VALUES (f.write_item_id, f.tenant_id, f.spare_job_id, f.submission_id, f.final_id, 5, 10)
      RETURNING id INTO written;
    WHEN 'regrade_event' THEN
      INSERT INTO public.regrade_event (id, tenant_id, job_id, item_id, event_type, actor_id, payload)
      VALUES (f.write_regrade_event_id, f.tenant_id, f.job_id, f.regrade_item_id, 'candidate_recorded', f.actor_id, '{"score":6}')
      RETURNING id INTO written;
    WHEN 'question_appeal_event' THEN
      INSERT INTO public.question_appeal_event (id, tenant_id, appeal_id, event_type, actor_id, payload)
      VALUES (f.write_question_event_id, f.tenant_id, f.question_appeal_id, 'review_restarted', f.actor_id,
        jsonb_build_object('revision', 2, 'review_source_release_id', f.restart_release_id))
      RETURNING id INTO written;
    WHEN 'score_adjustment' THEN
      INSERT INTO public.score_adjustment (id, tenant_id, appeal_id, exam_id, submission_id, submission_grade_id,
        final_grade_id, question_id, question_no, previous_score, adjusted_score, delta, reason, adjusted_by)
      VALUES (f.write_adjustment_id, f.tenant_id, f.legacy_appeal_id, f.exam_id, f.submission_id, f.submission_grade_id,
        f.final_id, f.question_id, 'Q1', 5, 6.25, 1.25, 'Synthetic adjustment', f.actor_id)
      RETURNING id INTO written;
  END CASE;
  RETURN written;
END $$;

CREATE ROLE phase022_000256_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000256_login;
GRANT SELECT ON pg_temp.phase022_fixture, pg_temp.phase022_rows TO edugrade_tenant_runtime;

SET LOCAL SESSION AUTHORIZATION phase022_000256_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  target record;
  scope text;
  expected boolean;
  actual jsonb;
  affected bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000256_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  FOREACH scope IN ARRAY ARRAY['', 'unscoped',
    (SELECT tenant_id::text FROM pg_temp.phase022_fixture WHERE n = 1),
    (SELECT tenant_id::text FROM pg_temp.phase022_fixture WHERE n = 2), 'maintenance'] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.phase022_rows ORDER BY table_name, row_id LOOP
      expected := scope IN (target.tenant_id::text, 'maintenance');
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I AS row_data WHERE id = $1', target.table_name)
        INTO actual USING target.row_id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN target.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected historical row for table % at scope %', target.table_name, quote_literal(scope);
      END IF;
      IF NOT expected THEN
        EXECUTE format('UPDATE public.%I SET id = id WHERE id = $1', target.table_name) USING target.row_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN
          RAISE EXCEPTION 'UPDATE reached hidden row in %', target.table_name;
        END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id = $1', target.table_name) USING target.row_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN
          RAISE EXCEPTION 'DELETE reached hidden row in %', target.table_name;
        END IF;
      END IF;
    END LOOP;

    FOR f IN SELECT * FROM pg_temp.phase022_fixture WHERE scope NOT IN (tenant_id::text, 'maintenance') LOOP
      FOR target IN SELECT DISTINCT table_name FROM pg_temp.phase022_rows ORDER BY table_name LOOP
        BEGIN
          PERFORM pg_temp.phase022_insert(target.table_name, f);
          RAISE EXCEPTION 'INSERT reached hidden tenant in % at scope %', target.table_name, quote_literal(scope);
        EXCEPTION WHEN insufficient_privilege THEN
          NULL;
        END;
      END LOOP;
    END LOOP;
    RAISE NOTICE 'historical values, SELECT, UPDATE, DELETE and INSERT policy verified at scope %', quote_literal(scope);
  END LOOP;

  -- 每个候选 INSERT 先通过维护作用域试写再回滚，随后从真实租户作用域重试相同输入。
  -- 重开关联到第二版发布；如果触发器看不到事件，就会错误地退回原发布并拒绝关联。
  FOR f IN SELECT * FROM pg_temp.phase022_fixture ORDER BY n LOOP
    PERFORM set_config('edugrade.tenant_id', 'maintenance', true);
    BEGIN
      FOR target IN SELECT DISTINCT table_name FROM pg_temp.phase022_rows ORDER BY table_name LOOP
        IF pg_temp.phase022_insert(target.table_name, f) IS NULL THEN
          RAISE EXCEPTION 'Maintenance INSERT did not return a row from %', target.table_name;
        END IF;
      END LOOP;
      RAISE SQLSTATE 'P0009';
    EXCEPTION WHEN SQLSTATE 'P0009' THEN
      NULL;
    END;

    PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
    FOR target IN SELECT DISTINCT table_name FROM pg_temp.phase022_rows ORDER BY table_name LOOP
      IF pg_temp.phase022_insert(target.table_name, f) IS NULL THEN
        RAISE EXCEPTION 'Own-tenant INSERT did not return a row from %', target.table_name;
      END IF;
    END LOOP;
    UPDATE public.regrade_job SET status = 'approved', approved_by = f.actor_id, approved_at = now()
    WHERE id = f.write_job_id;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'Own-tenant regrade approval failed';
    END IF;
    UPDATE public.regrade_item SET status = 'claimed', assigned_to = f.actor_id, claimed_by = f.actor_id, revision = revision + 1
    WHERE id = f.write_item_id;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'Own-tenant regrade item claim failed';
    END IF;
    UPDATE public.question_appeal SET status = 'upheld_pending_regrade', decision = 'refer_regrade',
      regrade_job_id = f.write_job_id, decided_by = f.actor_id, decided_at = now(), revision = 3
    WHERE id = f.question_appeal_id;
    IF NOT FOUND OR NOT EXISTS (
      SELECT FROM public.question_appeal WHERE id = f.question_appeal_id
      AND source_release_id = f.release_id AND regrade_job_id = f.write_job_id
    ) THEN
      RAISE EXCEPTION 'Restart referral or preserved original source failed';
    END IF;
    IF NOT EXISTS (
      SELECT FROM public.regrade_event WHERE id = f.write_regrade_event_id AND payload->>'score' = '6'
    ) OR NOT EXISTS (
      SELECT FROM public.score_adjustment WHERE id = f.write_adjustment_id AND delta = 1.25
    ) THEN
      RAISE EXCEPTION 'Own-tenant event or adjustment does not preserve its value';
    END IF;
  END LOOP;
  RAISE NOTICE 'maintenance and tenant writes, regrade approval and claim, restart referral, event and adjustment verified';
END $$;

RESET SESSION AUTHORIZATION;

-- 将现有投影函数交给普通角色，在空作用域调用触发器，验证其内部绑定及恢复。
CREATE ROLE phase022_000256_definer NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO phase022_000256_definer;
GRANT SELECT ON public.regrade_job, public.regrade_item, public.submission, public.exam TO phase022_000256_definer;
GRANT INSERT ON public.audit_log_scope TO phase022_000256_definer;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid), public.resolve_audit_target_scope(uuid, text, uuid)
TO phase022_000256_definer;
ALTER FUNCTION public.project_audit_log_scope() OWNER TO phase022_000256_definer;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_proc p JOIN pg_roles r ON r.oid = p.proowner
    WHERE p.oid = 'public.project_audit_log_scope()'::regprocedure
      AND p.prosecdef AND r.rolname = 'phase022_000256_definer' AND NOT r.rolsuper AND NOT r.rolbypassrls
  ) THEN
    RAISE EXCEPTION 'Expected audit projection to execute as the non-bypass definer';
  END IF;
END $$;

SET LOCAL SESSION AUTHORIZATION phase022_000256_login;
SET LOCAL ROLE edugrade_tenant_runtime;
SET LOCAL edugrade.tenant_id = '';

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  target record;
  audit_row_id uuid;
  projected record;
BEGIN
  IF has_function_privilege(current_user, 'public.resolve_audit_target_scope(uuid,text,uuid)', 'EXECUTE') THEN
    RAISE EXCEPTION 'Runtime role can call the restricted audit resolver';
  END IF;
  FOR f IN SELECT * FROM pg_temp.phase022_fixture ORDER BY n LOOP
    FOR target IN SELECT * FROM (VALUES ('regrade_job', f.job_id), ('regrade_item', f.regrade_item_id)) AS targets(kind, id) LOOP
      audit_row_id := gen_random_uuid();
      INSERT INTO public.audit_log (id, tenant_id, action, target_type, target_id)
      VALUES (audit_row_id, f.tenant_id, 'synthetic.phase022.projection', target.kind, target.id);
      IF current_setting('edugrade.tenant_id', true) IS DISTINCT FROM '' THEN
        RAISE EXCEPTION 'Audit projection failed to restore the blank scope';
      END IF;
      PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
      SELECT school_id, exam_id INTO projected FROM public.audit_log_scope AS scope WHERE scope.audit_id = audit_row_id;
      IF NOT FOUND OR projected.school_id IS DISTINCT FROM f.school_id OR projected.exam_id IS DISTINCT FROM f.exam_id THEN
        RAISE EXCEPTION 'Wrong audit school/exam for %', target.kind;
      END IF;
      PERFORM set_config('edugrade.tenant_id', '', true);
    END LOOP;
  END LOOP;
  RAISE NOTICE 'non-bypass audit definer projected regrade jobs and items with the original school and exam';
END $$;

RESET SESSION AUTHORIZATION;
