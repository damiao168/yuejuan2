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
  IF NOT EXISTS (
    SELECT FROM pg_trigger
    WHERE tgrelid = 'public.answer_segment_answer'::regclass
      AND tgname = 'answer_segment_answer_source_lock' AND tgenabled IN ('O', 'A')
      AND tgfoid = 'public.lock_answer_segment_answer_source()'::regprocedure
  ) THEN
    RAISE EXCEPTION 'Expected enabled 000210 source lock on public.answer_segment_answer';
  END IF;
END $$;

CREATE ROLE phase022_000257_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000257_login;
GRANT SELECT ON pg_temp.phase022_fixture, pg_temp.phase022_rows TO edugrade_tenant_runtime;

SET LOCAL SESSION AUTHORIZATION phase022_000257_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  target record;
  scope text;
  predicate text;
  expected boolean;
  actual jsonb;
  affected bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000257_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  -- 最后再切回空和首个租户，核对同一连接重复绑定作用域时继续按当前租户筛选。
  FOREACH scope IN ARRAY ARRAY['', 'unscoped',
    (SELECT tenant_id::text FROM pg_temp.phase022_fixture WHERE n = 1),
    (SELECT tenant_id::text FROM pg_temp.phase022_fixture WHERE n = 2), 'maintenance', '',
    (SELECT tenant_id::text FROM pg_temp.phase022_fixture WHERE n = 1)] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.phase022_rows ORDER BY table_name, row_id LOOP
      expected := scope IN (target.tenant_id::text, 'maintenance');
      predicate := pg_temp.phase022_row_predicate(target.table_name);
      EXECUTE format('SELECT to_jsonb(row_data) FROM public.%I AS row_data WHERE %s', target.table_name, predicate)
        INTO actual USING target.row_id, target.segment_id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN target.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected historical row for % at scope %', target.table_name, quote_literal(scope);
      END IF;
      IF NOT expected THEN
        EXECUTE format('UPDATE public.%I SET tenant_id = tenant_id WHERE %s', target.table_name, predicate)
          USING target.row_id, target.segment_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN
          RAISE EXCEPTION 'UPDATE reached hidden row in %', target.table_name;
        END IF;
        EXECUTE format('DELETE FROM public.%I WHERE %s', target.table_name, predicate)
          USING target.row_id, target.segment_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN
          RAISE EXCEPTION 'DELETE reached hidden row in %', target.table_name;
        END IF;
      END IF;
    END LOOP;

    FOR f IN SELECT * FROM pg_temp.phase022_fixture WHERE scope NOT IN (tenant_id::text, 'maintenance') LOOP
      FOR target IN SELECT DISTINCT table_name FROM pg_temp.phase022_rows ORDER BY table_name LOOP
        BEGIN
          PERFORM pg_temp.phase022_write_row(target.table_name, f);
          RAISE EXCEPTION 'INSERT reached hidden tenant in % at scope %', target.table_name, quote_literal(scope);
        EXCEPTION WHEN insufficient_privilege THEN
          IF SQLERRM NOT LIKE 'new row violates row-level security policy for table %' THEN
            RAISE;
          END IF;
        END;
      END LOOP;
    END LOOP;
    RAISE NOTICE 'historical values and tenant isolation verified at scope %', quote_literal(scope);
  END LOOP;
END $$;

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  target text;
  scope text;
  changed_source_id uuid;
