SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE exam_session_report_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,actor_id,school_id,grade_id,exam_id,gen_random_uuid() AS session_id,
  gen_random_uuid() AS report_id,gen_random_uuid() AS file_id
FROM pg_temp.attendance_fixture;

INSERT INTO public.exam_session(id,tenant_id,school_id,grade_id,name,exam_type,status,grading_mode,publish_policy,created_by,
  exam_template_id,exam_template_version,command_id,command_request_hash,command_completed_at)
SELECT session_id,tenant_id,school_id,grade_id,'Historical synthetic session','quiz','draft','human_review_required',
  'manual_after_confirmation',actor_id,CASE WHEN n=1 THEN '00000000-0000-0000-0000-000000000602'::uuid END,
  CASE WHEN n=1 THEN 1 END,'synthetic-archive-history',repeat(n::text,64),now()
FROM pg_temp.exam_session_report_fixture;
UPDATE public.exam e SET exam_session_id=f.session_id FROM pg_temp.exam_session_report_fixture f WHERE e.id=f.exam_id;

INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,
  hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
SELECT file_id,tenant_id,school_id,exam_id,'report',report_id,'synthetic.csv','text/csv',41,
  repeat(n::text,64),'synthetic-report',file_id::text,'private',actor_id
FROM pg_temp.exam_session_report_fixture WHERE n=1;
INSERT INTO public.report(id,tenant_id,exam_id,report_type,scope_type,status,file_asset_id,data,generated_by,generated_at,deleted_at)
SELECT report_id,tenant_id,exam_id,'export','exam','succeeded',CASE WHEN n=1 THEN file_id END,
  jsonb_build_object('row_count',n),CASE WHEN n=1 THEN actor_id END,now(),CASE WHEN n=2 THEN now() END
FROM pg_temp.exam_session_report_fixture;
UPDATE public.exam_session s SET archived_at=now(),archived_by=f.actor_id,archive_reason='Historical synthetic archive'
FROM pg_temp.exam_session_report_fixture f WHERE f.n=2 AND s.id=f.session_id;

CREATE TEMP TABLE exam_session_report_history ON COMMIT PRESERVE ROWS AS
SELECT 'exam_session'::text AS table_name,s.id,s.tenant_id,to_jsonb(s) AS payload
FROM pg_temp.exam_session_report_fixture f JOIN public.exam_session s ON s.id=f.session_id
UNION ALL SELECT 'report',r.id,r.tenant_id,to_jsonb(r)
FROM pg_temp.exam_session_report_fixture f JOIN public.report r ON r.id=f.report_id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.exam_session'::regclass,'public.report'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.exam_session_report_history)<>4
    OR (SELECT count(*) FROM pg_constraint WHERE convalidated AND conrelid='public.report'::regclass
       AND conname IN ('report_tenant_exam_fkey','report_tenant_file_fkey','report_tenant_actor_fkey'))<>3 THEN
    RAISE EXCEPTION 'Expected two forced policies, four historical rows and three validated report relationships';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.exam_session_report_fixture,pg_temp.exam_session_report_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.exam_session_report_fixture%ROWTYPE;
DECLARE other pg_temp.exam_session_report_fixture%ROWTYPE;
DECLARE history_row record;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE rows_affected bigint;
DECLARE rejected_key text;
DECLARE rejection text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.exam_session_report_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.exam_session_report_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'00000000-0000-0000-0000-000000000001','maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.exam_session_report_history LOOP
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1',history_row.table_name) INTO actual USING history_row.id;
      IF scope IN (history_row.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history_row.payload THEN RAISE EXCEPTION 'Historical % facts changed',history_row.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected % visibility',history_row.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET updated_at=updated_at WHERE id=$1',history_row.table_name) USING history_row.id;
        GET DIAGNOSTICS rows_affected=ROW_COUNT;
        IF rows_affected<>0 THEN RAISE EXCEPTION 'Unexpected % update',history_row.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history_row.table_name) USING history_row.id;
        GET DIAGNOSTICS rows_affected=ROW_COUNT;
        IF rows_affected<>0 THEN RAISE EXCEPTION 'Unexpected % delete',history_row.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  BEGIN
    INSERT INTO public.submission(tenant_id,exam_id,source_type,status,collected_by)
    VALUES(other.tenant_id,other.exam_id,'manual_import','created',other.actor_id);
    RAISE EXCEPTION 'Archived parent allowed a new submission';
  EXCEPTION WHEN object_not_in_prerequisite_state THEN
    GET STACKED DIAGNOSTICS rejection=MESSAGE_TEXT;
    IF rejection NOT LIKE 'exam_archived:%' THEN RAISE; END IF;
  END;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    INSERT INTO public.exam_session(tenant_id,school_id,grade_id,name,exam_type,grading_mode,publish_policy,created_by)
    VALUES(other.tenant_id,other.school_id,other.grade_id,'Rejected foreign session','quiz','human_review_required','manual_after_confirmation',other.actor_id);
    RAISE EXCEPTION 'Unexpected foreign session insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.report(tenant_id,exam_id,report_type,scope_type,status)
    VALUES(other.tenant_id,other.exam_id,'export','exam','succeeded');
    RAISE EXCEPTION 'Unexpected foreign report insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.report(tenant_id,exam_id,report_type,scope_type,status,generated_by)
    VALUES(own.tenant_id,own.exam_id,'export','exam','succeeded',other.actor_id);
    RAISE EXCEPTION 'Report accepted another tenant author';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS rejected_key=CONSTRAINT_NAME;
    IF rejected_key<>'report_tenant_actor_fkey' THEN RAISE; END IF;
  END;
END $$;
