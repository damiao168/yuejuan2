package main

import "testing"

func TestMigratePostgresModelDeploymentTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000275_model_approval_tenant_rls.sql", "000276_model_deployment_tenant_rls.sql",
		modelDeploymentRLSSeed, modelDeploymentRLSVerify)
}

const modelDeploymentRLSSeed = `
CREATE TEMP TABLE model_deployment_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS provider_id,
       gen_random_uuid() AS deployment_id
FROM generate_series(1, 2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic model deployment tenant','active'
FROM pg_temp.model_deployment_fixture;
INSERT INTO public.model_provider(id,tenant_id,provider_key,display_name,provider_kind,adapter_type,region)
SELECT provider_id,tenant_id,'synthetic-local','Synthetic local model','local','local_llama_cpp','on_premise'
FROM pg_temp.model_deployment_fixture;
-- 两个租户使用相同的部署键。对比整行可检测版本、状态及配置意外变化。
INSERT INTO public.model_deployment(id,tenant_id,provider_id,deployment_key,model_name,model_version,
  region,capability_profile,modalities,status,health_state)
SELECT deployment_id,tenant_id,provider_id,'synthetic-shared-key','Synthetic model','v'||n,
  'on_premise','synthetic-model','["image"]','shadow_only','available'
FROM pg_temp.model_deployment_fixture;
CREATE TEMP TABLE model_deployment_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,d.id,d.tenant_id,to_jsonb(d) AS payload
FROM pg_temp.model_deployment_fixture f JOIN public.model_deployment d ON d.id=f.deployment_id;
`

const modelDeploymentRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.model_deployment'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (SELECT count(*) FROM pg_temp.model_deployment_history)<>2 THEN
    RAISE EXCEPTION 'Missing deployment policy or historical rows';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.model_deployment_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE history pg_temp.model_deployment_history%ROWTYPE;
DECLARE tenants text[];
DECLARE scope text;
DECLARE actual jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT array_agg(tenant_id::text ORDER BY n) INTO tenants FROM pg_temp.model_deployment_history;
  FOREACH scope IN ARRAY ARRAY['',tenants[1],tenants[2],'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.model_deployment_history LOOP
      SELECT to_jsonb(d) INTO actual FROM public.model_deployment d WHERE d.id=history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical model deployment changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected model deployment visibility'; END IF;
        UPDATE public.model_deployment SET status='disabled' WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected model deployment update'; END IF;
        DELETE FROM public.model_deployment WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected model deployment deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',tenants[1],true);
  SELECT * INTO STRICT history FROM pg_temp.model_deployment_history WHERE n=1;
  UPDATE public.model_deployment SET status='disabled' WHERE id=history.id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Own deployment update failed'; END IF;
  -- 复制外租户本身有效的供应商引用，并使用新部署键，确保写入失败来自隔离策略。
  SELECT * INTO STRICT history FROM pg_temp.model_deployment_history WHERE n=2;
  BEGIN
    INSERT INTO public.model_deployment
    SELECT (jsonb_populate_record(NULL::public.model_deployment,history.payload ||
      jsonb_build_object('id',gen_random_uuid(),'deployment_key','synthetic-write-probe'))).*;
    RAISE EXCEPTION 'Unexpected cross-tenant model deployment insert';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
END $$;
`
