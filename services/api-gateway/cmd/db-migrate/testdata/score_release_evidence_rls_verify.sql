SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.release_evidence_history) <> 8
    OR (SELECT count(*) FROM pg_temp.release_evidence_history
        WHERE table_name='score_release_anonymous_page' AND payload->>'revoked_at' IS NOT NULL) <> 1 THEN
    RAISE EXCEPTION 'Expected eight historical rows, including a revoked anonymous page';
  END IF;
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.release_evidence_history LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid=t.oid
      WHERE t.oid=to_regclass(format('public.%I', target))
        AND t.relrowsecurity AND t.relforcerowsecurity AND p.polcmd='*'
        AND p.polname='edugrade_tenant_isolation'
        AND pg_get_expr(p.polqual, p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck, p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) THEN
      RAISE EXCEPTION 'Missing forced tenant policy for %', target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.release_evidence_fixture, pg_temp.release_evidence_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  scope text;
  historical pg_temp.release_evidence_history%ROWTYPE;
  own_fixture pg_temp.release_evidence_fixture%ROWTYPE;
  other_fixture pg_temp.release_evidence_fixture%ROWTYPE;
  candidate pg_temp.release_evidence_fixture%ROWTYPE;
  actual jsonb;
  visible boolean;
  affected bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  SELECT * INTO STRICT own_fixture FROM pg_temp.release_evidence_fixture WHERE n=1;
  SELECT * INTO STRICT other_fixture FROM pg_temp.release_evidence_fixture WHERE n=2;

  -- 已知行 ID 的读取、更新和删除均不加租户条件，由策略决定是否能访问原行。
  FOREACH scope IN ARRAY ARRAY['', own_fixture.tenant_id::text, other_fixture.tenant_id::text, 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR historical IN SELECT * FROM pg_temp.release_evidence_history LOOP
      visible := scope IN (historical.tenant_id::text, 'maintenance');
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1', historical.table_name)
        INTO actual USING historical.id;
      IF actual IS DISTINCT FROM (CASE WHEN visible THEN historical.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected visibility or historical payload for % at scope %', historical.table_name, quote_literal(scope);
      END IF;
      IF NOT visible THEN
        EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE id=$1', historical.table_name) USING historical.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Updated hidden row in %', historical.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1', historical.table_name) USING historical.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Deleted hidden row in %', historical.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id', own_fixture.tenant_id::text, true);
  FOR candidate IN SELECT * FROM pg_temp.release_evidence_fixture ORDER BY n DESC LOOP
    BEGIN
      INSERT INTO public.score_release_question (id, tenant_id, release_id, submission_id, question_id, question_no,
        final_grade_id, score, max_score, source_type)
      VALUES (candidate.candidate_fact_id, candidate.tenant_id, candidate.candidate_id, candidate.submission_id,
        candidate.question_id, 'Q1', candidate.final_id, 5, 10, 'single_review');
      IF candidate.n<>1 THEN RAISE EXCEPTION 'Inserted question in foreign tenant'; END IF;
    EXCEPTION WHEN foreign_key_violation THEN
      -- 题分触发器先锁定可见的父发布，外租户父行会先于 WITH CHECK 被拒绝。
      IF candidate.n=1 OR SQLERRM <> 'score release snapshot parent is not accessible' THEN RAISE; END IF;
    END;
    BEGIN
      INSERT INTO public.score_release_anonymous_page (id, tenant_id, release_id, source_submission_page_id, page_no,
        file_asset_id, source_sha256, derived_sha256, template_id, template_content_hash, redaction_version, created_by)
      VALUES (candidate.candidate_page_id, candidate.tenant_id, candidate.candidate_id, candidate.source_page_id, 1,
        candidate.candidate_asset_id, repeat('a', 64), repeat('d', 64), candidate.template_id, repeat('b', 64),
        'identity-regions-v1', candidate.actor_id);
      IF candidate.n<>1 THEN RAISE EXCEPTION 'Inserted anonymous page in foreign tenant'; END IF;
    EXCEPTION WHEN check_violation THEN
      -- 匿名页的文件引用触发器先验证资产。运行角色看不到外租户资产，写入先在这里失败。
      IF candidate.n=1 OR SQLERRM <> 'file reference requires active evidence' THEN RAISE; END IF;
    END;
  END LOOP;

  UPDATE public.score_release SET status='published', published_by=own_fixture.actor_id, published_at=now()
  WHERE id=own_fixture.candidate_id;
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Could not publish the new scoped release'; END IF;

  BEGIN
    UPDATE public.score_release_question SET score=score WHERE id=own_fixture.published_fact_id;
    RAISE EXCEPTION 'Modified a published score';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM <> 'published score release snapshot is immutable' THEN RAISE; END IF;
  END;
  BEGIN
    DELETE FROM public.score_release_question WHERE id=own_fixture.candidate_fact_id;
    RAISE EXCEPTION 'Deleted a newly published score';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM <> 'published score release snapshot is immutable' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.score_release_anonymous_page SET tenant_id=other_fixture.tenant_id WHERE id=own_fixture.published_page_id;
    RAISE EXCEPTION 'Moved anonymous page outside tenant scope';
  EXCEPTION WHEN check_violation THEN
    IF SQLERRM <> 'file reference requires active evidence' THEN RAISE; END IF;
  END;
  UPDATE public.score_release_anonymous_page SET revoked_by=own_fixture.actor_id, revoked_at=now()
  WHERE id=own_fixture.published_page_id AND revoked_at IS NULL;
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 OR NOT EXISTS (
    SELECT FROM public.score_release_anonymous_page p JOIN public.file_asset f
      ON f.tenant_id=p.tenant_id AND f.id=p.file_asset_id
    WHERE p.id=own_fixture.published_page_id AND p.revoked_by=own_fixture.actor_id
      AND p.revoked_at IS NOT NULL AND f.legal_hold
  ) THEN
    RAISE EXCEPTION 'Scoped revocation must preserve the anonymous asset evidence';
  END IF;
END $$;
