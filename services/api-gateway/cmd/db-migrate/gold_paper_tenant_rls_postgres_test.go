package main

import "testing"

func TestMigratePostgresGoldPaperTenantRLS(t *testing.T) {
	// 复用两个租户的已批准冻结版本和校准依赖，核对升级前后整行及退役联动。
	testPostgresTenantRLSUpgrade(t, "000269_math_pilot_gate_tenant_rls.sql", "000270_gold_paper_tenant_rls.sql",
		graderCalibrationRLSSeed+"\n"+goldPaperRLSHistory, goldPaperRLSVerify)
}

const goldPaperRLSHistory = `
CREATE TEMP TABLE gold_paper_history ON COMMIT PRESERVE ROWS AS
SELECT 'grading_gold_paper'::text AS table_name,g.id,g.tenant_id,to_jsonb(g) AS payload
FROM public.grading_gold_paper g JOIN pg_temp.calibration_fixture f ON g.tenant_id=f.tenant_id AND g.id=f.gold_id
UNION ALL
SELECT 'grading_gold_paper_version',v.id,v.tenant_id,to_jsonb(v)
FROM public.grading_gold_paper_version v JOIN pg_temp.calibration_fixture f ON v.tenant_id=f.tenant_id AND v.gold_paper_id=f.gold_id;
`

const goldPaperRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['grading_gold_paper','grading_gold_paper_version'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=('public.'||target)::regclass AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.gold_paper_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Missing policy or historical rows for %',target;
    END IF;
  END LOOP;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.gold_paper_history,pg_temp.calibration_fixture TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE own pg_temp.calibration_fixture%ROWTYPE;
DECLARE other pg_temp.calibration_fixture%ROWTYPE;
DECLARE history pg_temp.gold_paper_history%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE probe jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.calibration_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.calibration_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.gold_paper_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.table_name) INTO actual USING history.id;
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
    IF edugrade_file_asset_referenced(own.tenant_id,own.crop_asset_id) IS DISTINCT FROM (scope IN (own.tenant_id::text,'maintenance'))
      OR edugrade_file_asset_referenced(other.tenant_id,other.crop_asset_id) IS DISTINCT FROM (scope IN (other.tenant_id::text,'maintenance')) THEN
      RAISE EXCEPTION 'Wrong frozen crop reference visibility';
    END IF;
  END LOOP;

  -- 使用未占用的唯一键。版本的文件引用触发器先于行策略执行，跨租户裁图会在这一层被拒绝。
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  FOR history IN SELECT * FROM pg_temp.gold_paper_history WHERE tenant_id=other.tenant_id LOOP
    probe := history.payload || jsonb_build_object('id',gen_random_uuid()) ||
      CASE history.table_name WHEN 'grading_gold_paper'
        THEN jsonb_build_object('question_id',other.other_question_id,'status','pending_approval','active_version',NULL)
        ELSE jsonb_build_object('version',2) END;
    BEGIN
      EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
        history.table_name,history.table_name) USING probe;
      RAISE EXCEPTION 'Unexpected insert into %',history.table_name;
    EXCEPTION WHEN insufficient_privilege THEN
      IF history.table_name<>'grading_gold_paper' OR SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN
        RAISE;
      END IF;
    WHEN check_violation THEN
      IF history.table_name<>'grading_gold_paper_version' OR SQLERRM<>'file reference requires active evidence' THEN
        RAISE;
      END IF;
    END;
  END LOOP;
  BEGIN
    UPDATE public.grading_gold_paper_version SET explanation='rewritten' WHERE tenant_id=own.tenant_id;
    RAISE EXCEPTION 'Updated an approved frozen version';
  EXCEPTION WHEN object_not_in_prerequisite_state THEN
    IF SQLERRM<>'approved Gold Paper versions are immutable' THEN RAISE; END IF;
  END;
  UPDATE public.grading_gold_paper SET status='retired',retired_by=own.actor_id,retired_at=now(),retirement_reason='synthetic'
    WHERE id=own.gold_id;
  IF NOT FOUND OR NOT EXISTS(SELECT FROM public.grader_question_qualification WHERE id=own.qualification_id AND status='revoked') THEN
    RAISE EXCEPTION 'Retirement did not revoke own qualification';
  END IF;
  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  IF NOT EXISTS(SELECT FROM public.grader_question_qualification WHERE id=other.qualification_id AND status='qualified') THEN
    RAISE EXCEPTION 'Retirement affected another tenant';
  END IF;
END $$;
`
