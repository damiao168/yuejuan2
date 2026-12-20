package main

import "testing"

func TestMigratePostgresModelCalibrationTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000270_gold_paper_tenant_rls.sql", "000271_model_calibration_tenant_rls.sql",
		modelCalibrationRLSSeed, modelCalibrationRLSVerify)
}

const modelCalibrationRLSSeed = `
CREATE TEMP TABLE model_calibration_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS run_id,gen_random_uuid() AS calibration_id
FROM generate_series(1,2) AS n;

SET LOCAL edugrade.tenant_id='maintenance';
DO $$
DECLARE f pg_temp.model_calibration_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.model_calibration_fixture LOOP
    INSERT INTO public.tenant(id,tenant_id,code,name,status)
    VALUES(f.tenant_id,f.tenant_id,f.tenant_id::text,'Synthetic calibration tenant','active');
    INSERT INTO public.grading_evaluation_run(id,tenant_id,run_key,display_name,model_reference,
      prompt_version,rubric_version,dataset_reference,dataset_sha256)
    VALUES(f.run_id,f.tenant_id,'synthetic-run','Synthetic evaluation','fixture-model','p1','r1','fixture',repeat('b',64));
    INSERT INTO public.grading_evaluation_observation(tenant_id,run_id,response_key,response_fingerprint,
      reference_kind,subject,archetype,ocr_quality,answer_length,rubric_complexity,
      reference_score,model_score,max_score,reference_score_band)
    SELECT f.tenant_id,f.run_id,response_key,repeat(digest,64),'gold','mathematics','short_constructed',
      'high','medium','low',0,0,4,'zero'
    FROM (VALUES('historical','c'),('additional','d')) AS observations(response_key,digest);
    UPDATE public.grading_evaluation_run SET status='completed',completed_at=now() WHERE id=f.run_id;
    INSERT INTO public.model_calibration(id,tenant_id,calibration_key,evaluation_run_id,model_reference,
      prompt_version,rubric_version,subject_code,archetype_code,method)
    VALUES(f.calibration_id,f.tenant_id,'synthetic-calibration',f.run_id,'fixture-model','p1','r1','mathematics','short_constructed','isotonic');
    INSERT INTO public.model_calibration_evidence(tenant_id,calibration_id,evaluation_run_id,
      response_key,raw_confidence,correct,severe_error,score_band,ocr_quality)
    VALUES(f.tenant_id,f.calibration_id,f.run_id,'historical',0.75,true,false,'zero','high');
    INSERT INTO public.model_score_candidate(tenant_id,candidate_key,model_reference,prompt_version,
      rubric_version,subject_code,archetype_code,raw_confidence,abstain_reason)
    VALUES(f.tenant_id,'synthetic-candidate','fixture-model','p1','r1','mathematics','short_constructed',0.75,
      'approved_calibration_not_found');
  END LOOP;
END $$;

CREATE TEMP TABLE model_calibration_history ON COMMIT PRESERVE ROWS AS
SELECT 'model_calibration'::text AS table_name,c.id,c.tenant_id,to_jsonb(c) AS payload
FROM public.model_calibration c JOIN pg_temp.model_calibration_fixture f USING (tenant_id)
UNION ALL
SELECT 'model_calibration_evidence',e.id,e.tenant_id,to_jsonb(e)
FROM public.model_calibration_evidence e JOIN pg_temp.model_calibration_fixture f USING (tenant_id)
UNION ALL
SELECT 'model_score_candidate',c.id,c.tenant_id,to_jsonb(c)
FROM public.model_score_candidate c JOIN pg_temp.model_calibration_fixture f USING (tenant_id);
`

const modelCalibrationRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['model_calibration','model_calibration_evidence','model_score_candidate'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=('public.'||target)::regclass AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.model_calibration_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Missing policy or historical rows for %',target;
    END IF;
  END LOOP;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.model_calibration_history,pg_temp.model_calibration_fixture TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE own uuid;
DECLARE other uuid;
DECLARE scope text;
DECLARE history pg_temp.model_calibration_history%ROWTYPE;
DECLARE actual jsonb;
DECLARE probe jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT tenant_id INTO STRICT own FROM pg_temp.model_calibration_fixture WHERE n=1;
  SELECT tenant_id INTO STRICT other FROM pg_temp.model_calibration_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own::text,other::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.model_calibration_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.table_name) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical % changed',history.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET id=id WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected update of %',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected deletion of %',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 证据插入先锁定可见的草稿。其它两表的探针不触发唯一键冲突，应由行策略直接拒绝。
  PERFORM set_config('edugrade.tenant_id',own::text,true);
  FOR history IN SELECT * FROM pg_temp.model_calibration_history WHERE tenant_id=other LOOP
    probe := history.payload || jsonb_build_object('id',gen_random_uuid()) ||
      CASE history.table_name
        WHEN 'model_calibration' THEN jsonb_build_object('calibration_key','rls-probe')
        WHEN 'model_calibration_evidence' THEN jsonb_build_object('response_key','additional')
        ELSE jsonb_build_object('candidate_key','rls-probe') END;
    BEGIN
      EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
        history.table_name,history.table_name) USING probe;
      RAISE EXCEPTION 'Unexpected insert into %',history.table_name;
    EXCEPTION WHEN insufficient_privilege THEN
      IF history.table_name='model_calibration_evidence' OR SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN
        RAISE;
      END IF;
    WHEN check_violation THEN
      IF history.table_name<>'model_calibration_evidence' OR SQLERRM<>'calibration evidence requires a matching draft artifact' THEN
        RAISE;
      END IF;
    END;
  END LOOP;

  INSERT INTO public.model_calibration_evidence(tenant_id,calibration_id,evaluation_run_id,
    response_key,raw_confidence,correct,severe_error,score_band,ocr_quality)
  SELECT tenant_id,calibration_id,run_id,'additional',0.8,true,false,'zero','high'
  FROM pg_temp.model_calibration_fixture WHERE tenant_id=own;
  BEGIN
    DELETE FROM public.model_calibration_evidence WHERE tenant_id=own;
    RAISE EXCEPTION 'Deleted immutable aligned evidence';
  EXCEPTION WHEN check_violation THEN
    IF SQLERRM<>'model calibration evidence is immutable' THEN RAISE; END IF;
  END;
END $$;
`
