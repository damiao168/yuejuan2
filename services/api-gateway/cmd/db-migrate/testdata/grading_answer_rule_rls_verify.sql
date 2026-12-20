SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.grading_answer_rule_history) <> 4 OR (
    SELECT count(DISTINCT c.oid) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid IN ('public.answer_segment_answer'::regclass, 'public.scoring_rule'::regclass)
      AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) <> 2 THEN
    RAISE EXCEPTION 'Expected two forced grading policies and four historical rows';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_trigger WHERE tgrelid='public.answer_segment_answer'::regclass
      AND tgname='answer_segment_answer_source_lock' AND tgenabled IN ('O', 'A')
  ) THEN
    RAISE EXCEPTION 'Expected the answer segment source lock to remain enabled';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.grading_answer_rule_fixture, pg_temp.grading_answer_rule_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.grading_answer_rule_fixture%ROWTYPE;
  other pg_temp.grading_answer_rule_fixture%ROWTYPE;
  historical record;
  scope text;
  actual jsonb;
  affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.grading_answer_rule_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.grading_answer_rule_fixture WHERE n=2;

  -- 只按行 ID 查询。同一连接依次切换租户、清空作用域和进入显式维护作用域。
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text, other.tenant_id::text, '', own.tenant_id::text, 'maintenance'] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR historical IN SELECT * FROM pg_temp.grading_answer_rule_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1', historical.table_name)
        INTO actual USING historical.id;
      IF scope IN (historical.tenant_id::text, 'maintenance') THEN
        IF actual IS DISTINCT FROM historical.payload THEN
          RAISE EXCEPTION 'Visible history changed for % row %', historical.table_name, historical.id;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN
          RAISE EXCEPTION 'Unexpected % row visible to scope %', historical.table_name, scope;
        END IF;
        EXECUTE format('UPDATE public.%I SET updated_at=now() WHERE id=$1', historical.table_name) USING historical.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Unexpected hidden % update', historical.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1', historical.table_name) USING historical.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Unexpected hidden % delete', historical.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 写探针使用真实外键和未占用的版本，以确定拒绝来自 RLS。
  FOREACH scope IN ARRAY ARRAY['', own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    BEGIN
      INSERT INTO public.answer_segment_answer(tenant_id, answer_segment_id, answer_text, source, recorded_by)
      VALUES(other.tenant_id, other.segment_id, 'C', 'manual_entry', other.actor_id);
      RAISE EXCEPTION 'Unexpected answer insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "answer_segment_answer"%' THEN RAISE; END IF;
    END;
    BEGIN
      INSERT INTO public.scoring_rule(tenant_id, exam_id, question_id, version, rule_type, status, content_hash, created_by)
      VALUES(other.tenant_id, other.exam_id, other.question_id, 2, 'multiple_choice', 'retired', repeat('c', 64), other.actor_id);
      RAISE EXCEPTION 'Unexpected scoring rule insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "scoring_rule"%' THEN RAISE; END IF;
    END;
  END LOOP;

  BEGIN
    UPDATE public.answer_segment_answer SET tenant_id=other.tenant_id, answer_segment_id=other.segment_id, recorded_by=other.actor_id
    WHERE id=own.answer_id;
    RAISE EXCEPTION 'Unexpected answer transfer across tenants';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "answer_segment_answer"%' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.scoring_rule SET tenant_id=other.tenant_id, exam_id=other.exam_id, question_id=other.question_id,
      version=2, created_by=other.actor_id, published_by=other.actor_id
    WHERE id=own.rule_id;
    RAISE EXCEPTION 'Unexpected scoring rule transfer across tenants';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "scoring_rule"%' THEN RAISE; END IF;
  END;
END $$;
