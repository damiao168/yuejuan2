SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['paper_import_parse_input', 'paper_import_formula_input'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid=t.oid
      WHERE t.oid=('public.' || target)::regclass AND t.relrowsecurity AND t.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.paper_import_input_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Missing policy or historical rows for %', target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.release_evidence_fixture,pg_temp.paper_import_input_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE first_tenant uuid;
DECLARE second_tenant uuid;
DECLARE history pg_temp.paper_import_input_history%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT tenant_id INTO STRICT first_tenant FROM pg_temp.release_evidence_fixture WHERE n=1;
  SELECT tenant_id INTO STRICT second_tenant FROM pg_temp.release_evidence_fixture WHERE n=2;

  -- 只按输入主键读取、更新和删除，确保遗漏租户条件时数据库仍拒绝越权。
  FOREACH scope IN ARRAY ARRAY['',first_tenant::text,second_tenant::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.paper_import_input_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.table_name) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical % changed during migration',history.table_name;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET created_at=created_at WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected update of %',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected deletion of %',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',first_tenant::text,true);
  FOR history IN SELECT * FROM pg_temp.paper_import_input_history WHERE tenant_id=second_tenant LOOP
    BEGIN
      EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
        history.table_name,history.table_name)
        USING history.payload || jsonb_build_object('id',gen_random_uuid());
      RAISE EXCEPTION 'Unexpected insert into %',history.table_name;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
  END LOOP;

  UPDATE public.paper_import_formula_input SET status='succeeded' WHERE tenant_id=first_tenant;
  IF NOT FOUND THEN RAISE EXCEPTION 'Could not finish own formula input'; END IF;
  BEGIN
    UPDATE public.paper_import_parse_input SET documents='[]' WHERE tenant_id=first_tenant;
    RAISE EXCEPTION 'Updated immutable parse input';
  EXCEPTION WHEN check_violation THEN
    IF SQLERRM<>'paper import stage input is immutable' THEN RAISE; END IF;
  END;
END $$;
