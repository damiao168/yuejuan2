package main

import "testing"

func TestMigratePostgresModelProviderPolicyTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000276_model_deployment_tenant_rls.sql", "000277_model_provider_policy_tenant_rls.sql",
		modelProviderPolicyRLSSeed, modelProviderPolicyRLSVerify)
}

const modelProviderPolicyRLSSeed = `
CREATE TEMP TABLE model_provider_policy_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic provider policy tenant','active'
FROM pg_temp.model_provider_policy_fixture;
INSERT INTO public.model_provider(tenant_id,provider_key,display_name,provider_kind,adapter_type,region,status)
SELECT tenant_id,'synthetic-shared-provider','Synthetic provider '||n,'local','local_llama_cpp','on_premise','active'
FROM pg_temp.model_provider_policy_fixture;
-- 源触发器先建默认策略，再留下不同策略版本和预算，升级必须保留整行。
UPDATE public.tenant_model_policy p SET version=version+1,max_cost_micros_per_question=1234
FROM pg_temp.model_provider_policy_fixture f WHERE p.tenant_id=f.tenant_id AND f.n=2;
CREATE TEMP TABLE model_provider_policy_history ON COMMIT PRESERVE ROWS AS
SELECT 'model_provider'::text AS table_name,f.n,p.id,p.tenant_id,to_jsonb(p) AS payload
FROM pg_temp.model_provider_policy_fixture f JOIN public.model_provider p USING (tenant_id)
UNION ALL
SELECT 'tenant_model_policy',f.n,p.id,p.tenant_id,to_jsonb(p)
FROM pg_temp.model_provider_policy_fixture f JOIN public.tenant_model_policy p USING (tenant_id);
`

const modelProviderPolicyRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.model_provider'::regclass,'public.tenant_model_policy'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.model_provider_policy_history)<>4 THEN
    RAISE EXCEPTION 'Missing governance policy or historical rows';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.model_provider_policy_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE history pg_temp.model_provider_policy_history%ROWTYPE;
DECLARE tenants text[];
DECLARE scope text;
DECLARE actual jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT array_agg(tenant_id::text ORDER BY n) INTO tenants
  FROM pg_temp.model_provider_policy_history WHERE table_name='model_provider';
  FOREACH scope IN ARRAY ARRAY['',tenants[1],tenants[2],'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.model_provider_policy_history LOOP
      EXECUTE format('SELECT to_jsonb(entry) FROM public.%I entry WHERE id=$1',history.table_name)
        INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical governance row changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected governance row visibility'; END IF;
        EXECUTE format('UPDATE public.%I SET updated_at=updated_at WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected governance row update'; END IF;
      END IF;
    END LOOP;
  END LOOP;
  PERFORM set_config('edugrade.tenant_id',tenants[1],true);
  FOR history IN SELECT * FROM pg_temp.model_provider_policy_history WHERE n=1 LOOP
    EXECUTE format('UPDATE public.%I SET display_name=$2 WHERE id=$1',history.table_name)
      USING history.id,'Synthetic own scope update';
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Own governance row update failed'; END IF;
  END LOOP;
  -- 复制外租户有效行并替换唯一键，只让租户检查决定能否写入。
  FOR history IN SELECT * FROM pg_temp.model_provider_policy_history WHERE n=2 LOOP
    BEGIN
      EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
        history.table_name,history.table_name)
      USING history.payload || jsonb_build_object('id',gen_random_uuid(),
        CASE WHEN history.table_name='model_provider' THEN 'provider_key' ELSE 'policy_key' END,'synthetic-probe');
      RAISE EXCEPTION 'Unexpected cross-tenant governance insert';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
  END LOOP;
END $$;
`
