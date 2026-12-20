SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE view_source text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.release_current_history) <> 2
    OR (SELECT count(*) FROM pg_temp.student_published_history) <> 2 THEN
    RAISE EXCEPTION 'Expected a current release and student projection in each tenant';
  END IF;
  IF NOT EXISTS (
    SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid=t.oid
    WHERE t.oid='public.score_release_current'::regclass AND t.relrowsecurity AND t.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual, p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck, p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (
    SELECT reloptions @> ARRAY['security_barrier=true','security_invoker=true']
    FROM pg_class WHERE oid='public.student_published_exam'::regclass
  ) IS DISTINCT FROM true THEN
    RAISE EXCEPTION 'Current pointer or student view is missing its security settings';
  END IF;
  FOREACH view_source IN ARRAY ARRAY['student_published_exam','score_release_current','score_release','score_release_item','exam'] LOOP
    IF NOT has_table_privilege('edugrade_tenant_runtime', 'public.'||view_source, 'SELECT') THEN
      RAISE EXCEPTION 'Runtime role cannot read view dependency %', view_source;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.release_evidence_fixture, pg_temp.release_current_history, pg_temp.student_published_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  f pg_temp.release_evidence_fixture%ROWTYPE;
  first_tenant uuid;
  second_tenant uuid;
  scope text;
  pointer jsonb;
  projected jsonb;
  locked_release uuid;
  expected_pointer jsonb;
  expected_projection jsonb;
  affected bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT tenant_id INTO STRICT first_tenant FROM pg_temp.release_evidence_fixture WHERE n=1;
  SELECT tenant_id INTO STRICT second_tenant FROM pg_temp.release_evidence_fixture WHERE n=2;

  -- 查询只按考试识别合成记录，避免由 SQL 的显式租户条件替视图和基表挡住越界读取。
  FOREACH scope IN ARRAY ARRAY['', first_tenant::text, second_tenant::text, 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR f IN SELECT * FROM pg_temp.release_evidence_fixture LOOP
      SELECT to_jsonb(p) INTO pointer FROM public.score_release_current p WHERE exam_id=f.exam_id;
      SELECT to_jsonb(v) INTO projected FROM public.student_published_exam v WHERE exam_id=f.exam_id;
      IF scope IN (f.tenant_id::text, 'maintenance') THEN
        SELECT payload INTO STRICT expected_pointer FROM pg_temp.release_current_history WHERE exam_id=f.exam_id;
        SELECT payload INTO STRICT expected_projection FROM pg_temp.student_published_history WHERE exam_id=f.exam_id;
        IF pointer IS DISTINCT FROM expected_pointer OR projected IS DISTINCT FROM expected_projection THEN
          RAISE EXCEPTION 'Migration changed the historical pointer or projection';
        END IF;
      ELSE
        IF pointer IS NOT NULL OR projected IS NOT NULL THEN
          RAISE EXCEPTION 'Unscoped or foreign pointer or projection visible';
        END IF;
        SELECT release_id INTO locked_release FROM public.score_release_current WHERE exam_id=f.exam_id FOR UPDATE;
        IF FOUND THEN RAISE EXCEPTION 'Locked a hidden pointer'; END IF;
        UPDATE public.score_release_current SET updated_at=now() WHERE exam_id=f.exam_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Updated a hidden pointer'; END IF;
        DELETE FROM public.score_release_current WHERE exam_id=f.exam_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Deleted a hidden pointer'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  SELECT * INTO STRICT f FROM pg_temp.release_evidence_fixture WHERE n=2;
  PERFORM set_config('edugrade.tenant_id', first_tenant::text, true);
  BEGIN
    INSERT INTO public.score_release_current (tenant_id, exam_id, release_id)
    VALUES (f.tenant_id, f.exam_id, f.published_id)
    ON CONFLICT (tenant_id, exam_id) DO UPDATE SET release_id=EXCLUDED.release_id;
    RAISE EXCEPTION 'Wrote a foreign current pointer';
  EXCEPTION WHEN raise_exception THEN
    -- 指针触发器先查父版本。外租户发布被父表 RLS 隐藏，不能满足已发布检查。
    IF SQLERRM <> 'current score release must be published' THEN RAISE; END IF;
  END;

  -- 按发布事务的 SQL 路径锁定原指针、发布草稿并切换指针。
  SELECT * INTO STRICT f FROM pg_temp.release_evidence_fixture WHERE n=1;
  SELECT release_id INTO STRICT locked_release FROM public.score_release_current WHERE exam_id=f.exam_id FOR UPDATE;
  IF locked_release IS DISTINCT FROM f.published_id THEN RAISE EXCEPTION 'Incorrect pointer locked'; END IF;
  UPDATE public.score_release SET status='published', published_by=f.actor_id, published_at=now(), supersedes_release_id=f.published_id
  WHERE id=f.draft_id;
  INSERT INTO public.score_release_current (tenant_id, exam_id, release_id)
    VALUES (f.tenant_id, f.exam_id, f.draft_id)
  ON CONFLICT (tenant_id, exam_id) DO UPDATE SET release_id=EXCLUDED.release_id, updated_at=EXCLUDED.updated_at;
  IF (SELECT release_id FROM public.score_release_current WHERE exam_id=f.exam_id) IS DISTINCT FROM f.draft_id
    OR (SELECT release_version FROM public.student_published_exam WHERE exam_id=f.exam_id) IS DISTINCT FROM 2 THEN
    RAISE EXCEPTION 'Scoped publication did not advance the pointer and projection';
  END IF;
END $$;
