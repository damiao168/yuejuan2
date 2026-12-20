package main

import "testing"

func TestMigratePostgresMathUnderstandingTenantRLS(t *testing.T) {
	// 复用两个租户的快照、题块和有效裁图，并在升级前保留识别、修订和派生产物。
	testPostgresTenantRLSUpgrade(t, "000278_worker_file_upload_intent.sql", "000279_math_understanding_tenant_rls.sql",
		graderCalibrationRLSSeed+"\n"+mathUnderstandingRLSSeed, mathUnderstandingRLSVerify)
}

const mathUnderstandingRLSSeed = `
CREATE TEMP TABLE math_understanding_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,school_id,exam_id,actor_id,snapshot_id,segment_id,crop_asset_id,
  gen_random_uuid() AS artifact_id,gen_random_uuid() AS verified_id,gen_random_uuid() AS correction_id
FROM pg_temp.calibration_fixture;
INSERT INTO public.math_understanding_artifact(id,tenant_id,subject_code,answer_segment_id,exam_question_snapshot_id,
  version,input_hash,engine_version,blocks_json,formulas_json,solution_graph_json,is_current)
SELECT artifact_id,tenant_id,'physics',segment_id,snapshot_id,1,'sha256:'||repeat('b',64),'synthetic',
  '[{"id":"block-1"}]','[{"id":"formula-1"}]','{}',false
FROM pg_temp.math_understanding_fixture;
INSERT INTO public.math_understanding_correction(id,tenant_id,artifact_id,answer_segment_id,revision,operations_json,
  corrected_contract_json,reason,created_by)
SELECT correction_id,tenant_id,artifact_id,segment_id,1,'[{"type":"correct_formula","target_id":"formula-1"}]',
  '{"formulas":[{"id":"formula-1"}]}','Synthetic historical correction '||n,actor_id
FROM pg_temp.math_understanding_fixture;
INSERT INTO public.math_understanding_artifact(id,tenant_id,subject_code,answer_segment_id,exam_question_snapshot_id,
  version,input_hash,engine_version,blocks_json,formulas_json,solution_graph_json,is_current,stage,parent_artifact_id,correction_revision)
SELECT verified_id,tenant_id,'physics',segment_id,snapshot_id,2,'sha256:'||repeat('b',64),'synthetic',
  '[{"id":"block-1"}]','[{"id":"formula-1"}]','{}',true,'verified',artifact_id,1
FROM pg_temp.math_understanding_fixture;
CREATE TEMP TABLE math_understanding_history ON COMMIT PRESERVE ROWS AS
SELECT 'math_understanding_artifact'::text AS table_name,f.n,a.id,a.tenant_id,to_jsonb(a) AS payload
FROM pg_temp.math_understanding_fixture f JOIN public.math_understanding_artifact a ON a.id IN (f.artifact_id,f.verified_id)
UNION ALL
SELECT 'math_understanding_correction',f.n,c.id,c.tenant_id,to_jsonb(c)
FROM pg_temp.math_understanding_fixture f JOIN public.math_understanding_correction c ON c.id=f.correction_id;
`

const mathUnderstandingRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.math_understanding_artifact'::regclass,'public.math_understanding_correction'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.math_understanding_history)<>6 THEN
    RAISE EXCEPTION 'Missing math understanding policies or historical rows';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.math_understanding_fixture,pg_temp.math_understanding_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE own pg_temp.math_understanding_fixture%ROWTYPE;
DECLARE other pg_temp.math_understanding_fixture%ROWTYPE;
DECLARE history pg_temp.math_understanding_history%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE probe jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.math_understanding_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.math_understanding_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.math_understanding_history LOOP
      EXECUTE format('SELECT to_jsonb(entry) FROM public.%I entry WHERE id=$1',history.table_name)
        INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical % changed',history.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET created_at=created_at WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected update of %',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected deletion of %',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 探针保留真实依赖，只换本租户内未占用的版本和主键，以区分行策略和业务约束。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.math_understanding_history WHERE id IN (other.artifact_id,other.correction_id) LOOP
      probe := history.payload || jsonb_build_object('id',gen_random_uuid()) || CASE history.table_name
        WHEN 'math_understanding_artifact' THEN jsonb_build_object('version',3)
        ELSE jsonb_build_object('revision',2) END;
      BEGIN
        EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
          history.table_name,history.table_name) USING probe;
        RAISE EXCEPTION 'Unexpected insert into % for scope %',history.table_name,scope;
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
      END;
    END LOOP;
  END LOOP;

  INSERT INTO public.math_understanding_artifact(tenant_id,subject_code,answer_segment_id,exam_question_snapshot_id,
    version,input_hash,engine_version,blocks_json,solution_graph_json,is_current)
  VALUES (own.tenant_id,'physics',own.segment_id,own.snapshot_id,3,repeat('c',64),'synthetic','[{"id":"block-1"}]','{}',false);
  INSERT INTO public.math_understanding_correction(tenant_id,artifact_id,answer_segment_id,revision,
    operations_json,corrected_contract_json,created_by)
  SELECT tenant_id,artifact_id,answer_segment_id,2,operations_json,corrected_contract_json,created_by
  FROM public.math_understanding_correction WHERE id=own.correction_id;
  IF NOT EXISTS (SELECT FROM public.agent_worker_task WHERE tenant_id=own.tenant_id AND source_id=own.artifact_id
      AND queue_name='math-verification' AND status='queued' AND payload->>'correction_revision'='2') THEN
    RAISE EXCEPTION 'Scoped correction did not enqueue its own verification';
  END IF;
  BEGIN
    UPDATE public.math_understanding_artifact SET engine_version='rewritten' WHERE id=own.artifact_id;
    RAISE EXCEPTION 'Updated the recognition content';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM<>'math understanding artifact content is immutable' THEN RAISE; END IF;
  END;
  BEGIN
    DELETE FROM public.math_understanding_correction WHERE id=own.correction_id;
    RAISE EXCEPTION 'Deleted an append-only correction';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM<>'math understanding corrections are append-only' THEN RAISE; END IF;
  END;

  -- 恢复匹配裁图时由题块触发器选择同哈希的最高版本，且不会触碰另一租户的指针。
  UPDATE public.math_understanding_artifact SET is_current=false WHERE id=own.verified_id;
  UPDATE public.answer_segment SET crop_file_asset_id=own.crop_asset_id,crop_sha256=repeat('b',64),processing_status='completed'
  WHERE id=own.segment_id;
  IF NOT EXISTS (SELECT FROM public.math_understanding_artifact WHERE id=own.verified_id AND is_current) THEN
    RAISE EXCEPTION 'Scoped crop restoration lost the latest matching math evidence';
  END IF;
  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  IF NOT EXISTS (SELECT FROM public.math_understanding_artifact WHERE id=other.verified_id AND is_current) THEN
    RAISE EXCEPTION 'Crop restoration changed another tenant';
  END IF;
END $$;
`
