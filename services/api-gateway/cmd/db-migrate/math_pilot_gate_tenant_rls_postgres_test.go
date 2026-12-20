package main

import "testing"

func TestMigratePostgresMathPilotGateTenantRLS(t *testing.T) {
	// 两租户共用学科和基准名，保存各自的旧指标、阈值及判断，迁移后按整行比较。
	testPostgresTenantRLSUpgrade(t, "000268_paper_import_input_tenant_rls.sql", "000269_math_pilot_gate_tenant_rls.sql",
		mathPilotGateRLSSeed, mathPilotGateRLSVerify)
}

const mathPilotGateRLSSeed = `
SET LOCAL search_path=public,pg_temp;
SET LOCAL edugrade.tenant_id='maintenance';
CREATE TEMP TABLE pilot_gate_fixture ON COMMIT PRESERVE ROWS AS
  SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS actor_id,gen_random_uuid() AS evaluation_id
  FROM generate_series(1,2) n;
INSERT INTO public.tenant (id,tenant_id,name,code,status)
SELECT tenant_id,tenant_id,'Synthetic pilot tenant',tenant_id::text,'active' FROM pg_temp.pilot_gate_fixture;
INSERT INTO public.app_user (id,tenant_id,username,display_name,password_hash,status)
SELECT actor_id,tenant_id,'pilot-reviewer','Pilot reviewer','unused','active' FROM pg_temp.pilot_gate_fixture;
INSERT INTO public.math_pilot_gate_evaluation (id,tenant_id,subject_code,benchmark_ref,metrics_json,policy_json,decision_json,evaluated_by)
SELECT evaluation_id,tenant_id,'mathematics','mathbench://historical/v1',jsonb_build_object('sample_count',n*50),
  '{"minimum_samples":100}',jsonb_build_object('scope','teacher_suggestion_only','passed',n=2,
    'blockers',CASE WHEN n=2 THEN '[]'::jsonb ELSE '["insufficient_samples"]'::jsonb END),actor_id
FROM pg_temp.pilot_gate_fixture;
CREATE TEMP TABLE pilot_gate_history ON COMMIT PRESERVE ROWS AS
  SELECT f.n,p.id,p.tenant_id,to_jsonb(p) AS payload
  FROM public.math_pilot_gate_evaluation p JOIN pg_temp.pilot_gate_fixture f ON p.id=f.evaluation_id;
`

const mathPilotGateRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.math_pilot_gate_evaluation'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR (SELECT count(*) FROM pg_temp.pilot_gate_history)<>2 THEN
    RAISE EXCEPTION 'Missing forced policy or historical pilot evaluations';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.pilot_gate_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE scope text;
DECLARE own_tenant uuid;
DECLARE other_tenant uuid;
DECLARE history pg_temp.pilot_gate_history%ROWTYPE;
DECLARE actual jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Probe must use the non-bypass runtime identity';
  END IF;
  SELECT tenant_id INTO STRICT own_tenant FROM pg_temp.pilot_gate_history WHERE n=1;
  SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.pilot_gate_history WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own_tenant::text,other_tenant::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.pilot_gate_history LOOP
      SELECT to_jsonb(p) INTO actual FROM public.math_pilot_gate_evaluation p WHERE id=history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical evaluation changed'; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Visible evaluation outside scope'; END IF;
        UPDATE public.math_pilot_gate_evaluation SET benchmark_ref='unreachable' WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Updated an evaluation outside scope'; END IF;
        DELETE FROM public.math_pilot_gate_evaluation WHERE id=history.id;
        IF FOUND THEN RAISE EXCEPTION 'Deleted an evaluation outside scope'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own_tenant::text,true);
  SELECT * INTO STRICT history FROM pg_temp.pilot_gate_history WHERE n=2;
  BEGIN
    INSERT INTO public.math_pilot_gate_evaluation
    SELECT (jsonb_populate_record(NULL::public.math_pilot_gate_evaluation,history.payload || jsonb_build_object('id',gen_random_uuid()))).*;
    RAISE EXCEPTION 'Inserted an evaluation outside scope';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.math_pilot_gate_evaluation SET benchmark_ref='changed' WHERE tenant_id=own_tenant;
    RAISE EXCEPTION 'Updated append-only evaluation';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM<>'math understanding corrections are append-only' THEN RAISE; END IF;
  END;
  BEGIN
    DELETE FROM public.math_pilot_gate_evaluation WHERE tenant_id=own_tenant;
    RAISE EXCEPTION 'Deleted append-only evaluation';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM<>'math understanding corrections are append-only' THEN RAISE; END IF;
  END;
END $$;
`
