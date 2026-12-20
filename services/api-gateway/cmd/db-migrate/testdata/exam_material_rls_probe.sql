SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE exam_material_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,school_id,actor_id,exam_id,question_id,gen_random_uuid() AS asset_id,
  gen_random_uuid() AS paper_id,gen_random_uuid() AS template_id,gen_random_uuid() AS readiness_id
FROM pg_temp.question_material_fixture;

INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
SELECT asset_id,tenant_id,school_id,exam_id,'exam_paper',paper_id,'synthetic-sheet.png','image/png',100,
  repeat(n::text,64),'synthetic-exam-material',asset_id::text,'private',actor_id
FROM pg_temp.exam_material_fixture;
INSERT INTO public.exam_paper(id,tenant_id,exam_id,file_asset_id,version_no,status,uploaded_by,purpose)
SELECT paper_id,tenant_id,exam_id,asset_id,1,'uploaded',actor_id,'answer_sheet' FROM pg_temp.exam_material_fixture;
INSERT INTO public.answer_sheet_template(id,tenant_id,exam_id,exam_paper_id,version_no,name,page_count,layout,content_hash,created_by)
SELECT template_id,tenant_id,exam_id,paper_id,1,'Synthetic answer sheet',1,'{"pages":[]}',repeat(n::text,64),actor_id
FROM pg_temp.exam_material_fixture;
CREATE TEMP TABLE exam_question_frozen_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,public.assessment_freeze_question_snapshot(tenant_id,exam_id,question_id) AS snapshot_id
FROM pg_temp.exam_material_fixture;
INSERT INTO public.exam_readiness_snapshot(id,tenant_id,exam_id,configuration_hash,status,checks,confirmed_by,
  import_snapshot_schema_version,import_snapshot_hash,import_snapshot_json)
SELECT f.readiness_id,f.tenant_id,f.exam_id,repeat(f.n::text,64),'passed','[]',f.actor_id,2,repeat(f.n::text,64),
  jsonb_build_object('questions',jsonb_build_array(jsonb_build_object('id',f.question_id,'assessment_snapshot_id',s.snapshot_id)))
FROM pg_temp.exam_material_fixture f JOIN pg_temp.exam_question_frozen_fixture s USING(n);

CREATE TEMP TABLE exam_material_history ON COMMIT PRESERVE ROWS AS
SELECT 'exam_paper'::text AS table_name,p.id,p.tenant_id,to_jsonb(p) AS payload
FROM pg_temp.exam_material_fixture f JOIN public.exam_paper p ON p.id=f.paper_id
UNION ALL
SELECT 'answer_sheet_template',a.id,a.tenant_id,to_jsonb(a)
FROM pg_temp.exam_material_fixture f JOIN public.answer_sheet_template a ON a.id=f.template_id
UNION ALL
SELECT 'exam_question_snapshot',q.id,q.tenant_id,to_jsonb(q)
FROM pg_temp.exam_question_frozen_fixture f JOIN public.exam_question_snapshot q ON q.id=f.snapshot_id
UNION ALL
SELECT 'exam_readiness_snapshot',r.id,r.tenant_id,to_jsonb(r)
FROM pg_temp.exam_material_fixture f JOIN public.exam_readiness_snapshot r ON r.id=f.readiness_id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.exam_paper'::regclass,'public.answer_sheet_template'::regclass,
        'public.exam_question_snapshot'::regclass,'public.exam_readiness_snapshot'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>4
    OR (SELECT count(*) FROM pg_temp.exam_material_history)<>8 THEN
    RAISE EXCEPTION 'Expected four forced policies and eight historical rows';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.exam_material_fixture,pg_temp.exam_question_frozen_fixture,pg_temp.exam_material_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.exam_material_fixture%ROWTYPE;
DECLARE other pg_temp.exam_material_fixture%ROWTYPE;
DECLARE history_row record;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE clone jsonb;
DECLARE rows_affected bigint;
DECLARE failure_message text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.exam_material_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.exam_material_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.exam_material_history LOOP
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

  -- 使用另一租户真实父行和新版本号，避免测试误把唯一冲突当成越权拒绝。
  -- 试卷的文件守卫先于 RLS 检查，仅接受此守卫对看不到的文件证据给出的明确错误。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.exam_material_history WHERE tenant_id=other.tenant_id LOOP
      clone:=history_row.payload || jsonb_build_object('id',gen_random_uuid());
      IF clone ? 'version_no' THEN clone:=jsonb_set(clone,'{version_no}','2'); END IF;
      IF clone ? 'snapshot_version' THEN clone:=jsonb_set(clone,'{snapshot_version}','2'); END IF;
      BEGIN
        EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
          history_row.table_name,history_row.table_name) USING clone;
        RAISE EXCEPTION 'Unexpected foreign % insertion',history_row.table_name;
      EXCEPTION WHEN insufficient_privilege THEN NULL;
        WHEN check_violation THEN
          GET STACKED DIAGNOSTICS failure_message=MESSAGE_TEXT;
          IF history_row.table_name<>'exam_paper' OR failure_message<>'file reference requires active evidence' THEN RAISE; END IF;
      END;
    END LOOP;
  END LOOP;

  -- 修改本租户答题卡应继续触发同租户准备记录失效，并保留冻结题目内容。
  UPDATE public.answer_sheet_template SET name='Updated synthetic answer sheet' WHERE id=own.template_id;
  IF NOT FOUND OR NOT EXISTS (SELECT FROM public.exam_readiness_snapshot WHERE id=own.readiness_id AND status='invalidated') THEN
    RAISE EXCEPTION 'Scoped template change did not invalidate its readiness';
  END IF;
  BEGIN
    UPDATE public.exam_question_snapshot SET content_hash=repeat('a',64)
    WHERE id=(SELECT snapshot_id FROM pg_temp.exam_question_frozen_fixture WHERE n=1);
    RAISE EXCEPTION 'Scoped assessment snapshot accepted a content edit';
  EXCEPTION WHEN object_not_in_prerequisite_state THEN NULL;
  END;
END $$;