BEGIN
  FOR f IN SELECT * FROM pg_temp.phase022_fixture ORDER BY n LOOP
    FOREACH scope IN ARRAY ARRAY['maintenance', f.tenant_id::text] LOOP
      PERFORM set_config('edugrade.tenant_id', scope, true);
      BEGIN
        FOR target IN SELECT DISTINCT table_name FROM pg_temp.phase022_rows ORDER BY table_name LOOP
          IF pg_temp.phase022_write_row(target, f) IS NULL THEN
            RAISE EXCEPTION 'INSERT did not return a row from % at scope %', target, scope;
          END IF;
        END LOOP;

        UPDATE public.answer_group_sample_review SET notes = 'Synthetic reviewed sample' WHERE id = f.write_sample_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Sample review update failed'; END IF;
        UPDATE public.answer_group_decision SET confirmed_by = f.actor_id, confirmed_at = now()
        WHERE id = f.write_decision_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Decision confirmation failed'; END IF;

        BEGIN
          UPDATE public.answer_group_automation_candidate SET status = 'active', algorithm_version = 'synthetic-v1'
          WHERE id = f.write_candidate_id;
          RAISE EXCEPTION '000163 accepted an unknown candidate algorithm';
        EXCEPTION WHEN check_violation THEN
          IF SQLERRM <> 'active answer-group score candidates require the v2 grouping representation' THEN RAISE; END IF;
        END;

        UPDATE public.answer_group_automation_candidate SET status = 'active' WHERE id = f.write_candidate_id;
        IF NOT FOUND THEN RAISE EXCEPTION '000163 could not read the candidate parent in its permitted scope'; END IF;
        UPDATE public.answer_group SET status = 'confirmed' WHERE id = f.spare_group_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Group confirmation failed'; END IF;
        UPDATE public.answer_group_automation_candidate SET status = 'rolled_back', rolled_back_at = now()
        WHERE id = f.write_candidate_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Candidate rollback failed'; END IF;
        UPDATE public.answer_group_decision SET rolled_back_by = f.actor_id, rolled_back_at = now(),
          rollback_reference = f.write_decision_id, rollback_reason = 'Synthetic rollback'
        WHERE id = f.write_decision_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Decision rollback failed'; END IF;
        UPDATE public.answer_group SET status = 'rolled_back', representation_version = 'synthetic-v1'
        WHERE id = f.spare_group_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Group rollback failed'; END IF;

        BEGIN
          UPDATE public.answer_group_automation_candidate SET status = 'active' WHERE id = f.write_candidate_id;
          RAISE EXCEPTION '000163 accepted an active score for a pre-v2 group';
        EXCEPTION WHEN check_violation THEN
          IF SQLERRM <> 'active answer-group score candidates require the v2 grouping representation' THEN RAISE; END IF;
        END;

        -- 此处核对真实来源表可在相同作用域写入。片段锁竞争由单独的多连接用例验证。
        INSERT INTO public.answer_segment_answer (tenant_id, answer_segment_id, answer_text, source, recorded_by)
        VALUES (f.tenant_id, f.segment_id, '12.5', 'manual_entry', f.actor_id) RETURNING id INTO changed_source_id;
        IF changed_source_id IS NULL THEN RAISE EXCEPTION 'Scoped source answer insert failed'; END IF;

        UPDATE public.answer_group_member SET is_boundary = true
        WHERE group_id = f.history_group_id AND segment_id = f.spare_segment_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Member update failed'; END IF;
        DELETE FROM public.answer_group_member WHERE group_id = f.history_group_id AND segment_id = f.spare_segment_id;
        IF NOT FOUND THEN RAISE EXCEPTION 'Member delete failed'; END IF;

        -- 使用相同的写入标识复测另一个作用域，并保留归档测试所需的无冲突输入。
        RAISE SQLSTATE 'P0009';
      EXCEPTION WHEN SQLSTATE 'P0009' THEN
        NULL;
      END;
    END LOOP;
  END LOOP;
  RAISE NOTICE 'maintenance and own-tenant writes, 000163 v2 guard, rollback and 000210 source write verified';
END $$;

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  target record;
  scope text;
  operation text;
