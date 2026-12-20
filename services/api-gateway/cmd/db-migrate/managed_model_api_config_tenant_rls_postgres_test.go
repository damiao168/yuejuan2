package main

import "testing"

func TestMigratePostgresManagedModelAPIConfigTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000306_command_receipt_tenant_rls.sql", "000307_managed_model_api_config_tenant_rls.sql",
		managedModelConfigRLSSeed, managedModelConfigRLSVerify)
}

const managedModelConfigRLSSeed = `
CREATE TEMP TABLE managed_config_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic model tenant','active' FROM pg_temp.managed_config_fixture;
INSERT INTO public.school(id,tenant_id,code,name,status)
SELECT gen_random_uuid(),tenant_id,tenant_id::text,'Synthetic school','active' FROM pg_temp.managed_config_fixture;

-- 每校都有同名的当前默认模型和带旧证据的归档模型。连接状态与文本状态故意不同。
INSERT INTO public.managed_model_api_config(
  id,tenant_id,provider_key,display_name,adapter_type,base_url,model_name,model_version,
  credential_ciphertext,credential_nonce,is_default,last_text_status,last_text_message,
  last_text_tested_at,last_text_diagnostic,deleted_at)
SELECT gen_random_uuid(),tenant_id,'custom','Synthetic model','openai_compatible','https://example.invalid/v1',
  'shared-model','v1',decode(repeat('01',16),'hex'),decode(repeat('02',12),'hex'),true,
  CASE WHEN n=1 THEN 'success' ELSE 'failed' END,
  CASE WHEN archived THEN 'archived' ELSE 'school-'||n END,
  now()-n*interval '1 day','{"sample":"private-diagnostic"}',CASE WHEN archived THEN now() END
FROM pg_temp.managed_config_fixture CROSS JOIN (VALUES (false),(true)) AS versions(archived);
CREATE TEMP TABLE managed_config_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,c.tenant_id,c.id,to_jsonb(c) AS payload FROM public.managed_model_api_config c
JOIN pg_temp.managed_config_fixture f ON f.tenant_id=c.tenant_id;
`

const managedModelConfigRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.managed_model_api_config'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (SELECT count(*) FROM pg_temp.managed_config_history)<>4 THEN
    RAISE EXCEPTION 'Missing managed model isolation or historical configurations';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.managed_config_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  history pg_temp.managed_config_history%ROWTYPE;
  tenants text[];
  scope text;
  actual jsonb;
  platform constant text := '00000000-0000-0000-0000-000000000001';
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls))
    OR has_function_privilege('public.refresh_platform_school_metrics(uuid)','execute')
    OR has_table_privilege('public.platform_school_metrics','UPDATE') THEN
    RAISE EXCEPTION 'Fixture must use an unprivileged runtime identity';
  END IF;
  SELECT array_agg(tenant_id::text ORDER BY n) INTO tenants FROM pg_temp.managed_config_history WHERE payload->>'deleted_at' IS NULL;
  FOREACH scope IN ARRAY ARRAY['',tenants[1],tenants[2],platform,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.managed_config_history LOOP
      SELECT to_jsonb(c) INTO actual FROM public.managed_model_api_config c WHERE c.id=history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical configuration changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Managed model visible outside its tenant'; END IF;
        UPDATE public.managed_model_api_config SET status='disabled' WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected model update'; END IF;
        DELETE FROM public.managed_model_api_config WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected model deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',platform,true);
  IF (SELECT count(*) FROM public.platform_school_metrics m JOIN pg_temp.managed_config_history h
      ON m.tenant_id=h.tenant_id AND m.model_config_id=h.id
      WHERE h.payload->>'deleted_at' IS NULL AND m.model_text_status=h.payload->>'last_text_status'
        AND m.model_text_message=h.payload->>'last_text_message'
        AND m.model_text_tested_at=(h.payload->>'last_text_tested_at')::timestamptz
        AND to_jsonb(m)::text NOT LIKE '%private-diagnostic%'
        AND NOT (to_jsonb(m) ?| ARRAY['base_url','credential_ciphertext','credential_nonce','last_text_diagnostic']))<>2 THEN
    RAISE EXCEPTION 'School text evidence missing, mixed with archived data or overexposed';
  END IF;

  PERFORM set_config('edugrade.tenant_id',tenants[1],true);
  SELECT * INTO STRICT history FROM pg_temp.managed_config_history WHERE n=2 AND payload->>'deleted_at' IS NULL;
  BEGIN
    INSERT INTO public.managed_model_api_config
    SELECT (jsonb_populate_record(NULL::public.managed_model_api_config,history.payload ||
      jsonb_build_object('id',gen_random_uuid(),'model_name','foreign-write','is_default',false))).*;
    RAISE EXCEPTION 'Unexpected cross-tenant insert';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  SELECT * INTO STRICT history FROM pg_temp.managed_config_history WHERE n=1 AND payload->>'deleted_at' IS NULL;
  UPDATE public.managed_model_api_config SET deleted_at=now() WHERE id=history.id;
  IF NOT FOUND OR current_setting('edugrade.tenant_id') IS DISTINCT FROM tenants[1] OR NOT EXISTS(
    SELECT FROM public.platform_school_metrics WHERE tenant_id=history.tenant_id AND model_config_id IS NULL
      AND model_text_status='' AND model_text_message='' AND model_text_tested_at IS NULL
  ) THEN RAISE EXCEPTION 'Archiving did not clear text evidence or restore tenant scope'; END IF;
END $$;
`
