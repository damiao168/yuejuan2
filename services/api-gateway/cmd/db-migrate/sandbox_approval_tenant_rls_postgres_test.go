package main

import "testing"

func TestMigratePostgresSandboxApprovalTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000273_model_evaluation_tenant_rls.sql", "000274_model_sandbox_approval_tenant_rls.sql",
		sandboxApprovalRLSSeed, sandboxApprovalRLSVerify)
}

const sandboxApprovalRLSSeed = `
SET LOCAL edugrade.tenant_id='maintenance';
CREATE TEMP TABLE sandbox_approval_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS model_id,
  gen_random_uuid() AS provider_id,gen_random_uuid() AS deployment_id
FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic sandbox tenant','active'
FROM pg_temp.sandbox_approval_fixture;
INSERT INTO public.model_provider(id,tenant_id,provider_key,display_name,provider_kind,adapter_type,credential_ref,region)
SELECT provider_id,tenant_id,'aliyun','Synthetic provider','external','dashscope_native','env://SYNTHETIC_SANDBOX_REF','cn'
FROM pg_temp.sandbox_approval_fixture WHERE n=1;
INSERT INTO public.model_deployment(id,tenant_id,provider_id,deployment_key,model_name,model_version,region,capability_profile)
SELECT deployment_id,tenant_id,provider_id,'synthetic-legacy','synthetic-model','v1','cn','synthetic-sandbox'
FROM pg_temp.sandbox_approval_fixture WHERE n=1;
INSERT INTO public.managed_model_api_config(id,tenant_id,provider_key,display_name,adapter_type,base_url,model_name,
  model_version,region,credential_ciphertext,credential_nonce)
SELECT model_id,tenant_id,'aliyun','Synthetic model','dashscope_native','https://example.test/v1','synthetic-model',
  'v1','cn',decode(repeat('ab',16),'hex'),decode(repeat('cd',12),'hex')
FROM pg_temp.sandbox_approval_fixture WHERE n=2;

-- 一条是已撤销的旧版部署审批，一条是现行托管模型审批。升级后比较整行。
INSERT INTO public.model_sandbox_approval(tenant_id,provider_id,deployment_id,managed_model_api_config_id,
  provider_key,model_name,model_version,protocol,approval_reference,approved_region,
  sandbox_account,contract_reviewed,retention_reviewed,data_residency_reviewed,pricing_reviewed,synthetic_data_only,
  expires_at, revoked_at, revoke_reason)
SELECT tenant_id,CASE WHEN n=1 THEN provider_id END,CASE WHEN n=1 THEN deployment_id END,
  CASE WHEN n=2 THEN model_id END,'aliyun','synthetic-model','v1','dashscope_native','sandbox-fixture','cn',
  true,true,true,true,true,true,now()+interval '1 day',
  CASE WHEN n=1 THEN now() END,CASE WHEN n=1 THEN 'Superseded sandbox approval' ELSE '' END
FROM pg_temp.sandbox_approval_fixture;
CREATE TEMP TABLE sandbox_approval_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,a.tenant_id,a.id,to_jsonb(a) AS payload
FROM public.model_sandbox_approval a JOIN pg_temp.sandbox_approval_fixture f USING (tenant_id);
`

const sandboxApprovalRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.model_sandbox_approval'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (SELECT count(*) FROM pg_temp.sandbox_approval_history)<>2 THEN
    RAISE EXCEPTION 'Missing sandbox policy or historical rows';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.sandbox_approval_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE history pg_temp.sandbox_approval_history%ROWTYPE;
DECLARE tenants text[];
DECLARE scope text;
DECLARE actual jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT array_agg(tenant_id::text ORDER BY n) INTO tenants FROM pg_temp.sandbox_approval_history;
  FOREACH scope IN ARRAY ARRAY['',tenants[1],tenants[2],'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.sandbox_approval_history LOOP
      SELECT to_jsonb(a) INTO actual FROM public.model_sandbox_approval a WHERE a.id=history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical sandbox approval changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected sandbox approval visibility'; END IF;
        UPDATE public.model_sandbox_approval SET id=id WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected sandbox approval update'; END IF;
        DELETE FROM public.model_sandbox_approval WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected sandbox approval deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;
  -- 复用外租户有效的外键值，并让探针避开只约束未撤销审批的唯一索引。
  PERFORM set_config('edugrade.tenant_id',tenants[1],true);
  SELECT * INTO STRICT history FROM pg_temp.sandbox_approval_history WHERE n=2;
  BEGIN
    INSERT INTO public.model_sandbox_approval
    SELECT (jsonb_populate_record(NULL::public.model_sandbox_approval,history.payload ||
      jsonb_build_object('id',gen_random_uuid(),'revoked_at',now(),'revoke_reason','Rejected scope probe'))).*;
    RAISE EXCEPTION 'Unexpected cross-tenant sandbox approval insert';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
END $$;
`
