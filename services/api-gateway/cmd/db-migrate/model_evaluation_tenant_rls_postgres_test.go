package main

import "testing"

func TestMigratePostgresModelEvaluationTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000272_student_enrollment_tenant_rls.sql", "000273_model_evaluation_tenant_rls.sql",
		modelEvaluationRLSSeed, modelEvaluationRLSVerify)
}

const modelEvaluationRLSSeed = `
SET LOCAL edugrade.tenant_id='maintenance';
CREATE TEMP TABLE offline_evaluation_fixture ON COMMIT PRESERVE ROWS AS
SELECT gen_random_uuid() AS tenant_id,gen_random_uuid() AS config_id,gen_random_uuid() AS run_id
FROM generate_series(1,2);

INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic evaluation tenant','active'
FROM pg_temp.offline_evaluation_fixture;
INSERT INTO public.managed_model_api_config(id,tenant_id,provider_key,display_name,adapter_type,base_url,model_name,
  model_version,region,credential_ciphertext,credential_nonce,status,last_capability_status,last_capability_probe_version)
SELECT config_id,tenant_id,'deepseek','Synthetic model','openai_compatible','https://example.test/v1','synthetic-model',
  'v1','global',decode(repeat('ab',16),'hex'),decode(repeat('cd',12),'hex'),'active','success','structured-json-v4'
FROM pg_temp.offline_evaluation_fixture;
INSERT INTO public.model_evaluation_run(id,tenant_id,run_key,display_name,dataset_reference,dataset_sha256,
  authorization_reference,evidence_class,subject,grade,question_type,modality,sample_count,repeat_count)
SELECT run_id,tenant_id,'shared-run-key','Synthetic evaluation','frozen-set',repeat('a',64),
  'approved-data','authorized_frozen_set','Math','Grade 9','essay','text',10,1
FROM pg_temp.offline_evaluation_fixture;
INSERT INTO public.model_evaluation_candidate(tenant_id,run_id,managed_model_api_config_id,provider_key,model_name,
  model_version,prompt_version,rubric_version,evaluated_samples,teacher_reviewed_samples,teacher_accepted_samples,
  serious_error_samples,evidence_valid_samples,repeat_comparisons,stable_repeat_samples,p95_latency_ms,total_cost_micros)
SELECT tenant_id,run_id,config_id,'deepseek','synthetic-model','v1','prompt-v1','rubric-v1',10,10,9,0,10,0,0,100,200
FROM pg_temp.offline_evaluation_fixture;

CREATE TEMP TABLE offline_evaluation_history ON COMMIT PRESERVE ROWS AS
SELECT 'model_evaluation_run'::text AS table_name,r.id,r.tenant_id,to_jsonb(r) AS payload
FROM public.model_evaluation_run r JOIN pg_temp.offline_evaluation_fixture f USING (tenant_id)
UNION ALL
SELECT 'model_evaluation_candidate',c.id,c.tenant_id,to_jsonb(c)
FROM public.model_evaluation_candidate c JOIN pg_temp.offline_evaluation_fixture f USING (tenant_id);
`

const modelEvaluationRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['model_evaluation_run','model_evaluation_candidate'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=('public.'||target)::regclass AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.offline_evaluation_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Missing policy or historical rows for %',target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.offline_evaluation_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE history pg_temp.offline_evaluation_history%ROWTYPE;
DECLARE tenants text[];
DECLARE scope text;
DECLARE actual jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT array_agg(DISTINCT tenant_id::text) INTO tenants FROM pg_temp.offline_evaluation_history;
  FOREACH scope IN ARRAY ARRAY['',tenants[1],tenants[2],'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.offline_evaluation_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.table_name) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical % changed',history.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.table_name; END IF;
        -- 外租户或未绑定连接不应命中记录，评估的不可变触发器也不应执行。
        EXECUTE format('UPDATE public.%I SET id=id WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected update of %',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected deletion of %',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 评估插入使用未占用的键。候选插入还要由来源触发器读取同租户评估，路由测试覆盖该路径。
  PERFORM set_config('edugrade.tenant_id',tenants[1],true);
  SELECT * INTO STRICT history FROM pg_temp.offline_evaluation_history
  WHERE table_name='model_evaluation_run' AND tenant_id::text=tenants[2];
  BEGIN
    INSERT INTO public.model_evaluation_run
    SELECT (jsonb_populate_record(NULL::public.model_evaluation_run,
      history.payload || jsonb_build_object('id',gen_random_uuid(),'run_key','foreign-probe'))).*;
    RAISE EXCEPTION 'Unexpected cross-tenant evaluation insert';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
END $$;
`
