SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE grading_fact_fixture ON COMMIT PRESERVE ROWS AS
SELECT f.n,f.tenant_id,f.actor_id,f.exam_id,f.question_id,f.asset_id,s.snapshot_id,
  gen_random_uuid() AS submission_id,gen_random_uuid() AS evaluation_id,
  gen_random_uuid() AS evidence_id,gen_random_uuid() AS call_id
FROM pg_temp.exam_material_fixture f JOIN pg_temp.exam_question_frozen_fixture s USING(n);

INSERT INTO public.submission(id,tenant_id,exam_id,source_type,status,collected_by)
SELECT submission_id,tenant_id,exam_id,'pdf_upload','pages_uploaded',actor_id FROM pg_temp.grading_fact_fixture;
INSERT INTO public.grading_evaluation_run(id,tenant_id,run_key,display_name,model_reference,prompt_version,rubric_version,
  dataset_reference,dataset_sha256,created_by)
SELECT evaluation_id,tenant_id,'synthetic-history','Historical evaluation','synthetic-endpoint','p1','r1',
  'authorized-synthetic',repeat(n::text,64),CASE WHEN n=1 THEN actor_id END
FROM pg_temp.grading_fact_fixture;
INSERT INTO public.scoring_evidence(id,tenant_id,submission_id,question_id,exam_question_snapshot_id,
  evidence_type,source_artifact_id,payload_json,quality)
SELECT evidence_id,tenant_id,submission_id,question_id,snapshot_id,'text_span',asset_id,
  jsonb_build_object('text','Synthetic evidence '||n),0.9
FROM pg_temp.grading_fact_fixture;
INSERT INTO public.model_call_fact(id,tenant_id,request_id,question_id,provider_key,deployment_key,adapter_type,
  model_version,prompt_version,rubric_version,capability_profile,deployment_region,route_mode,status,input_units,output_units)
SELECT call_id,tenant_id,'synthetic-call-history',question_id,'synthetic-cloud','synthetic-deployment','typed-cloud',
  'v1','p1','r1','subjective','global','cloud_suggestion','succeeded',23,7
FROM pg_temp.grading_fact_fixture;

CREATE TEMP TABLE grading_fact_history ON COMMIT PRESERVE ROWS AS
SELECT 'grading_evaluation_run'::text AS table_name,r.id,r.tenant_id,to_jsonb(r) AS payload
FROM pg_temp.grading_fact_fixture f JOIN public.grading_evaluation_run r ON r.id=f.evaluation_id
UNION ALL SELECT 'scoring_evidence',e.id,e.tenant_id,to_jsonb(e)
FROM pg_temp.grading_fact_fixture f JOIN public.scoring_evidence e ON e.id=f.evidence_id
UNION ALL SELECT 'model_call_fact',c.id,c.tenant_id,to_jsonb(c)
FROM pg_temp.grading_fact_fixture f JOIN public.model_call_fact c ON c.id=f.call_id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.grading_evaluation_run'::regclass,'public.scoring_evidence'::regclass,'public.model_call_fact'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>3
    OR (SELECT count(*) FROM pg_temp.grading_fact_history)<>6
    OR NOT EXISTS (SELECT FROM pg_constraint WHERE conname='grading_evaluation_run_tenant_created_by_fkey' AND convalidated) THEN
    RAISE EXCEPTION 'Expected three forced policies, six historical rows and a validated actor relationship';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.grading_fact_fixture,pg_temp.grading_fact_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.grading_fact_fixture%ROWTYPE;
DECLARE other pg_temp.grading_fact_fixture%ROWTYPE;
DECLARE history_row record;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE clone jsonb;
DECLARE rows_affected bigint;
DECLARE failure_message text;
DECLARE failed_constraint text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.grading_fact_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.grading_fact_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.grading_fact_history LOOP
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1',history_row.table_name) INTO actual USING history_row.id;
      IF scope IN (history_row.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history_row.payload THEN RAISE EXCEPTION 'Historical % field changed',history_row.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected % visibility',history_row.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE id=$1',history_row.table_name) USING history_row.id;
        GET DIAGNOSTICS rows_affected=ROW_COUNT;
        IF rows_affected<>0 THEN RAISE EXCEPTION 'Unexpected % write',history_row.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history_row.table_name) USING history_row.id;
        GET DIAGNOSTICS rows_affected=ROW_COUNT;
        IF rows_affected<>0 THEN RAISE EXCEPTION 'Unexpected % delete',history_row.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 隔离拒绝使用有效历史父行和新业务键。评分证据还要先通过文件守卫；文件对外部租户不可见。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.grading_fact_history WHERE tenant_id=other.tenant_id LOOP
      clone:=history_row.payload || jsonb_build_object('id',gen_random_uuid());
      IF clone ? 'run_key' THEN clone:=jsonb_set(clone,'{run_key}','"rejected-foreign-run"'); END IF;
      IF clone ? 'request_id' THEN clone:=jsonb_set(clone,'{request_id}','"rejected-foreign-call"'); END IF;
      BEGIN
        EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
          history_row.table_name,history_row.table_name) USING clone;
        RAISE EXCEPTION 'Unexpected foreign % insertion',history_row.table_name;
      EXCEPTION WHEN insufficient_privilege THEN NULL;
        WHEN check_violation THEN
          GET STACKED DIAGNOSTICS failure_message=MESSAGE_TEXT;
          IF history_row.table_name<>'scoring_evidence' OR failure_message<>'file reference requires active evidence' THEN RAISE; END IF;
      END;
    END LOOP;
  END LOOP;

  SELECT payload || jsonb_build_object('id',gen_random_uuid(),'run_key','rejected-foreign-actor','created_by',other.actor_id)
    INTO STRICT clone FROM pg_temp.grading_fact_history WHERE id=own.evaluation_id;
  BEGIN
    INSERT INTO public.grading_evaluation_run SELECT (jsonb_populate_record(NULL::public.grading_evaluation_run,clone)).*;
    RAISE EXCEPTION 'Evaluation accepted an actor from a different tenant';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS failed_constraint=CONSTRAINT_NAME;
    IF failed_constraint<>'grading_evaluation_run_tenant_created_by_fkey' THEN RAISE; END IF;
  END;

  -- 验证低权当前租户写入调用后，现有触发器仍只生成一条带实际 token 的用量事件。
  SELECT payload || jsonb_build_object('id',gen_random_uuid(),'request_id','allowed-own-call','input_units',31,'output_units',7)
    INTO STRICT clone FROM pg_temp.grading_fact_history WHERE id=own.call_id;
  INSERT INTO public.model_call_fact SELECT (jsonb_populate_record(NULL::public.model_call_fact,clone)).*;
  IF NOT EXISTS (SELECT FROM public.model_usage_event
    WHERE tenant_id=own.tenant_id AND request_id='allowed-own-call' AND feature='subjective_grading'
      AND request_count=1 AND input_tokens=31 AND output_tokens=7 AND total_tokens=38) THEN
    RAISE EXCEPTION 'Owned call did not project its usage event';
  END IF;
END $$;
