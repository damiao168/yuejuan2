SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.question_answer_key'::regclass,'public.question_solution'::regclass,
          'public.rubric_version'::regclass,'public.question_rubric'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>4
    OR (SELECT count(*) FROM pg_temp.question_material_history)<>8 THEN
    RAISE EXCEPTION 'Expected four forced policies and eight historical material rows';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.question_material_fixture,pg_temp.question_material_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE probe record;
DECLARE own pg_temp.question_material_fixture%ROWTYPE;
DECLARE other pg_temp.question_material_fixture%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE replacement jsonb;
DECLARE affected bigint;
DECLARE new_version_id uuid:=gen_random_uuid();
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.question_material_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.question_material_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR probe IN SELECT * FROM pg_temp.question_material_history LOOP
      EXECUTE format('SELECT to_jsonb(row_value) FROM public.%I row_value WHERE id=$1',probe.table_name)
        INTO actual USING probe.id;
      IF scope IN (probe.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM probe.payload THEN RAISE EXCEPTION 'Historical % row changed',probe.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visible % row',probe.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET created_at=created_at WHERE id=$1',probe.table_name) USING probe.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected % update',probe.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',probe.table_name) USING probe.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected % delete',probe.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;
  -- 外部租户的题目和版本是真实对象，探针只换主键及版本键，避免业务唯一约束遮住策略拒绝。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR probe IN SELECT * FROM pg_temp.question_material_history WHERE n=2 LOOP
      replacement := probe.payload || jsonb_build_object('id',gen_random_uuid()) ||
        CASE probe.table_name
          WHEN 'question_answer_key' THEN jsonb_build_object('answer_version','v2')
          WHEN 'question_solution' THEN jsonb_build_object('solution_version','v2')
          WHEN 'rubric_version' THEN jsonb_build_object('version','v2')
          ELSE '{}'::jsonb
        END;
      BEGIN
        EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
          probe.table_name,probe.table_name) USING replacement;
        RAISE EXCEPTION 'Unexpected % write for scope %',probe.table_name,scope;
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
      END;
    END LOOP;
  END LOOP;

  INSERT INTO public.question_answer_key(tenant_id,question_id,answer_version,standard_answer,created_by)
  VALUES(own.tenant_id,own.question_id,'v2','"Synthetic own updated answer"',own.actor_id);
  INSERT INTO public.question_solution(tenant_id,question_id,solution_version,raw_text,created_by)
  VALUES(own.tenant_id,own.question_id,'v2','Synthetic own updated solution',own.actor_id);
  INSERT INTO public.rubric_version(id,tenant_id,question_id,version,status,content_hash,created_by)
  VALUES(new_version_id,own.tenant_id,own.question_id,'v2','approved',repeat('b',64),own.actor_id);
  INSERT INTO public.question_rubric(tenant_id,question_id,rubric_version_id,status,max_score,created_by)
  VALUES(own.tenant_id,own.question_id,new_version_id,'approved',10,own.actor_id);
  IF NOT EXISTS (
    SELECT FROM public.question q
    JOIN public.question_answer_key a ON a.tenant_id=q.tenant_id AND a.question_id=q.id AND a.answer_version='v2'
    JOIN public.question_solution s ON s.tenant_id=q.tenant_id AND s.question_id=q.id AND s.solution_version='v2'
    JOIN public.question_rubric r ON r.tenant_id=q.tenant_id AND r.question_id=q.id
    JOIN public.rubric_version v ON v.tenant_id=r.tenant_id AND v.id=r.rubric_version_id AND v.version='v2'
    WHERE q.id=own.question_id
  ) THEN
    RAISE EXCEPTION 'Scoped question aggregate did not include its new material versions';
  END IF;

  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  FOR probe IN SELECT * FROM pg_temp.question_material_history WHERE n=2 LOOP
    EXECUTE format('SELECT to_jsonb(row_value) FROM public.%I row_value WHERE id=$1',probe.table_name)
      INTO actual USING probe.id;
    IF actual IS DISTINCT FROM probe.payload THEN RAISE EXCEPTION 'Scoped write affected another tenant: %',probe.table_name; END IF;
  END LOOP;
END $$;
