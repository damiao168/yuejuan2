SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.reconciliation_finding_history) <> 3 OR NOT EXISTS (
    SELECT 1 FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.file_reconciliation_finding'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) THEN
    RAISE EXCEPTION 'Expected a forced reconciliation finding policy and three historical findings';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.reconciliation_finding_tenants, pg_temp.reconciliation_finding_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  tenant_a uuid;
  tenant_b uuid;
  history_run uuid;
  historical record;
  scope text;
  actual jsonb;
  target_tenant uuid;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT id INTO STRICT tenant_a FROM pg_temp.reconciliation_finding_tenants WHERE n=1;
  SELECT id INTO STRICT tenant_b FROM pg_temp.reconciliation_finding_tenants WHERE n=2;
  SELECT DISTINCT run_id INTO STRICT history_run FROM pg_temp.reconciliation_finding_history;

  -- 没有归属的发现项只在维护作用域可见。同一连接在切换租户后必须重新隔离。
  FOREACH scope IN ARRAY ARRAY['',tenant_a::text,tenant_b::text,'maintenance',tenant_a::text,''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR historical IN SELECT * FROM pg_temp.reconciliation_finding_history LOOP
      SELECT to_jsonb(f) INTO actual FROM public.file_reconciliation_finding f WHERE f.id=historical.id;
      IF scope='maintenance' OR scope=historical.tenant_id::text THEN
        IF actual IS DISTINCT FROM historical.payload THEN
          RAISE EXCEPTION 'Visible reconciliation finding changed: %',historical.id;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected finding visible to scope %',scope; END IF;
        UPDATE public.file_reconciliation_finding SET detail='{"unexpected":true}' WHERE id=historical.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden finding update'; END IF;
        DELETE FROM public.file_reconciliation_finding WHERE id=historical.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden finding deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',tenant_a::text,true);
  -- 现有巡检运行有效，跨租户和无归属写入必须由行策略拒绝。
  FOREACH target_tenant IN ARRAY ARRAY[tenant_b,NULL::uuid] LOOP
    BEGIN
      INSERT INTO public.file_reconciliation_finding(run_id,tenant_id,storage_bucket,storage_key,code)
      VALUES(history_run,target_tenant,'synthetic-reconciliation','forbidden','orphan_object');
      RAISE EXCEPTION 'Unexpected foreign or unattributed finding insert';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "file_reconciliation_finding"%' THEN RAISE; END IF;
    END;
  END LOOP;
  INSERT INTO public.file_reconciliation_finding(run_id,tenant_id,storage_bucket,storage_key,code)
  VALUES(history_run,tenant_a,'synthetic-reconciliation','own-write','object_missing');
  IF NOT EXISTS (SELECT 1 FROM public.file_reconciliation_finding WHERE run_id=history_run AND storage_key='own-write') THEN
    RAISE EXCEPTION 'Current tenant finding did not persist';
  END IF;
END $$;
