package main

import "testing"

func TestMigratePostgresModelApprovalTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000274_model_sandbox_approval_tenant_rls.sql", "000275_model_approval_tenant_rls.sql",
		modelEvaluationRLSSeed+modelApprovalRLSSeed, modelApprovalRLSVerify)
}

const modelApprovalRLSSeed = `
-- 复用带来源评估的两租户夹具，再追加每条评估完成所需的可比较候选。
CREATE TEMP TABLE model_approval_fixture ON COMMIT PRESERVE ROWS AS
SELECT tenant_id,run_id,config_id,gen_random_uuid() AS alternate_config_id FROM pg_temp.offline_evaluation_fixture;
INSERT INTO public.managed_model_api_config(id,tenant_id,provider_key,display_name,adapter_type,base_url,
  model_name,model_version,region,credential_ciphertext,credential_nonce,status,last_capability_status,last_capability_probe_version)
SELECT alternate_config_id,tenant_id,'deepseek','Synthetic comparator','openai_compatible','https://example.test/v1',
  'synthetic-comparator','v1','global',decode(repeat('ab',16),'hex'),decode(repeat('cd',12),'hex'),
  'active','success','structured-json-v4'
FROM pg_temp.model_approval_fixture;
INSERT INTO public.model_evaluation_candidate(tenant_id,run_id,managed_model_api_config_id,provider_key,model_name,
  model_version,prompt_version,rubric_version,evaluated_samples,teacher_reviewed_samples,teacher_accepted_samples,
  serious_error_samples,evidence_valid_samples,repeat_comparisons,stable_repeat_samples,p95_latency_ms,total_cost_micros)
SELECT tenant_id,run_id,alternate_config_id,'deepseek','synthetic-comparator','v1',
  'prompt-v1','rubric-v1',10,10,9,0,10,0,0,100,200 FROM pg_temp.model_approval_fixture;
UPDATE public.model_evaluation_run r SET status='completed',completed_at=now()
FROM pg_temp.model_approval_fixture f WHERE r.tenant_id=f.tenant_id AND r.id=f.run_id;

INSERT INTO public.model_approval(tenant_id,evaluation_run_id,evaluation_candidate_id,managed_model_api_config_id,
  provider_key,model_name,model_version,prompt_version,rubric_version,dataset_reference,dataset_sha256,
  authorization_reference,subject,grade,question_type,modality,manual_review_rate,decision_reference,expires_at)
SELECT r.tenant_id,r.id,c.id,c.managed_model_api_config_id,c.provider_key,c.model_name,c.model_version,c.prompt_version,
  c.rubric_version,r.dataset_reference,r.dataset_sha256,r.authorization_reference,r.subject,r.grade,r.question_type,
  r.modality,0.1,'synthetic-decision',now()+interval '1 day'
FROM pg_temp.model_approval_fixture f
JOIN public.model_evaluation_run r ON r.tenant_id=f.tenant_id AND r.id=f.run_id
JOIN public.model_evaluation_candidate c ON c.tenant_id=f.tenant_id AND c.run_id=f.run_id AND c.managed_model_api_config_id=f.config_id;
UPDATE public.model_approval SET revoked_at=now(),revocation_reason='Synthetic prior revocation',revision=revision+1
WHERE id=(SELECT a.id FROM public.model_approval a JOIN pg_temp.model_approval_fixture f USING (tenant_id)
  ORDER BY a.id LIMIT 1);
CREATE TEMP TABLE model_approval_history ON COMMIT PRESERVE ROWS AS
SELECT a.id,a.tenant_id,to_jsonb(a) AS payload
FROM public.model_approval a JOIN pg_temp.model_approval_fixture f USING (tenant_id);
`

const modelApprovalRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.model_approval'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (SELECT count(*) FROM pg_temp.model_approval_history)<>2 THEN
    RAISE EXCEPTION 'Missing approval policy or historical rows';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.model_approval_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE history pg_temp.model_approval_history%ROWTYPE;
DECLARE tenants text[];
DECLARE scope text;
DECLARE actual jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT array_agg(tenant_id::text) INTO tenants FROM pg_temp.model_approval_history;
  FOREACH scope IN ARRAY ARRAY['',tenants[1],tenants[2],'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.model_approval_history LOOP
      SELECT to_jsonb(a) INTO actual FROM public.model_approval a WHERE a.id=history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical model approval changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected model approval visibility'; END IF;
        -- 外租户不能命中审批，也就不会触发不可变或禁止删除的业务约束。
        UPDATE public.model_approval SET id=id WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected model approval update'; END IF;
        DELETE FROM public.model_approval WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected model approval deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;
END $$;
`
