SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['ai_eligibility_policy', 'ai_eligibility_decision', 'ai_human_disagreement'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid=t.oid
      WHERE t.oid=('public.' || target)::regclass AND t.relrowsecurity AND t.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual, p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck, p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.ai_governance_history WHERE table_name=target) <> 2 THEN
      RAISE EXCEPTION 'Missing policy or historical rows for %', target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.ai_governance_fixture, pg_temp.ai_governance_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  first_tenant uuid;
  second_tenant uuid;
  history pg_temp.ai_governance_history%ROWTYPE;
  scope text;
  actual jsonb;
  affected bigint;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT tenant_id INTO STRICT first_tenant FROM pg_temp.ai_governance_fixture WHERE n=1;
  SELECT tenant_id INTO STRICT second_tenant FROM pg_temp.ai_governance_fixture WHERE n=2;

  -- 只凭主键触及旧行，模拟调用方漏写租户条件。两租户共享决策运行项名称和策略版本。
  FOREACH scope IN ARRAY ARRAY['', first_tenant::text, second_tenant::text, 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR history IN SELECT * FROM pg_temp.ai_governance_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1', history.table_name) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text, 'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical % changed during migration', history.table_name;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Read a hidden % row', history.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET id=id WHERE id=$1', history.table_name) USING history.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Updated a hidden % row', history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1', history.table_name) USING history.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN RAISE EXCEPTION 'Deleted a hidden % row', history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 使用完整的原租户来源构造插入，避免缺少父记录或唯一键冲突掩盖 WITH CHECK。
  PERFORM set_config('edugrade.tenant_id', first_tenant::text, true);
  FOR history IN SELECT * FROM pg_temp.ai_governance_history WHERE tenant_id=second_tenant LOOP
    actual := history.payload || jsonb_build_object('id', gen_random_uuid());
    CASE history.table_name
      WHEN 'ai_eligibility_policy' THEN actual := actual || '{"version":2}'::jsonb;
      WHEN 'ai_eligibility_decision' THEN actual := actual || '{"run_item_id":"foreign-write-probe"}'::jsonb;
      ELSE NULL;
    END CASE;
    BEGIN
      EXECUTE format('INSERT INTO public.%1$I SELECT * FROM jsonb_populate_record(NULL::public.%1$I,$1)', history.table_name) USING actual;
      RAISE EXCEPTION 'Inserted a foreign % row', history.table_name;
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
  END LOOP;

  UPDATE public.ai_human_disagreement AS disagreement
  SET status='classified', taxonomy='ocr_error', reviewer_id=f.actor_id, reviewed_at=now(), revision=2
  FROM pg_temp.ai_governance_fixture f WHERE f.n=1 AND disagreement.id=f.disagreement_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Could not classify own disagreement'; END IF;

  BEGIN
    UPDATE public.ai_eligibility_decision SET reasons_json='[]' WHERE tenant_id=first_tenant;
    RAISE EXCEPTION 'Updated a historical eligibility decision';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM <> 'ai eligibility decision is immutable' THEN RAISE; END IF;
  END;
END $$;