BEGIN
  SELECT * INTO STRICT f FROM pg_temp.phase022_fixture WHERE n = 1;
  PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
  UPDATE public.exam SET archived_at = now(), archived_by = f.actor_id, archive_reason = 'Synthetic archive'
  WHERE id = f.exam_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Could not archive fixture exam'; END IF;

  FOREACH scope IN ARRAY ARRAY[f.tenant_id::text, 'maintenance'] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR target IN SELECT * FROM pg_temp.phase022_rows WHERE tenant_id = f.tenant_id ORDER BY table_name LOOP
      FOREACH operation IN ARRAY ARRAY['INSERT', 'UPDATE', 'DELETE'] LOOP
        BEGIN
          CASE operation
            WHEN 'INSERT' THEN PERFORM pg_temp.phase022_write_row(target.table_name, f);
            WHEN 'UPDATE' THEN
              EXECUTE format('UPDATE public.%I SET tenant_id = tenant_id WHERE %s',
                target.table_name, pg_temp.phase022_row_predicate(target.table_name)) USING target.row_id, target.segment_id;
            WHEN 'DELETE' THEN
              EXECUTE format('DELETE FROM public.%I WHERE %s', target.table_name, pg_temp.phase022_row_predicate(target.table_name))
                USING target.row_id, target.segment_id;
          END CASE;
          RAISE EXCEPTION 'Archive guard accepted % on % at scope %', operation, target.table_name, scope;
        EXCEPTION WHEN SQLSTATE '55000' THEN
          IF SQLERRM <> 'exam_archived: archived exam business content is read-only' THEN RAISE; END IF;
        END;
      END LOOP;
    END LOOP;
  END LOOP;
  RAISE NOTICE '000183 archive guard rejected INSERT, UPDATE and DELETE on all five public tables';
END $$;

RESET SESSION AUTHORIZATION;

-- 投影由普通角色执行，只有读取分组和考试、写入归属旁表所需的权限。
CREATE ROLE phase022_000257_definer NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO phase022_000257_definer;
GRANT SELECT ON public.answer_group, public.exam TO phase022_000257_definer;
GRANT INSERT ON public.audit_log_scope TO phase022_000257_definer;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid), public.resolve_audit_target_scope(uuid, text, uuid)
TO phase022_000257_definer;
ALTER FUNCTION public.project_audit_log_scope() OWNER TO phase022_000257_definer;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_proc p JOIN pg_roles r ON r.oid = p.proowner
    WHERE p.oid = 'public.project_audit_log_scope()'::regprocedure
      AND p.prosecdef AND r.rolname = 'phase022_000257_definer' AND NOT r.rolsuper AND NOT r.rolbypassrls
  ) THEN
    RAISE EXCEPTION 'Expected audit projection to execute as the non-bypass definer';
  END IF;
END $$;

SET LOCAL SESSION AUTHORIZATION phase022_000257_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  other_tenant uuid;
  scope text;
  audit_row_id uuid;
  projected record;
BEGIN
  IF has_function_privilege(current_user, 'public.resolve_audit_target_scope(uuid,text,uuid)', 'EXECUTE') THEN
    RAISE EXCEPTION 'Runtime role can call the restricted audit resolver';
  END IF;

  FOR f IN SELECT * FROM pg_temp.phase022_fixture ORDER BY n LOOP
    SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.phase022_fixture WHERE n <> f.n;
    -- 用真实分组 ID 单独核对投影。两种入口作用域必须在触发器完成后恢复。
    FOREACH scope IN ARRAY ARRAY['', other_tenant::text] LOOP
      PERFORM set_config('edugrade.tenant_id', scope, true);
      audit_row_id := gen_random_uuid();
      INSERT INTO public.audit_log (id, tenant_id, action, target_type, target_id)
      VALUES (audit_row_id, f.tenant_id, 'synthetic.phase022.answer-group-projection', 'answer_group', f.history_group_id);
      IF current_setting('edugrade.tenant_id', true) IS DISTINCT FROM scope THEN
        RAISE EXCEPTION 'Audit projection failed to restore the incoming tenant scope';
      END IF;
      IF EXISTS (SELECT FROM public.audit_log_scope WHERE audit_id = audit_row_id) THEN
        RAISE EXCEPTION 'Audit scope is visible outside the recorded tenant';
      END IF;
      PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
      SELECT tenant_id, school_id, exam_id INTO projected FROM public.audit_log_scope WHERE audit_id = audit_row_id;
      IF NOT FOUND OR projected.tenant_id IS DISTINCT FROM f.tenant_id
        OR projected.school_id IS DISTINCT FROM f.school_id OR projected.exam_id IS DISTINCT FROM f.exam_id THEN
        RAISE EXCEPTION 'Wrong audit tenant/school/exam for answer_group';
      END IF;
    END LOOP;
  END LOOP;
  RAISE NOTICE '000223 non-bypass definer projected real group targets and restored the incoming tenant scope';
END $$;

RESET SESSION AUTHORIZATION;
